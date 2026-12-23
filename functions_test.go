package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func functionFixture(calls string) string {
	return fmt.Sprintf(`{"done":true,"done_reason":"stop","message":{"role":"assistant","content":"","tool_calls":[%s]},"prompt_eval_count":250,"eval_count":17}`, calls)
}

const dbFixture = `{"type":"function","function":{"index":0,"name":"db","arguments":{"metric":"wait_ms"}}}`

func TestFunctionDemo(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	deny := cloudTransport(func(*http.Request) (*http.Response, error) { t.Fatal("意外联网"); return nil, nil })
	r := loopOutput(t, deny, "-functions")
	if !r.Functions || r.Requests != 0 || r.Mode != "offline_demo" || len(r.Rounds) != 4 || r.Rounds[0].Call != nil {
		t.Fatal(r)
	}
	for i, value := range []int{1450, 3, 0} {
		d := r.Rounds[i+1]
		if d.Source != "demo" || d.Call == nil || d.Result == nil || d.Result.Value == nil || *d.Result.Value != value || d.Result.Metric != d.Call.Arguments.Metric {
			t.Fatal(d)
		}
	}
	if r.Report.Evidence.get("db").Values["capacity"] != 100 {
		t.Fatal("本地报告需要保留完整观测")
	}
	var out bytes.Buffer
	if err := cli(context.Background(), []string{"loop", "-functions", "-case", "quiet"}, &out); err != nil || !strings.Contains(out.String(), `"request_attempts": 0`) {
		t.Fatal(err)
	}
}

func TestFunctionFeedback(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	calls := 0
	r := loopOutput(t, cloudTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != ollamaCloud.endpoint || req.Header.Get("Authorization") != "Bearer "+lessonFakeKey {
			t.Fatal("平台或凭据错误")
		}
		data, err := io.ReadAll(req.Body)
		var body struct {
			Messages []struct {
				Role, Content string
				Calls         []struct{ Function metricCall } `json:"tool_calls"`
				Tool          string                          `json:"tool_name"`
			}
			Tools []struct {
				Type     string
				Function struct {
					Name       string
					Parameters struct {
						Required   []string
						Properties map[string]struct{ Enum []string }
					}
				}
			}
		}
		if err != nil || json.Unmarshal(data, &body) != nil || bytes.Contains(data, []byte(lessonFakeKey)) || bytes.Contains(data, []byte("orders-api")) || bytes.Contains(data, []byte("oldest_trx_ms\":800")) {
			t.Fatal("请求范围错误")
		}
		var tools []string
		for _, tool := range body.Tools {
			f := tool.Function
			if tool.Type != "function" || !slices.Equal(f.Parameters.Required, []string{"metric"}) {
				t.Fatal("函数声明错误")
			}
			if f.Name == "db" && !slices.Equal(f.Parameters.Properties["metric"].Enum, []string{"in_use", "capacity", "wait_ms"}) {
				t.Fatal("指标范围错误")
			}
			tools = append(tools, f.Name)
		}
		m := body.Messages
		switch calls {
		case 1:
			if !slices.Equal(tools, []string{"host", "db", "sql"}) || len(m) != 2 || !strings.Contains(m[1].Content, "pool_timeouts") || bytes.Contains(data, []byte("1450")) {
				t.Fatal("首轮不应含未读结果")
			}
			return cloudResponse(200, functionFixture(dbFixture)), nil
		case 2:
			if !slices.Equal(tools, []string{"host", "sql", "mysql"}) || len(m) != 4 || m[2].Role != "assistant" || len(m[2].Calls) != 1 || m[2].Calls[0].Function.Arguments.Metric != "wait_ms" || m[3].Role != "tool" || m[3].Tool != "db" || m[3].Content != `{"metric":"wait_ms","value":1450}` || bytes.Contains(data, []byte("in_use")) || bytes.Contains(data, []byte("capacity")) {
				t.Fatal("未准确回传指定指标")
			}
			return cloudResponse(200, functionFixture(`{"function":{"name":"mysql","arguments":{"metric":"lock_waiters"}}}`)), nil
		case 3:
			if len(m) != 6 || m[5].Tool != "mysql" || m[5].Content != `{"metric":"lock_waiters","value":0}` || !slices.Equal(tools, []string{"host", "sql"}) {
				t.Fatal("零值或历史回传错误")
			}
			return cloudResponse(200, functionFixture(`{"function":{"name":"sql","arguments":{"metric":"max_ms"}}}`)), nil
		default:
			t.Fatal("超额调用")
		}
		return nil, nil
	}), "-functions", "-live")
	if calls != 3 || r.Requests != 3 || r.KnownTokens != 801 || r.Disabled != "" || *r.Rounds[3].Result.Value != 650 || loopPath(r.Report.Evidence) != "api,logs,db,mysql,sql,host" {
		t.Fatal(r)
	}
}

func TestFunctionReject(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	for _, call := range []string{"", dbFixture + "," + dbFixture, strings.Replace(dbFixture, "db", "mysql", 1),
		strings.Replace(dbFixture, "wait_ms", "count", 1), strings.Replace(dbFixture, "wait_ms", "WAIT_MS", 1),
		strings.Replace(dbFixture, `"metric":"wait_ms"`, `"metric":1`, 1),
		strings.Replace(dbFixture, `"metric":"wait_ms"`, "", 1),
		strings.Replace(dbFixture, `"metric":`, `"metric":"capacity","metric":`, 1),
		strings.Replace(dbFixture, `"metric":`, `"service":"other","metric":`, 1),
		strings.Replace(dbFixture, "db", "logs", 1), strings.Replace(dbFixture, "db", "exec", 1)} {
		r := loopOutput(t, cloudTransport(func(*http.Request) (*http.Response, error) { return cloudResponse(200, functionFixture(call)), nil }), "-functions", "-live")
		if r.Requests != 1 || r.Disabled != "invalid" || r.Rounds[1].Call != nil || r.Rounds[1].Result != nil || r.Rounds[1].Next != "host" || r.KnownTokens != 267 {
			t.Fatal(call, r)
		}
	}
}

func TestFunctionReadChecks(t *testing.T) {
	c := &metricCall{Name: "db"}
	c.Arguments.Metric = "wait_ms"
	l := loopSession{reg: builtins}
	l.result.Rounds = []loopRound{{Call: c, Decision: Decision{Allowed: []string{"db", "host"}}}}
	calls := 0
	read := l.functionReader(func(name string) (Observation, error) { calls++; return Observation{Tool: name, Missing: true}, nil })
	if _, err := read("host"); err == nil || calls != 0 {
		t.Fatal("不应执行错误的工具")
	}
	if _, err := read("db"); err != nil || calls != 1 || !l.result.Rounds[0].Result.Missing || l.result.Rounds[0].Result.Value != nil {
		t.Fatal("缺失与零值不可混淆")
	}
}
