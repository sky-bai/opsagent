package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

const diagnosePath = "/v1/diagnose"

func requestSnapshot(h http.Handler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, diagnosePath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestHTTPParity(t *testing.T) {
	h := testHandler(t, builtins)
	for _, name := range cases() {
		t.Run(name, func(t *testing.T) {
			path := "examples/" + name + ".json"
			raw, err := examples.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := cli(context.Background(), []string{"-file", path, "-json"}, &out); err != nil {
				t.Fatal(err)
			}
			w := requestSnapshot(h, string(raw))
			if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
				t.Fatal(w.Code, w.Header(), w.Body)
			}
			var got, want Report
			if err := json.Unmarshal(out.Bytes(), &want); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if want.Source != "本地快照" || got.Source != "HTTP 快照" || got.Planner != "离线规则" {
				t.Fatal(got.Source, got.Planner)
			}
			want.Source = got.Source
			if !reflect.DeepEqual(got, want) {
				t.Fatal(got, want)
			}
			var route []string
			for _, o := range got.Evidence {
				route = append(route, o.Tool)
			}
			t.Logf("HTTP %d %s → %v，缺失 %v，线索 %d 条", w.Code, got.Service, route, got.Missing, len(got.Findings))
		})
	}
}

// 在第一个工具中暂停，确保两份排查确实重叠。两个请求共享同一个注册中心。
func TestHTTPIsolation(t *testing.T) {
	arrived := make(chan string, 2)
	release := make(chan struct{})
	tools := builtinTools()
	for i, tool := range tools {
		if name := tool.Spec().Name; name == "api" || name == "mq" {
			item := tool.(metricTool)
			check := item.check
			item.check = func(v map[string]int, flag func(bool, string)) {
				arrived <- name
				<-release
				check(v, flag)
			}
			tools[i] = item
		}
	}
	h := testHandler(t, mustRegistry(tools...))
	results := make(chan *httptest.ResponseRecorder, 2)
	for _, name := range []string{"slow", "mq"} {
		raw, err := examples.ReadFile("examples/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		go func() { results <- requestSnapshot(h, string(raw)) }()
	}
	for i := 0; i < 2; i++ {
		select {
		case name := <-arrived:
			t.Log("入口暂停", name)
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatal("两个请求没有同时进入工具")
		}
	}
	close(release)
	expected := map[string]string{"orders-api": "api host logs db sql", "billing-consumer": "mq host logs"}
	for i := 0; i < 2; i++ {
		w := <-results
		var got Report
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatal(w.Code, w.Body)
		}
		var route []string
		for _, o := range got.Evidence {
			route = append(route, o.Tool)
		}
		want, ok := expected[got.Service]
		if !ok || strings.Join(route, " ") != want {
			t.Fatal(got)
		}
		if got.Service == "orders-api" && got.Evidence.get("logs").Values["pool_timeouts"] != 86 ||
			got.Service == "billing-consumer" && got.Evidence.get("logs").Values["consumer_errors"] != 130 {
			t.Fatal(got)
		}
		delete(expected, got.Service)
		t.Logf("%s → %v，日志 %v", got.Service, route, got.Evidence.get("logs").Values)
	}
}

func TestHTTPBoundary(t *testing.T) {
	h := testHandler(t, builtins)
	raw, err := examples.ReadFile("examples/slow.json")
	if err != nil {
		t.Fatal(err)
	}
	valid := string(raw)
	limit := valid + strings.Repeat(" ", maxSnapshotBytes-len(raw))
	if w := requestSnapshot(h, limit); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	for _, tc := range []struct {
		name, body, code string
		status           int
	}{
		{"empty", "", "invalid_snapshot", 400},
		{"unknown", `{"file":"secret.json"}`, "invalid_snapshot", 400},
		{"model", strings.Replace(valid, "{", `{"model":"secret",`, 1), "invalid_snapshot", 400},
		{"duplicate", strings.Replace(valid, "{", `{"service":"secret",`, 1), "invalid_snapshot", 400},
		{"trailing", valid + "{}", "invalid_snapshot", 400},
		{"bad-metric", strings.Replace(valid, `"cpu_pct": 32`, `"cpu_pct": 101`, 1), "invalid_snapshot", 400},
		{"query", valid, "unexpected_query", 400},
		{"oversize", limit + " ", "snapshot_too_large", 413},
		{"chunked", limit + " ", "snapshot_too_large", 413},
		{"type", valid, "json_required", 415},
		{"encoding", valid, "json_required", 415},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", diagnosePath, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			switch tc.name {
			case "query":
				r.URL.RawQuery = "model=secret"
			case "type":
				r.Header.Set("Content-Type", "text/plain")
			case "encoding":
				r.Header.Set("Content-Encoding", "gzip")
			case "chunked":
				r.ContentLength = -1
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status || strings.TrimSpace(w.Body.String()) != fmt.Sprintf(`{"error":%q}`, tc.code) {
				t.Fatal(w.Code, w.Body)
			}
		})
	}
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", diagnosePath, 405}, {"POST", "/healthz", 405}, {"GET", "/unknown", 404},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status {
			t.Fatal(tc, w.Code)
		}
	}
}

func TestHTTPContext(t *testing.T) {
	raw, err := examples.ReadFile("examples/mq.json")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tools := builtinTools()
	calls := 0
	for i, tool := range tools {
		item, ok := tool.(metricTool)
		if !ok {
			continue
		}
		check := item.check
		item.check = func(v map[string]int, flag func(bool, string)) { calls++; check(v, flag); cancel() }
		tools[i] = item
	}
	req := httptest.NewRequest("POST", diagnosePath, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	testHandler(t, mustRegistry(tools...)).ServeHTTP(w, req.WithContext(ctx))
	if calls != 1 || w.Body.Len() != 0 {
		t.Fatal(calls, w.Body)
	}
	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	w = httptest.NewRecorder()
	req = httptest.NewRequest("POST", diagnosePath, bytes.NewReader(raw)).WithContext(expired)
	req.Header.Set("Content-Type", "application/json")
	testHandler(t, builtins).ServeHTTP(w, req)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "diagnosis_timeout") {
		t.Fatal(w.Code, w.Body)
	}
	t.Log("首轮取消后只读取了 mq，过期请求返回", w.Code)
}

func TestHTTPFlags(t *testing.T) {
	for _, args := range [][]string{{"-port", "8080"}, {"-serve", "-port", "-1"}, {"-serve", "-port", "65536"}, {"-serve", "-model", "demo"}, {"-serve", "-file", "absent.json"}, {"-serve", "-case", "slow"}, {"-serve", "-tools"}, {"-serve", "-json"}, {"-serve", "-tool", "db"}} {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := cli(ctx, args, io.Discard); err == nil {
			t.Fatal(args)
		}
	}
}

// 走真正的 -serve 启动分支，使用系统分配的本机端口。退出前等服务关闭。
func TestHTTPService(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	done := make(chan error, 1)
	go func() {
		err := cli(ctx, []string{"-serve", "-port", "0"}, writer)
		writer.CloseWithError(err)
		done <- err
	}()
	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimPrefix(strings.TrimSpace(line), "OpsAgent ")
	if !strings.HasPrefix(base, "http://127.0.0.1:") {
		t.Fatal(base)
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{}}
	defer client.CloseIdleConnections()
	res, err := client.Get(base + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	health, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || res.StatusCode != 200 || strings.TrimSpace(string(health)) != `{"status":"ok"}` {
		t.Fatal(res.StatusCode, string(health), err)
	}
	t.Log("GET /healthz", res.StatusCode, string(health))
	raw, err := examples.ReadFile("examples/slow.json")
	if err != nil {
		t.Fatal(err)
	}
	res, err = client.Post(base+diagnosePath, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	var result Report
	err = json.NewDecoder(res.Body).Decode(&result)
	res.Body.Close()
	if err != nil || res.StatusCode != 200 || result.Service != "orders-api" || len(result.Findings) != 1 {
		t.Fatal(res.StatusCode, err, result)
	}
	t.Log("POST", diagnosePath, res.StatusCode, result.Service, result.Findings[0].Hypothesis)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(12 * time.Second):
		t.Fatal("服务未正常退出")
	}
	t.Log("已停止监听")
}
