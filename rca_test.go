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

func rcaOutput(t *testing.T, rt http.RoundTripper, args ...string) rcaReport {
	t.Helper()
	var out bytes.Buffer
	if err := builtins.rcaCLI(context.Background(), args, &out, rt); err != nil {
		t.Fatal(err)
	}
	var r rcaReport
	if json.Unmarshal(out.Bytes(), &r) != nil || strings.Contains(out.String(), lessonFakeKey) {
		t.Fatal("报告格式或脱敏错误")
	}
	return r
}
func TestRCAExamples(t *testing.T) {
	deny := cloudTransport(func(*http.Request) (*http.Response, error) { t.Fatal("离线不应联网"); return nil, nil })
	for _, name := range cases() {
		r := rcaOutput(t, deny, "-case", name)
		if r.Requests != 0 || r.Source != "rules" || r.Next == "" || r.Input.Facts[r.Input.Entry] == "" {
			t.Fatal(name, r)
		}
		if name == "missing" || name == "quiet" {
			if r.Priority != nil {
				t.Fatal("证据不足或正常不应有根因排序")
			}
			continue
		}
		if r.Priority == nil || r.Conclusion != "尚未确认根因" {
			t.Fatal(name, r)
		}
		for _, c := range r.Input.Candidates {
			for _, ref := range append(slices.Clone(c.Support), c.Counter...) {
				if r.Input.Facts[ref] == "" {
					t.Fatal("引用未读或缺失指标", ref)
				}
			}
		}
		t.Log(name, r.Priority.Primary, r.Priority.Alternative)
	}
	r := rcaOutput(t, deny)
	if *r.Priority != (rcaChoice{"hold", "db", "mysql", "incident-007", "burst"}) || len(r.Input.History) != 1 || r.Input.History["incident-007"] == "" ||
		!slices.Equal(r.Input.Candidates[0].Counter, []string{"mysql", "sql"}) || !strings.Contains(r.Input.Facts["mysql"], "800ms") {
		t.Fatal(r)
	}
	var out bytes.Buffer
	if err := cli(context.Background(), []string{"rca", "-case", "mysql-lock"}, &out); err != nil || !strings.Contains(out.String(), `"primary": "transaction"`) {
		t.Fatal(err)
	}
}

const burstReply = `{"primary":"burst","evidence":"logs","counter":"","incident_id":"","alternative":"hold"}`
const holdReply = `{"primary":"hold","evidence":"db","counter":"mysql","incident_id":"incident-007","alternative":"burst"}`

func TestRCAOneRequest(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	calls := 0
	r := rcaOutput(t, cloudTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != ollamaCloud.endpoint || req.Header.Get("Authorization") != "Bearer "+lessonFakeKey {
			t.Fatal("请求地址或凭据错误")
		}
		data, err := io.ReadAll(req.Body)
		var body struct{ Messages []chatMessage }
		if err != nil || json.Unmarshal(data, &body) != nil || len(body.Messages) != 2 || body.Messages[0].Role != "system" || body.Messages[1].Role != "user" {
			t.Fatal("请求结构错误")
		}
		for _, str := range []string{"orders-api", lessonFakeKey, "incident-008", "incident-009", "缺少合适索引", "verified_by", "tool_calls"} {
			if bytes.Contains(data, []byte(str)) {
				t.Fatal("超出允许的数据范围")
			}
		}
		for _, str := range []string{"incident-007", "1450ms", "800ms", "burst", "hold"} {
			if !bytes.Contains(data, []byte(str)) {
				t.Fatal("缺少分析依据", str)
			}
		}
		return cloudResponse(200, ollamaFixture(burstReply)), nil
	}), "-live")
	if calls != 1 || r.Requests != 1 || r.Source != "model" || r.Priority.Primary != "burst" || r.Fallback != "" || r.Status != 200 ||
		!strings.Contains(r.Next, "在途请求") || r.Usage == nil || r.Usage.Total != 189 || r.Conclusion != "尚未确认根因" {
		t.Fatal(r)
	}
}

func TestRCAReject(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	for _, raw := range []string{
		strings.Replace(holdReply, "007", "008", 1), strings.Replace(holdReply, "007", "999", 1),
		strings.Replace(holdReply, "db", "host", 1), strings.Replace(holdReply, "mysql", "", 1),
		strings.Replace(holdReply, "mysql", "db", 1), strings.Replace(holdReply, "burst", "hold", 1),
		strings.Replace(holdReply, "burst", "unknown", 1), strings.Replace(holdReply, "hold", "unknown", 1),
		strings.Replace(holdReply, "{", `{"primary":"burst",`, 1), strings.Replace(holdReply, "{", `{"confirmed":"true",`, 1),
		holdReply + "{}", lessonFakeKey, strings.Repeat(" ", 2049) + holdReply,
	} {
		r := rcaOutput(t, cloudTransport(func(*http.Request) (*http.Response, error) { return cloudResponse(200, ollamaFixture(raw)), nil }), "-live")
		if r.Fallback != "invalid" || r.Source != "rules" || r.Priority.Primary != "hold" || r.Usage == nil || r.Usage.Total != 189 || r.Requests != 1 {
			t.Fatal("错误接纳模型建议", r)
		}
	}
}

func TestRCAScopeAndFailure(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", "")
	deny := cloudTransport(func(*http.Request) (*http.Response, error) { t.Fatal("不应联网"); return nil, nil })
	for _, name := range []string{"missing", "quiet"} {
		if r := rcaOutput(t, deny, "-case", name, "-live"); r.Requests != 0 || r.Priority != nil {
			t.Fatal(r)
		}
	}
	for _, args := range [][]string{{"-live"}, {"-file", "x"}, {"-serve"}, {"-endpoint", "x"}, {"-case", "bad"}, {"extra"}} {
		if err := builtins.rcaCLI(context.Background(), args, io.Discard, deny); err == nil {
			t.Fatal(args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(builtins.rcaCLI(ctx, []string{"-live"}, io.Discard, deny), context.Canceled) {
		t.Fatal("取消未传播")
	}
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	for status, reason := range map[int]string{401: "auth", 429: "rate_limit", 503: "unavailable", 0: "timeout"} {
		r := rcaOutput(t, cloudTransport(func(*http.Request) (*http.Response, error) {
			if status == 0 {
				return nil, context.DeadlineExceeded
			}
			return cloudResponse(status, lessonFakeKey), nil
		}), "-live")
		if r.Source != "rules" || r.Fallback != reason || r.Requests != 1 || r.Usage != nil || r.Priority.Primary != "hold" {
			t.Fatal(status, r)
		}
	}
}
