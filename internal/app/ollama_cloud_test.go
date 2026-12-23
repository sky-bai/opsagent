package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func ollamaFixture(content string) string {
	return fmt.Sprintf(`{"done":true,"done_reason":"stop","message":{"role":"assistant","content":%q},"prompt_eval_count":182,"eval_count":7}`, content)
}

func ollamaOutput(t *testing.T, rt http.RoundTripper, args ...string) cloudRun {
	t.Helper()
	var out bytes.Buffer
	if err := builtins.cloudCLI(context.Background(), ollamaCloud, args, &out, rt); err != nil {
		t.Fatal(err)
	}
	var run cloudRun
	if json.Unmarshal(out.Bytes(), &run) != nil || strings.Contains(out.String(), lessonFakeKey) || run.Provider != "ollama-cloud" {
		t.Fatal("输出格式、供应商或凭据脱敏不符合预期")
	}
	return run
}

func TestOllamaCloudContract(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "other-provider")
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	var preview bytes.Buffer
	if err := Run(context.Background(), []string{"ollama-cloud"}, &preview); err != nil {
		t.Fatal(err)
	}
	var run cloudRun
	if json.Unmarshal(preview.Bytes(), &run) != nil || run.Mode != "offline_preview" || run.Requests != 0 || run.Step.Next != "host" || run.Provider != "ollama-cloud" || run.Model != "deepseek-v4.1-flash" {
		t.Fatal("默认预览失败")
	}
	calls := 0
	got := ollamaOutput(t, cloudTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "POST" || r.URL.String() != "https://ollama.com/api/chat" || r.Header.Get("Authorization") != "Bearer "+lessonFakeKey || r.Header.Get("Content-Type") != "application/json" {
			t.Fatal("接口或凭据来源错误")
		}
		sent, err := io.ReadAll(r.Body)
		var compact bytes.Buffer
		if err != nil || json.Compact(&compact, run.Preview) != nil || !bytes.Equal(compact.Bytes(), sent) {
			t.Fatal("实发内容与预览不一致")
		}
		for _, s := range []string{lessonFakeKey, "other-provider", "orders-api", "wait_ms", "oldest_trx_ms", "1450"} {
			if strings.Contains(preview.String(), s) {
				t.Fatal("泄漏无关信息")
			}
		}
		var body struct {
			Model         string
			Messages      []chatMessage
			Think, Stream *bool
			Options       map[string]int
		}
		dec := json.NewDecoder(bytes.NewReader(sent))
		dec.DisallowUnknownFields()
		if dec.Decode(&body) != nil || body.Model != run.Model || body.Think == nil || *body.Think || body.Stream == nil || *body.Stream || body.Options["num_predict"] != 128 || len(body.Messages) != 2 ||
			!strings.Contains(body.Messages[0].Content, "JSON") || !strings.Contains(body.Messages[1].Content, `"pool_timeouts":86`) || !strings.Contains(body.Messages[1].Content, `"allowed":["host","db","sql"]`) {
			t.Fatal("请求体未遵守云端协议")
		}
		return cloudResponse(200, ollamaFixture(`{"next":"db"}`)), nil
	}), "-live")
	if calls != 1 || got.Requests != 1 || got.Mode != "live" || got.Status != 200 || got.Usage == nil || got.Usage.Total != 189 || got.Step.PromptTokens != 182 || got.Step.OutputTokens != 7 || got.Step.Source != "model" || got.Step.Next != "db" || got.Step.Fallback != "" || len(got.Preview) != 0 {
		t.Fatal(got)
	}
}

func TestOllamaCloudFallback(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	for _, tc := range []struct {
		status int
		reason string
	}{
		{401, "auth"}, {402, "balance"}, {403, "auth"}, {404, "not_found"}, {429, "rate_limit"}, {503, "unavailable"}, {307, "unavailable"}, {0, "timeout"},
	} {
		calls := 0
		got := ollamaOutput(t, cloudTransport(func(*http.Request) (*http.Response, error) {
			calls++
			if tc.status == 0 {
				return nil, context.DeadlineExceeded
			}
			res := cloudResponse(tc.status, lessonFakeKey)
			res.Header.Set("Location", "https://example.invalid/")
			return res, nil
		}), "-live")
		if calls != 1 || got.Requests != 1 || got.Status != tc.status || got.Step.Next != "host" || got.Step.Source != "rules" || got.Step.Fallback != tc.reason || got.Usage != nil {
			t.Fatal(tc, got)
		}
	}
}

func TestOllamaCloudInvalid(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	valid := ollamaFixture(`{"next":"db"}`)
	for _, body := range []string{
		ollamaFixture(`{"next":"mysql"}`), ollamaFixture(`{"NEXT":"sql","next":"db"}`), ollamaFixture(`{"next":"db","next":"host"}`),
		ollamaFixture(`{"next":"db","note":"ok"}`), ollamaFixture(lessonFakeKey),
		strings.Replace(valid, "true", "false", 1), strings.Replace(valid, "stop", "length", 1),
		strings.Replace(valid, "assistant", "user", 1),
		strings.Replace(valid, `"role"`, `"tool_calls":[{}],"role"`, 1),
	} {
		got := ollamaOutput(t, cloudTransport(func(*http.Request) (*http.Response, error) { return cloudResponse(200, body), nil }), "-live")
		if got.Step.Next != "host" || got.Step.Source != "rules" || got.Step.Fallback != "invalid" || got.Usage == nil || got.Usage.Total != 189 {
			t.Fatal(got)
		}
	}
	for _, body := range []string{"", "{}", strings.Repeat(" ", 65536) + valid, `{"error":"bad"}`, deepSeekFixture(`{"next":"db"}`)} {
		if _, err := parseOllamaCloud([]byte(body), new(cloudRun)); err != errModelOutput {
			t.Fatal("错误响应被采纳")
		}
	}
	for _, body := range []string{strings.Replace(valid, `,"eval_count":7`, "", 1), strings.Replace(valid, `"eval_count":7`, `"eval_count":-1`, 1)} {
		run := new(cloudRun)
		choice, err := parseOllamaCloud([]byte(body), run)
		if err != nil || choice.Next != "db" || run.Usage != nil {
			t.Fatal("用量不可信时应留空")
		}
	}
}

func TestOllamaCloudScope(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", lessonFakeKey)
	t.Setenv("OLLAMA_API_KEY", "")
	deny := cloudTransport(func(*http.Request) (*http.Response, error) { t.Fatal("意外访问网络"); return nil, nil })
	for _, args := range [][]string{{"-live"}, {"-file", exampleDir + "slow.json"}, {"-model", "x"}, {"-endpoint", "x"}, {"-key", "x"}, {"-serve"}, {"-after", "api,mysql"}} {
		if err := builtins.cloudCLI(context.Background(), ollamaCloud, args, io.Discard, deny); err == nil {
			t.Fatal(args)
		}
	}
	if got := ollamaOutput(t, deny, "-case", "quiet", "-after", "api", "-live"); got.Mode != "rules_only" || got.Requests != 0 {
		t.Fatal(got)
	}
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	t.Setenv("DEEPSEEK_API_KEY", "")
	if err := builtins.cloudCLI(context.Background(), deepSeek, []string{"-live"}, io.Discard, deny); err == nil {
		t.Fatal("不可借用另一平台密钥")
	}
}
