package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func alertRequest(body, id string) *http.Request {
	req := httptest.NewRequest("POST", "/v1/alerts", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Environment", "lab")
	req.Header.Set("X-Alert-Rule", "api-slow")
	req.Header.Set("X-Event-ID", id)
	return req
}

func slowBody(t *testing.T) string {
	t.Helper()
	data, err := examples.ReadFile("examples/slow.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func receiveAlert(t *testing.T, h http.Handler, req *http.Request) alertResult {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var result alertResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.EventID != req.Header.Get("X-Event-ID") || result.Report.Source != "Webhook 快照" || result.Report.Planner != "离线规则" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return result
}

// 在 api 实际执行时计数，避免仅检查接口返回的 duplicate 标志。
func countEntries(runs *atomic.Int32) *Registry {
	tools := builtinTools()
	for i, tool := range tools {
		if tool.Spec().Name == "api" {
			entry := tool.(metricTool)
			check := entry.check
			entry.check = func(v map[string]int, flag func(bool, string)) { runs.Add(1); check(v, flag) }
			tools[i] = entry
		}
	}
	return mustRegistry(tools...)
}

func TestWebhookTimeline(t *testing.T) {
	start := time.Date(2026, 1, 8, 10, 0, 0, 0, time.UTC)
	now := start
	var runs atomic.Int32
	a := newAlertHandler(countEntries(&runs), func() time.Time { return now })
	defer a.shutdown(context.Background())
	handler := http.HandlerFunc(a.handle)
	body := slowBody(t)
	var first Report
	for i, sec := range []int{0, 10, 20, 30, 40, 59, 60} {
		now = start.Add(time.Duration(sec) * time.Second)
		result := receiveAlert(t, handler, alertRequest(body, fmt.Sprintf("event-%d", i)))
		if i == 0 {
			first = result.Report
		}
		if result.Duplicate != (sec > 0 && sec < 60) || !reflect.DeepEqual(first, result.Report) {
			t.Fatal(result)
		}
		if sec < 60 && runs.Load() != 1 {
			t.Fatal(runs.Load())
		}
		t.Logf("%s %s duplicate=%t 累计排查 %d 次", now.Format("15:04:05"), result.EventID, result.Duplicate, runs.Load())
	}
	if runs.Load() != 2 {
		t.Fatal(runs.Load())
	}
}

func TestWebhookEvidence(t *testing.T) {
	h := testHandler(t, builtins)
	raw := slowBody(t)
	original := receiveAlert(t, h, alertRequest(raw, "e1"))
	if original.Duplicate {
		t.Fatal("首条重复")
	}
	for _, tc := range []struct {
		name, from, to string
		duplicate      bool
	}{
		{"另一个投递编号", "", "", true},
		{"格式变化", "{", "{\n", true},
		{"字段顺序", `"cpu_pct": 32, "memory_pct": 56`, `"memory_pct":56,"cpu_pct":32`, true},
		{"同一时刻", "14:00:00+08:00", "06:00:00Z", true},
		{"指标变化", "3200", "4800", false},
		{"不同服务", "orders-api", "other-api", false},
		{"新窗口", "14:00", "14:01", false},
		{"不同环境", "", "", false},
		{"不同规则", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := alertRequest(strings.Replace(raw, tc.from, tc.to, 1), "e2")
			switch tc.name {
			case "不同环境":
				req.Header.Set("X-Environment", "lab-2")
			case "不同规则":
				req.Header.Set("X-Alert-Rule", "api-errors")
			}
			got := receiveAlert(t, h, req)
			if got.Duplicate != tc.duplicate {
				t.Fatal(got)
			}
			if tc.name == "指标变化" && got.Report.Evidence.get("api").Values["p95_ms"] != 4800 {
				t.Fatal("误用了旧数据")
			}
		})
	}
	// 手动排查仍返回第十课原始结构。
	if w := requestSnapshot(h, raw); w.Code != 200 || strings.Contains(w.Body.String(), "duplicate") {
		t.Fatal(w.Body)
	}
}

func TestWebhookConcurrent(t *testing.T) {
	const n = 1000
	var runs atomic.Int32
	h := testHandler(t, countEntries(&runs))
	raw := slowBody(t)
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, n)
	for i := 0; i < n; i++ {
		go func() {
			req := alertRequest(raw, fmt.Sprintf("req-%d", i))
			w := httptest.NewRecorder()
			<-start
			h.ServeHTTP(w, req)
			results <- w
		}()
	}
	close(start)
	duplicates := 0
	for i := 0; i < n; i++ {
		w := <-results
		var got alertResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Report.Service != "orders-api" || len(got.Report.Findings) != 1 {
			t.Fatal(w.Code, w.Body)
		}
		if got.Duplicate {
			duplicates++
		}
	}
	if runs.Load() != 1 || duplicates != n-1 {
		t.Fatal(runs.Load(), duplicates)
	}
	t.Logf("%d 个并发请求，实际排查 %d 次，复用 %d 次", n, runs.Load(), duplicates)
}

func TestWebhookRetry(t *testing.T) {
	h := testHandler(t, builtins)
	raw := slowBody(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.ServeHTTP(httptest.NewRecorder(), alertRequest(raw, "cancelled").WithContext(ctx))
	if got := receiveAlert(t, h, alertRequest(raw, "retry")); got.Duplicate {
		t.Fatal("取消的请求不应占位")
	}
}

func TestWebhookCapacity(t *testing.T) {
	now := time.Now()
	a := newAlertHandler(builtins, func() time.Time { return now })
	defer a.shutdown(context.Background())
	s := sample(t, "slow")
	for i := 0; i < maxAlertKeys; i++ {
		job, dup, err := a.submit(alertKey{rule: fmt.Sprintf("r-%d", i)}, s)
		if err != nil || dup {
			t.Fatal(err)
		}
		<-job.done
	}
	w := httptest.NewRecorder()
	a.handle(w, alertRequest(slowBody(t), "next"))
	if w.Code != 503 || w.Header().Get("Retry-After") != "1" {
		t.Fatal(w.Code, w.Body)
	}
	now = now.Add(alertTTL)
	if got := receiveAlert(t, http.HandlerFunc(a.handle), alertRequest(slowBody(t), "retry")); got.Duplicate {
		t.Fatal(got)
	}
	if len(a.tasks) != 1 {
		t.Fatal("未清理过期记录")
	}
}

func TestWebhookValidation(t *testing.T) {
	h := testHandler(t, builtins)
	raw := slowBody(t)
	for _, header := range []string{"X-Environment", "X-Alert-Rule", "X-Event-ID"} {
		for _, values := range [][]string{nil, {"bad value"}, {"one", "two"}} {
			req := alertRequest(raw, "e1")
			req.Header[http.CanonicalHeaderKey(header)] = values
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_alert_headers") {
				t.Fatal(w.Code, w.Body)
			}
		}
	}
	for _, tc := range []struct {
		body string
		code int
	}{{"{}", 400}, {strings.Repeat(" ", maxSnapshotBytes+1), 413}} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, alertRequest(tc.body, "e1"))
		if w.Code != tc.code {
			t.Fatal(w.Code, w.Body)
		}
	}
	if receiveAlert(t, h, alertRequest(raw, "e1")).Duplicate {
		t.Fatal("非法输入污染了去重表")
	}
}

func TestWebhookLoopback(t *testing.T) {
	srv := httptest.NewServer(testHandler(t, builtins))
	defer srv.Close()
	client := srv.Client()
	client.Timeout = 5 * time.Second
	for i := 0; i < 2; i++ {
		req, err := http.NewRequest("POST", srv.URL+"/v1/alerts", strings.NewReader(slowBody(t)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header = alertRequest("", fmt.Sprintf("demo-%d", i)).Header
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var got alertResult
		err = json.NewDecoder(res.Body).Decode(&got)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || got.Duplicate != (i == 1) || got.Report.Service != "orders-api" {
			t.Fatal(err, res.StatusCode, got)
		}
		t.Logf("HTTP %d %s duplicate=%t", res.StatusCode, got.EventID, got.Duplicate)
	}
}
