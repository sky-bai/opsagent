package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const lessonFakeKey = "lesson-test-placeholder"

type cloudTransport func(*http.Request) (*http.Response, error)

func (f cloudTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	return f(r)
}

func cloudResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func deepSeekFixture(content string) string {
	return fmt.Sprintf(`{"choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":180,"completion_tokens":6,"total_tokens":186}}`, content)
}

func deepSeekOutput(t *testing.T, rt http.RoundTripper, args ...string) cloudRun {
	t.Helper()
	var out bytes.Buffer
	if err := builtins.cloudCLI(context.Background(), deepSeek, args, &out, rt); err != nil {
		t.Fatal(err)
	}
	var got cloudRun
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || strings.Contains(out.String(), lessonFakeKey) {
		t.Fatal("结果格式或脱敏失败")
	}
	return got
}

func TestDeepSeekContract(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", lessonFakeKey)
	var sent []byte
	rt := cloudTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != deepSeekEndpoint || req.Method != "POST" || req.Header.Get("Content-Type") != "application/json" ||
			req.Header.Get("Authorization") != "Bearer "+lessonFakeKey {
			t.Fatal("请求地址或请求头不符合预期")
		}
		var err error
		sent, err = io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		return cloudResponse(200, deepSeekFixture(`{"next":"db"}`)), nil
	})
	preview := deepSeekOutput(t, rt)
	if preview.Mode != "offline_preview" || preview.Requests != 0 || sent != nil || preview.Step.Next != "host" {
		t.Fatal(preview.Mode)
	}
	got := deepSeekOutput(t, rt, "-live")
	var compact bytes.Buffer
	if err := json.Compact(&compact, preview.Preview); err != nil || !bytes.Equal(sent, compact.Bytes()) {
		t.Fatal("请求预览与发送内容不同")
	}
	var body struct {
		Model    string
		Messages []chatMessage
		Format   map[string]string `json:"response_format"`
		Thinking map[string]string
		Max      int `json:"max_tokens"`
		Stream   bool
	}
	if json.Unmarshal(sent, &body) != nil || body.Model != deepSeekModel || body.Format["type"] != "json_object" || body.Thinking["type"] != "disabled" ||
		body.Stream || body.Max != 64 || len(body.Messages) != 2 || !strings.Contains(body.Messages[0].Content, "JSON") {
		t.Fatal("请求体错误")
	}
	for _, s := range []string{lessonFakeKey, "orders-api", "wait_ms", "1450", "oldest_trx_ms"} {
		if bytes.Contains(sent, []byte(s)) {
			t.Fatal("带入无关数据或未读指标")
		}
	}
	var input struct {
		Observations History
		Allowed      []string
	}
	if json.Unmarshal([]byte(body.Messages[1].Content), &input) != nil || !reflect.DeepEqual(input.Observations, preview.Step.Observations) ||
		!slices.Equal(input.Allowed, []string{"host", "db", "sql"}) {
		t.Fatal(input)
	}
	if got.Mode != "live" || got.Status != 200 || got.Requests != 1 || len(got.Preview) != 0 || got.Usage == nil ||
		got.Usage.Total != 186 || got.Step.PromptTokens != 180 || got.Step.OutputTokens != 6 || got.Step.Source != "model" ||
		got.Step.Next != "db" || got.Step.Fallback != "" || len(got.Step.Observations) != 2 {
		t.Fatal(got)
	}
	t.Logf("模拟 HTTP 200，规则 %s，模型建议 %s，模拟用量 %d + %d", preview.Step.Next, got.Step.Next, got.Usage.Prompt, got.Usage.Completion)
}

func TestDeepSeekFailure(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", lessonFakeKey)
	for _, tc := range []struct {
		status int
		reason string
	}{
		{400, "bad_request"}, {401, "auth"}, {402, "balance"}, {403, "auth"}, {422, "bad_request"}, {429, "rate_limit"},
		{503, "unavailable"}, {307, "unavailable"}, {0, "unavailable"}, {-1, "timeout"},
	} {
		calls := 0
		got := deepSeekOutput(t, cloudTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			if tc.status == 0 {
				return nil, errors.New(lessonFakeKey)
			}
			if tc.status < 0 {
				return nil, context.DeadlineExceeded
			}
			res := cloudResponse(tc.status, lessonFakeKey)
			res.Header.Set("Location", "https://example.invalid/")
			return res, nil
		}), "-live")
		if calls != 1 || got.Requests != 1 || got.Step.Fallback != tc.reason || got.Step.Source != "rules" || got.Step.Next != "host" || got.Usage != nil {
			t.Fatal(tc, got)
		}
	}
}

func TestDeepSeekInvalidCompletion(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", lessonFakeKey)
	valid := deepSeekFixture(`{"next":"db"}`)
	for _, s := range []string{
		deepSeekFixture(" "), deepSeekFixture(""), deepSeekFixture(`{"next":"mysql"}`), deepSeekFixture(`{"next":"logs"}`),
		deepSeekFixture(`{"next":"db","note":"x"}`), deepSeekFixture(`{"next":"db","next":"host"}`),
		deepSeekFixture(`{"next":"db"}{}`), deepSeekFixture(lessonFakeKey),
		strings.Replace(valid, `"stop"`, `"length"`, 1),
		strings.Replace(valid, `"assistant"`, `"user"`, 1),
	} {
		got := deepSeekOutput(t, cloudTransport(func(*http.Request) (*http.Response, error) { return cloudResponse(200, s), nil }), "-live")
		if got.Step.Fallback != "invalid" || got.Step.Next != "host" || got.Step.Source != "rules" || got.Usage == nil || got.Usage.Total != 186 {
			t.Fatal(got)
		}
	}
	for _, s := range []string{"{}", "not json", strings.Repeat("x", 65537), `{"choices":[{},{}]}`} {
		if _, err := parseDeepSeek([]byte(s), new(cloudRun)); !errors.Is(err, errModelOutput) {
			t.Fatal(err)
		}
	}
	incomplete := strings.Replace(valid, `"completion_tokens":6,"total_tokens":186`, `"total_tokens":180`, 1)
	missing := new(cloudRun)
	if _, err := parseDeepSeek([]byte(incomplete), missing); err != nil || missing.Usage != nil {
		t.Fatal("缺失输出用量不能推断为零")
	}
	run := new(cloudRun)
	if _, err := parseDeepSeek([]byte(strings.Replace(valid, "186", "0", 1)), run); err != nil || run.Usage != nil {
		t.Fatal("不应使用不一致的用量")
	}
}

func TestDeepSeekScope(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	noNetwork := cloudTransport(func(*http.Request) (*http.Response, error) { t.Fatal("不应该发出请求"); return nil, nil })
	for _, args := range [][]string{{"-live"}, {"-file", exampleDir + "slow.json"}, {"-serve"}, {"-model", "x"}, {"-endpoint", "x"}, {"-key", "x"}, {"-case", "nope"}, {"-after", "api,mysql"}, {"-after", ""}, {"extra"}} {
		if err := builtins.cloudCLI(context.Background(), deepSeek, args, io.Discard, noNetwork); err == nil {
			t.Fatal(args)
		}
	}
	for _, prefix := range []string{"api", "api,host,logs,db,sql"} {
		name := "quiet"
		if prefix != "api" {
			name = "mysql-pool"
		}
		v := deepSeekOutput(t, noNetwork, "-case", name, "-after", prefix, "-live")
		if v.Mode != "rules_only" || v.Requests != 0 || len(v.Step.Allowed) > 1 {
			t.Fatal(v)
		}
	}
	var out bytes.Buffer
	if err := Run(context.Background(), []string{"deepseek"}, &out); err != nil || !strings.Contains(out.String(), "offline_preview") {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := builtins.cloudCLI(ctx, deepSeek, []string{"-live"}, io.Discard, noNetwork); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDeepSeekTimeout(t *testing.T) {
	run := new(cloudRun)
	query := builtins.cloudQuery(deepSeek, lessonFakeKey, cloudTransport(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	}), run)
	planner := newAlertPlanner(query)
	planner.timeout = 10 * time.Millisecond
	step, err := replayNext(context.Background(), sample(t, "mysql-pool"), []string{"api", "logs"}, planner)
	if err != nil || step.Fallback != "timeout" || step.Source != "rules" || step.Next != "host" {
		t.Fatal(step, err)
	}
}
