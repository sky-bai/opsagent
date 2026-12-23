package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testHandler(t *testing.T, reg *Registry) *apiHandler {
	t.Helper()
	h := reg.handler()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := h.alerts.shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return h
}

func instrumentAPI(before func()) *Registry {
	tools := builtinTools()
	for i, tool := range tools {
		if tool.Spec().Name != "api" {
			continue
		}
		entry := tool.(metricTool)
		check := entry.check
		entry.check = func(v map[string]int, flag func(bool, string)) { before(); check(v, flag) }
		tools[i] = entry
	}
	return mustRegistry(tools...)
}

func asyncAlert(h http.Handler, body, id string) *httptest.ResponseRecorder {
	req := alertRequest(body, id)
	req.URL.Path = "/v1/alerts/async"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func receipt(t *testing.T, w *httptest.ResponseRecorder, status int, dup bool) taskReceipt {
	t.Helper()
	var got taskReceipt
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Duplicate != dup || got.TaskID == "" || w.Header().Get("Location") != "/v1/tasks/"+got.TaskID {
		t.Fatal(w.Code, w.Body)
	}
	return got
}

func taskStatus(t *testing.T, h http.Handler, id, want string) taskView {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/tasks/"+id, nil))
	var view taskView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.ID != id || view.State != want || (view.Report != nil) != (want == succeeded || want == partial) {
		t.Fatal(w.Code, w.Body, want)
	}
	return view
}

func waitTask(t *testing.T, a *alertHandler, id string) {
	t.Helper()
	a.mu.Lock()
	job := a.tasks[id]
	a.mu.Unlock()
	if job == nil {
		t.Fatal("任务未登记")
	}
	select {
	case <-job.done:
	case <-time.After(5 * time.Second):
		t.Fatal("等待任务超时")
	}
}

// 把首批任务停在真实 api 工具中。这样结果只取决于容量，不依赖本机运行速度。
func TestPoolBurst(t *testing.T) {
	const n = 1000
	ready := make(chan struct{}, n)
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	var runs, active, peak atomic.Int32
	reg := instrumentAPI(func() {
		runs.Add(1)
		curr := active.Add(1)
		defer active.Add(-1)
		for prev := peak.Load(); curr > prev; prev = peak.Load() {
			if peak.CompareAndSwap(prev, curr) {
				break
			}
		}
		ready <- struct{}{}
		<-gate
	})
	h := testHandler(t, reg)
	raw := slowBody(t)
	send := func(i int) *httptest.ResponseRecorder {
		name := fmt.Sprintf("orders-%d", i)
		return asyncAlert(h, strings.Replace(raw, "orders-api", name, 1), name)
	}
	var admitted []taskReceipt
	accepted := make(map[string]bool)
	for i := 0; i < maxActiveAlerts; i++ {
		admitted = append(admitted, receipt(t, send(i), 202, false))
		select {
		case <-ready:
		case <-time.After(2 * time.Second):
			t.Fatal("工作协程未开始")
		}
	}
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, n)
	for i := maxActiveAlerts; i < n; i++ {
		go func() { <-start; results <- send(i) }()
	}
	close(start)
	rejected := 0
	for i := maxActiveAlerts; i < n; i++ {
		w := <-results
		if w.Code == 503 {
			if w.Header().Get("Retry-After") != "1" || !strings.Contains(w.Body.String(), "retry_alert") {
				t.Fatal(w.Body)
			}
			rejected++
			continue
		}
		admitted = append(admitted, receipt(t, w, 202, false))
	}
	if len(admitted) != maxActiveAlerts+queueCapacity || rejected != n-len(admitted) || len(h.alerts.queue) != queueCapacity || len(h.alerts.tasks) != len(admitted) {
		t.Fatal(len(admitted), rejected)
	}
	for i, r := range admitted {
		want := running
		if i >= maxActiveAlerts {
			want = queued
		}
		taskStatus(t, h, r.TaskID, want)
	}
	// 即使队列满了，同键投递也不能被拒绝或重复占位。
	if receipt(t, send(0), 202, true).TaskID != admitted[0].TaskID {
		t.Fatal("重复任务 ID 不一致")
	}
	t.Logf("不同告警 %d，执行中 %d，排队 %d，拒绝 %d", n, active.Load(), len(h.alerts.queue), rejected)
	release()
	for _, r := range admitted {
		accepted[r.EventID] = true
		waitTask(t, h.alerts, r.TaskID)
		if taskStatus(t, h, r.TaskID, succeeded).Report.Service != r.EventID {
			t.Fatal("报告串到了其他任务")
		}
	}
	if peak.Load() != maxActiveAlerts || int(runs.Load()) != len(admitted) {
		t.Fatal(peak.Load(), runs.Load())
	}
	t.Logf("已接收任务全部成功 %d，实测同时执行峰值 %d", runs.Load(), peak.Load())
	// 模拟调用方在流量回落后按批重投，被拒绝的投递不能留下去重占位。
	var pending []taskReceipt
	batches := 0
	flush := func() {
		batches++
		for _, r := range pending {
			waitTask(t, h.alerts, r.TaskID)
			if taskStatus(t, h, r.TaskID, succeeded).Report.Service != r.EventID {
				t.Fatal(r)
			}
		}
		pending = nil
	}
	for i := 0; i < n; i++ {
		if accepted[fmt.Sprintf("orders-%d", i)] {
			continue
		}
		pending = append(pending, receipt(t, send(i), 202, false))
		if len(pending) == queueCapacity {
			flush()
		}
	}
	if len(pending) > 0 {
		flush()
	}
	if runs.Load() != n || peak.Load() != maxActiveAlerts {
		t.Fatal(runs.Load(), peak.Load())
	}
	t.Logf("调用方分 %d 批重投 %d 条，最终成功 %d，执行峰值 %d", batches, rejected, runs.Load(), peak.Load())

}

func TestPoolLifecycle(t *testing.T) {
	entered := make(chan struct{})
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	var calls atomic.Int32
	h := testHandler(t, instrumentAPI(func() {
		if calls.Add(1) == 1 {
			close(entered)
			<-gate
		}
	}))
	raw := slowBody(t)
	req := alertRequest(raw, "first")
	req.URL.Path = "/v1/alerts/async"
	ctx, cancel := context.WithCancel(req.Context())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req.WithContext(ctx))
	cancel()
	id := receipt(t, w, 202, false).TaskID
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("排查没有启动")
	}
	taskStatus(t, h, id, running)
	release()
	waitTask(t, h.alerts, id)
	taskStatus(t, h, id, succeeded)
	if receipt(t, asyncAlert(h, raw, "second"), 200, true).TaskID != id {
		t.Fatal("报告未复用")
	}
	if !receiveAlert(t, h, alertRequest(raw, "sync")).Duplicate || calls.Load() != 1 {
		t.Fatal("同步、异步未共享任务")
	}
	changed := strings.Replace(raw, "3200", "4800", 1)
	next := receipt(t, asyncAlert(h, changed, "changed"), 202, false)
	if next.TaskID == id {
		t.Fatal("新证据被忽略")
	}
	if err := h.alerts.shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	taskStatus(t, h, next.TaskID, succeeded)
	if asyncAlert(h, raw, "late").Code != 503 {
		t.Fatal("关闭后仍在接收")
	}
	t.Log("提交返回 202，调用方取消后排查完成。同步和异步重复请求共用报告，关停排空新证据任务")
}

func TestPoolFailureRetry(t *testing.T) {
	var calls atomic.Int32
	h := testHandler(t, instrumentAPI(func() {
		if calls.Add(1) == 1 {
			panic("模拟故障")
		}
	}))
	now := time.Now()
	h.alerts.now = func() time.Time { return now }
	raw := slowBody(t)
	id := receipt(t, asyncAlert(h, raw, "bad"), 202, false).TaskID
	waitTask(t, h.alerts, id)
	if view := taskStatus(t, h, id, failed); view.Error != "diagnosis_failed" {
		t.Fatal(view)
	}
	now = now.Add(time.Second)
	retry := receipt(t, asyncAlert(h, raw, "retry"), 202, false)
	if retry.TaskID == id {
		t.Fatal("重试应获得新 ID")
	}
	waitTask(t, h.alerts, retry.TaskID)
	taskStatus(t, h, retry.TaskID, succeeded)
	now = now.Add(alertTTL - time.Second)
	for _, unknown := range []string{id, "unknown"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/tasks/"+unknown, nil))
		if w.Code != 404 || !strings.Contains(w.Body.String(), "task_not_found") {
			t.Fatal(w.Body)
		}
	}
	if receipt(t, asyncAlert(h, raw, "again"), 200, true).TaskID != retry.TaskID {
		t.Fatal("清理旧失败记录误删新任务")
	}
}

func TestPoolShutdown(t *testing.T) {
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	h := testHandler(t, instrumentAPI(func() { <-gate }))
	id := receipt(t, asyncAlert(h, slowBody(t), "halt"), 202, false).TaskID
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(h.alerts.shutdown(ctx), context.Canceled) {
		t.Fatal("未触发限时退出")
	}
	release()
	waitTask(t, h.alerts, id)
	if view := taskStatus(t, h, id, failed); view.Error != "shutdown" {
		t.Fatal(view)
	}
}

func TestPoolLoopback(t *testing.T) {
	h := testHandler(t, builtins)
	srv := httptest.NewServer(h)
	defer srv.Close()
	client := srv.Client()
	client.Timeout = 3 * time.Second
	req, err := http.NewRequest("POST", srv.URL+"/v1/alerts/async", strings.NewReader(slowBody(t)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header = alertRequest("", "demo-12").Header
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var got taskReceipt
	err = json.NewDecoder(res.Body).Decode(&got)
	res.Body.Close()
	path := res.Header.Get("Location")
	if err != nil || res.StatusCode != 202 || got.Duplicate || got.TaskID == "" || path != "/v1/tasks/"+got.TaskID {
		t.Fatal(err, res.StatusCode, got)
	}
	waitTask(t, h.alerts, got.TaskID)
	res, err = client.Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	var view taskView
	err = json.NewDecoder(res.Body).Decode(&view)
	res.Body.Close()
	if err != nil || res.StatusCode != 200 || view.ID != got.TaskID || view.State != succeeded || view.Report == nil || view.Report.Service != "orders-api" {
		t.Fatal(err, view)
	}
	t.Logf("POST 202 → GET %d %s %s", res.StatusCode, view.State, view.Report.Service)
}
