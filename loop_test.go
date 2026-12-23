package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func loopOutput(t *testing.T, rt http.RoundTripper, args ...string) loopResult {
	t.Helper()
	var out bytes.Buffer
	if err := builtins.loopCLI(context.Background(), args, &out, rt); err != nil {
		t.Fatal(err)
	}
	var r loopResult
	if json.Unmarshal(out.Bytes(), &r) != nil || strings.Contains(out.String(), lessonFakeKey) {
		t.Fatal("输出格式或脱敏失败")
	}
	seen := map[string]bool{}
	for _, o := range r.Report.Evidence {
		if seen[o.Tool] {
			t.Fatal("重复执行", o.Tool)
		}
		seen[o.Tool] = true
	}
	for _, d := range r.Rounds {
		if !slices.Contains(d.Allowed, d.Next) || d.After >= len(r.Report.Evidence) || r.Report.Evidence[d.After].Tool != d.Next {
			t.Fatal("决策与实际读取不符", d)
		}
	}
	return r
}

func loopPath(h History) string {
	var names []string
	for _, o := range h {
		names = append(names, o.Tool)
	}
	return strings.Join(names, ",")
}

func TestLoopDemo(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	deny := cloudTransport(func(*http.Request) (*http.Response, error) { t.Fatal("意外请求"); return nil, nil })
	for _, tc := range []struct{ name, path string }{
		{"mysql-pool", "api,logs,db,sql,mysql,host"},
		{"mysql-lock", "api,logs,sql,mysql,host,db"},
		{"quiet", "api"},
		{"mq", "mq,host,logs"},
	} {
		r := loopOutput(t, deny, "-case", tc.name)
		if r.Mode != "offline_demo" || r.Requests != 0 || r.KnownTokens != 0 || loopPath(r.Report.Evidence) != tc.path {
			t.Fatal(tc.name, loopPath(r.Report.Evidence))
		}
		if tc.name == "mysql-pool" && (len(r.Rounds) != 4 || r.Rounds[0].Source != "rules" || r.Rounds[1].Source != "demo" || !r.Report.Evidence.has("db", "连接池等待") || r.Report.Evidence.has("sql", "慢 SQL 增多")) {
			t.Fatal(r)
		}
		t.Logf("%s → %s，请求 %d 次", tc.name, tc.path, r.Requests)
	}
	var b bytes.Buffer
	if err := cli(context.Background(), []string{"loop", "-max-rounds", "1"}, &b); err != nil || !strings.Contains(b.String(), "round_limit") {
		t.Fatal(err, b.String())
	}
}

func TestLoopFeedback(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	calls := 0
	rt := cloudTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != ollamaCloud.endpoint || req.Header.Get("Authorization") != "Bearer "+lessonFakeKey {
			t.Fatal("错误的平台或请求头")
		}
		var body struct{ Messages []chatMessage }
		var input struct {
			Observations History
			Allowed      []string
		}
		if json.NewDecoder(req.Body).Decode(&body) != nil || len(body.Messages) != 2 || json.Unmarshal([]byte(body.Messages[1].Content), &input) != nil {
			t.Fatal("无效的请求体")
		}
		h := input.Observations
		for _, name := range input.Allowed {
			if h.get(name).Tool != "" {
				t.Fatal("候选含已读工具")
			}
		}
		var next string
		switch calls {
		case 1:
			if loopPath(h) != "api,logs" || !slices.Equal(input.Allowed, []string{"host", "db", "sql"}) || h.get("logs").Values["pool_timeouts"] != 86 {
				t.Fatal(input)
			}
			next = "db"
		case 2:
			if loopPath(h) != "api,logs,db" || !slices.Equal(input.Allowed, []string{"host", "sql", "mysql"}) || h.get("db").Values["wait_ms"] != 1450 {
				t.Fatal(input)
			}
			next = "sql"
		case 3:
			if loopPath(h) != "api,logs,db,sql" || h.get("sql").Values["count"] != 3 || !slices.Equal(input.Allowed, []string{"host", "mysql"}) {
				t.Fatal(input)
			}
			next = "mysql"
		default:
			t.Fatal("超出请求上限")
		}
		return cloudResponse(200, ollamaFixture(`{"next":"`+next+`"}`)), nil
	})
	r := loopOutput(t, rt, "-live")
	if calls != 3 || r.Requests != 3 || r.KnownTokens != 567 || r.Disabled != "" || r.UsageIncomplete || loopPath(r.Report.Evidence) != "api,logs,db,sql,mysql,host" {
		t.Fatal(r)
	}
	for _, d := range r.Rounds[1:] {
		if d.Source != "model" || d.Status != 200 || d.OutputTokens != 7 {
			t.Fatal(d)
		}
	}
}

func TestLoopGuards(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	ok := ollamaFixture(`{"next":"db"}`)
	for _, tc := range []struct {
		reason  string
		status  int
		body    string
		args    []string
		tokens  uint64
		missing bool
		next    string
	}{
		{"round_limit", 200, ok, []string{"-max-rounds", "1"}, 189, false, "db"},
		{"token_limit", 200, ok, []string{"-token-limit", "189"}, 189, false, "db"},
		{"token_limit", 200, ok, []string{"-token-limit", "1"}, 189, false, "db"},
		{"usage_unknown", 200, strings.Replace(ok, `,"eval_count":7`, "", 1), nil, 0, true, "db"},
		{"invalid", 200, ollamaFixture(`{"next":"logs"}`), nil, 189, false, "host"},
		{"invalid", 200, ollamaFixture(`{"next":"finish"}`), nil, 189, false, "host"},
		{"auth", 401, lessonFakeKey, nil, 0, true, "host"},
		{"rate_limit", 429, lessonFakeKey, nil, 0, true, "host"},
		{"timeout", 0, "", nil, 0, true, "host"},
	} {
		calls := 0
		r := loopOutput(t, cloudTransport(func(*http.Request) (*http.Response, error) {
			calls++
			if tc.status == 0 {
				return nil, context.DeadlineExceeded
			}
			return cloudResponse(tc.status, tc.body), nil
		}), append([]string{"-live"}, tc.args...)...)
		if r.Disabled != tc.reason || calls != 1 || r.Requests != 1 || r.KnownTokens != tc.tokens || r.UsageIncomplete != tc.missing || len(r.Report.Evidence) != 6 || r.Report.Evidence[2].Tool != tc.next || r.Rounds[2].Source != "rules" || r.Rounds[2].Fallback != tc.reason {
			t.Fatal(tc.reason, r)
		}
	}
}

func TestLoopSecondRoundFailure(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	calls := 0
	r := loopOutput(t, cloudTransport(func(*http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return cloudResponse(200, ollamaFixture(`{"next":"db"}`)), nil
		}
		return cloudResponse(503, lessonFakeKey), nil
	}), "-live")
	if calls != 2 || r.Requests != 2 || !r.UsageIncomplete || r.KnownTokens != 189 || r.Disabled != "unavailable" || r.Rounds[2].Status != 503 || r.Rounds[3].Status != 0 || loopPath(r.Report.Evidence) != "api,logs,db,host,sql,mysql" {
		t.Fatal(r)
	}
}

func TestLoopScope(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", "")
	deny := cloudTransport(func(*http.Request) (*http.Response, error) { t.Fatal("不应发出请求"); return nil, nil })
	for _, args := range [][]string{{"-live"}, {"-serve"}, {"-file", "x"}, {"-case", "x"}, {"-endpoint", "x"}, {"-max-rounds", "4"}, {"-max-rounds", "0"}, {"-token-limit", "0"}, {"-token-limit", "1201"}, {"extra"}} {
		if builtins.loopCLI(context.Background(), args, io.Discard, deny) == nil {
			t.Fatal(args)
		}
	}
	if got := loopOutput(t, deny, "-live", "-case", "quiet"); got.Requests != 0 || len(got.Rounds) != 0 {
		t.Fatal(got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(builtins.loopCLI(ctx, []string{"-live"}, io.Discard, deny), context.Canceled) {
		t.Fatal("没有传播取消")
	}
}
