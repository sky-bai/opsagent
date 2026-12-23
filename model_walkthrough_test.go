package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// 实战 02：保留真正的 ollama 闭包与 HTTP 编解码，仅替换模型服务。
func TestModelWalkthrough(t *testing.T) {
	s := sample(t, "slow")
	api, err := s.read("api")
	if err != nil {
		t.Fatal(err)
	}
	h := History{api}
	options := h.candidates(s.plan())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		t.Logf("① %s %s  %s", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
		t.Logf("② HTTP 请求体 %s", body)
		var req struct {
			Messages []struct{ Role, Content string }
			Stream   *bool
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/chat" || r.Header.Get("Content-Type") != "application/json" ||
			json.Unmarshal(body, &req) != nil || req.Stream == nil || *req.Stream || len(req.Messages) != 2 ||
			req.Messages[0].Role != "system" || req.Messages[1].Role != "user" {
			t.Error("请求格式不符合预期")
			return
		}
		want := []string{"host", "logs", "db", "sql"}
		if !slices.Equal(options, want) || !strings.Contains(req.Messages[0].Content, "本轮动作有 host 主机资源使用率，logs 错误日志计数，db 数据库连接池，sql 慢查询统计。") {
			t.Errorf("本轮候选与说明不匹配 %v %s", options, req.Messages[0].Content)
		}
		for _, name := range builtins.names() {
			if !slices.Contains(want, name) && strings.Contains(req.Messages[0].Content, builtins.byName[name].Description) {
				t.Errorf("提示中包含候选以外的说明 %s", name)
			}
		}
		var data struct {
			Allowed      []string
			Observations History
		}
		content := req.Messages[1].Content
		t.Logf("③ user.content %s", content)
		if json.Unmarshal([]byte(content), &data) != nil || !slices.Equal(data.Allowed, options) ||
			len(data.Observations) != 1 || !data.Observations.has("api", "延迟升高") {
			t.Error("本轮应只包含已读取的 api 证据和当前候选")
			return
		}
		const response = `{"message":{"role":"assistant","content":"{\"next\":\"sql\"}"},"done":true}`
		t.Logf("④ 模拟 HTTP 响应 %s", response)
		io.WriteString(w, response)
	}))
	defer srv.Close()

	choose := ollama("demo", srv.URL+"/api/chat")
	name, err := choose(context.Background(), h, options)
	if err != nil || name != "sql" {
		t.Fatalf("name=%q err=%v", name, err)
	}
	t.Logf("⑤ 规划器返回 %q，是否属于本轮候选 %v", name, slices.Contains(options, name))
}

// 将相同响应先交给适配器，再走完整 run，核对在哪一层被拒绝。
func TestModelDecisionBoundary(t *testing.T) {
	for _, tc := range []struct {
		content     string
		decodeFails bool
	}{
		{`{"next":"sql","extra":"x"}`, true},
		{`{"next":"db","next":"sql"}`, true},
		{`{"next":"network"}`, false},
		{`{"next":"finish"}`, false},
		{`{}`, false},
	} {
		t.Run(tc.content, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": tc.content}})
			}))
			defer srv.Close()
			s := sample(t, "slow")
			choose := ollama("demo", srv.URL)
			api, err := s.read("api")
			if err != nil {
				t.Fatal(err)
			}
			prior := History{api}
			name, decodeErr := choose(context.Background(), prior, prior.candidates(s.plan()))
			calls := 0
			read := func(tool string) (Observation, error) { calls++; return s.read(tool) }
			h, runErr := run(context.Background(), s.plan(), read, choose)
			t.Logf("响应内容 %s → 适配器返回 %q, %v → 循环返回 %v，读取次数 %d", tc.content, name, decodeErr, runErr, calls)
			if (decodeErr != nil) != tc.decodeFails || runErr == nil || calls != 1 || len(h) != 1 || h[0].Tool != "api" {
				t.Fatal("意外的校验路径或工具执行")
			}
		})
	}
}

// 填充合法 JSON 尾随空格，只改变字节数。
func TestModelResponseSize(t *testing.T) {
	for _, n := range []int{65536, 65537} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			const body = `{"message":{"content":"{\"next\":\"sql\"}"}}`
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, body+strings.Repeat(" ", n-len(body)))
			}))
			defer srv.Close()
			name, err := ollama("demo", srv.URL)(context.Background(), nil, []string{"db", "sql"})
			t.Logf("%d 字节 → %q, %v", n, name, err)
			if n == 65536 && (err != nil || name != "sql") || n == 65537 && err == nil {
				t.Fatal("响应大小边界有误")
			}
		})
	}
}
