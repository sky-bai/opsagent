package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

const inspectTraceCall = `{"function":{"name":"inspect_trace","arguments":{"target":"r1"}}}`

type traceCloudOutput struct {
	Reason   string `json:"stop_reason"`
	Requests int    `json:"request_attempts"`
	Tokens   int    `json:"known_tokens"`
}

func runTraceCloud(t *testing.T, rt cloudTransport) traceCloudOutput {
	t.Helper()
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	var out bytes.Buffer
	if err := traceLoopCLI(context.Background(), []string{"-live", "-case", "parallel"}, &out, rt); err != nil {
		t.Fatal(err)
	}
	var got traceCloudOutput
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || strings.Contains(out.String(), lessonFakeKey) {
		t.Fatal("结果格式或脱敏失败")
	}
	if got.Reason == "invalid_call" && (strings.Contains(out.String(), "4000") || strings.Contains(out.String(), "pool_wait_ms")) {
		t.Fatal("非法调用不应产生取证结果")
	}
	return got
}

func TestTraceCloudFeedback(t *testing.T) {
	calls := 0
	got := runTraceCloud(t, func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != http.MethodPost || req.URL.String() != ollamaCloud.endpoint || req.Header.Get("Authorization") != "Bearer "+lessonFakeKey {
			t.Fatal("平台或授权错误")
		}
		data, err := io.ReadAll(req.Body)
		var body struct {
			Messages []struct {
				Role, Content string
				Tool          string `json:"tool_name"`
			}
			Tools []struct{ Function struct{ Name string } }
		}
		if err != nil || json.Unmarshal(data, &body) != nil {
			t.Fatal("请求格式错误")
		}
		for _, private := range []string{lessonFakeKey, "order-demo", strings.Repeat("c", 32), "1111111111111111", "2222222222222222", "3333333333333333", "4444444444444444", "5555555555555555", "6666666666666666"} {
			if bytes.Contains(data, []byte(private)) {
				t.Fatal("请求包含密钥或原始链路标识")
			}
		}
		tools := make(map[string]bool)
		for _, tool := range body.Tools {
			tools[tool.Function.Name] = true
		}
		switch calls {
		case 1:
			if len(body.Tools) != 2 || !tools["inspect_trace"] || !tools["finish"] || bytes.Contains(data, []byte("4000")) || bytes.Contains(data, []byte("pool_wait_ms")) {
				t.Fatal("首轮工具范围错误或提前发送了未读结果")
			}
			return cloudResponse(200, functionFixture(inspectTraceCall)), nil
		case 2:
			m := body.Messages
			if !tools["db_timing"] || len(m) == 0 {
				t.Fatal("第二轮未提供数据库计时工具或缺少上下文")
			}
			last := m[len(m)-1]
			if last.Role != "tool" || last.Tool != "inspect_trace" || !strings.Contains(last.Content, "mysql") || !strings.Contains(last.Content, "4000") || strings.Contains(last.Content, "pool_wait_ms") {
				t.Fatal("第二轮应回传已读链路摘要，不能提前回传连接等待")
			}
			return cloudResponse(200, functionFixture(`{"function":{"name":"db_timing","arguments":{"target":"n3"}}}`)), nil
		default:
			t.Fatal("核对后不应继续请求")
			return nil, nil
		}
	})
	if calls != 2 || got.Reason != "checked" || got.Requests != 2 || got.Tokens != 534 {
		t.Fatal(calls, got)
	}
}

func TestTraceCloudStop(t *testing.T) {
	ok := functionFixture(inspectTraceCall)
	for _, tc := range []struct {
		name         string
		status       int
		body, reason string
	}{
		{"forged_target", 200, strings.Replace(ok, "r1", "r9", 1), "invalid_call"},
		{"extra_argument", 200, strings.Replace(ok, `"target":`, `"sql":"extra","target":`, 1), "invalid_call"},
		{"unread_node", 200, functionFixture(`{"function":{"name":"db_timing","arguments":{"target":"n3"}}}`), "invalid_call"},
		{"multiple", 200, functionFixture(inspectTraceCall + "," + inspectTraceCall), "invalid_call"},
		{"auth", 401, lessonFakeKey, "auth"},
		{"no_usage", 200, strings.Replace(ok, `,"eval_count":17`, "", 1), "usage_unknown"},
		{"finish", 200, functionFixture(`{"function":{"name":"finish","arguments":{}}}`), "finish"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			got := runTraceCloud(t, func(*http.Request) (*http.Response, error) {
				calls++
				return cloudResponse(tc.status, tc.body), nil
			})
			if calls != 1 || got.Requests != 1 || got.Reason != tc.reason {
				t.Fatal(calls, got)
			}
		})
	}
}
