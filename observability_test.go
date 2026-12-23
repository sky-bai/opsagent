package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func observeGET(t *testing.T, h http.Handler, path string, status int, dst any) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(path, w.Code, w.Body)
	}
	if dst != nil {
		if err := json.Unmarshal(w.Body.Bytes(), dst); err != nil {
			t.Fatal(err)
		}
	}
	return w.Body.String()
}

func expectMetrics(t *testing.T, metrics string, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if !strings.Contains("\n"+metrics, "\n"+line+"\n") {
			t.Errorf("指标不符 %s", line)
		}
	}
}

func TestObservabilityIncident(t *testing.T) {
	start := time.Now().UTC()
	var offset atomic.Int64
	clock := func() time.Time { return start.Add(time.Duration(offset.Load())) }
	h := openLab(t, builtins, filepath.Join(t.TempDir(), "incident.db"), clock)
	h.alerts.mu.Lock()
	h.alerts.runAttempt = guardedDiagnosis(builtins, clock, func(_ context.Context, s Snapshot, name string) (Observation, error) {
		if s.Service == "private-7" && name == "api" {
			return Observation{}, errors.New("secret-credential")
		}
		if s.Service == "private-8" && name == "sql" {
			return Observation{}, errTemporary
		}
		return s.read(name)
	})
	h.alerts.mu.Unlock()
	raw := slowBody(t)
	body := func(i int) string { return strings.Replace(raw, "orders-api", fmt.Sprintf("private-%d", i), 1) }
	var ids []string
	for i := 0; i < 10; i++ {
		id := receipt(t, asyncAlert(h, body(i), "hidden-event"), 202, false).TaskID
		ids = append(ids, id)
		if i == 8 {
			for n := 1; n <= 2; n++ {
				v := waitRetry(t, h, id, n)
				expectMetrics(t, observeGET(t, h, "/metrics", 200, nil), "opsagent_retry_wait 1")
				// 分别前进 1.5 秒和 3 秒，覆盖退避抖动上界。耗时仅用于核对计量口径。
				offset.Add(int64(time.Duration(n) * 1500 * time.Millisecond))
				if clock().Before(*v.NextRetryAt) {
					t.Fatal("提前重试")
				}
				h.alerts.mu.Lock()
				h.alerts.wakeScheduler()
				h.alerts.mu.Unlock()
			}
		}
		waitTask(t, h.alerts, id)
		if i == 8 {
			var early monitorView
			observeGET(t, h, "/v1/monitor", 200, &early)
			if early.Completed != 9 || len(early.Alerts) != 0 {
				t.Fatal(early)
			}
		}
	}
	for range 2 {
		if receipt(t, asyncAlert(h, body(0), "hidden-event"), 200, true).TaskID != ids[0] {
			t.Fatal("重复投递未合并")
		}
	}
	if w := asyncAlert(h, "{}", "hidden-event"); w.Code != 400 {
		t.Fatal(w.Code)
	}
	var v monitorView
	monitor := observeGET(t, h, "/v1/monitor", 200, &v)
	if v.Deliveries != 13 || v.Accepted != 10 || v.Duplicates != 2 || v.Rejected != 1 || v.Completed != 10 || v.Succeeded != 7 || v.Partial != 2 || v.Failed != 1 || *v.PartialRatio != .2 || *v.FailureRatio != .1 || !slices.Equal(v.Alerts, []string{"high_partial_ratio", "high_failure_ratio"}) {
		t.Fatal(monitor)
	}
	metrics := observeGET(t, h, "/metrics", 200, nil)
	expectMetrics(t, metrics,
		`opsagent_deliveries_total{result="accepted"} 10`, `opsagent_deliveries_total{result="duplicate"} 2`, `opsagent_deliveries_total{result="invalid"} 1`,
		`opsagent_tasks_total{state="succeeded"} 7`, `opsagent_tasks_total{state="partial"} 2`, `opsagent_tasks_total{state="failed"} 1`,
		"opsagent_attempts_total 12", "opsagent_retries_scheduled_total 2", "opsagent_task_duration_seconds_count 10", "opsagent_task_duration_seconds_sum 4.5", "opsagent_retry_wait_duration_seconds_sum 4.5", "opsagent_retry_wait_duration_seconds_count 2",
		`opsagent_tool_reads_total{tool="sql",result="error"} 3`, `opsagent_tool_reads_total{tool="sql",result="blocked"} 1`, `opsagent_tool_reads_total{tool="sql",result="ok"} 7`,
		`opsagent_task_duration_seconds_bucket{le="3"} 9`, `opsagent_task_duration_seconds_bucket{le="5"} 10`)
	var logs, trace []taskEvent
	recent := observeGET(t, h, "/v1/events", 200, &logs)
	detail := observeGET(t, h, "/v1/tasks/"+ids[9]+"/trace", 200, &trace)
	if len(trace) != 9 || trace[0].Event != "accepted" || trace[6].Tool != "sql" || trace[6].Result != "circuit_open" || trace[8].Result != partial {
		t.Fatal(detail)
	}
	var linked []taskEvent
	for _, e := range logs {
		if e.ID == ids[9] {
			linked = append(linked, e)
		}
	}
	if !slices.Equal(linked, trace) {
		t.Fatal("无法关联任务事件")
	}
	for _, bad := range []string{"private-", "hidden-event", "secret-credential", "pool_timeouts", "1450ms"} {
		if strings.Contains(recent+detail+metrics+monitor, bad) {
			t.Fatal("泄露业务输入", bad)
		}
	}
	if strings.Contains(metrics, ids[9]) {
		t.Fatal("任务 ID 被用作指标标签")
	}
	for range 10 {
		taskStatus(t, h, ids[9], partial)
	}
	if metrics != observeGET(t, h, "/metrics", 200, nil) {
		t.Fatal("轮询抬高指标")
	}
	t.Log("五分钟窗口", monitor)
	t.Log("sql 读取成功 7 次，执行错误 3 次，熔断拒绝 1 次。12 次排查尝试，含 2 次重试")
	t.Log("模拟时钟下总耗时 4.5 秒，全部来自两次退避。10 个任务中 9 个不超过 3 秒，10 个不超过 5 秒")
	t.Log("最后一条任务的轨迹", detail)
	offset.Add(int64(300 * time.Second))
	var expired monitorView
	observeGET(t, h, "/v1/monitor", 200, &expired)
	if expired.Completed != 0 || expired.PartialRatio != nil || expired.FailureRatio != nil || len(expired.Alerts) > 0 {
		t.Fatal(expired)
	}
	observeGET(t, h, "/v1/tasks/"+ids[9]+"/trace", 404, nil)
	taskStatus(t, h, ids[9], partial)
}

func TestObservabilityRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "restart.db")
	now := time.Now()
	h := openLab(t, builtins, path, func() time.Time { return now })
	fakeAttempts(h.alerts, errTemporary)
	id := receipt(t, asyncAlert(h, slowBody(t), "restart"), 202, false).TaskID
	v := waitRetry(t, h, id, 1)
	stopLab(t, h)
	h = openLab(t, builtins, path, func() time.Time { return *v.NextRetryAt })
	waitTask(t, h.alerts, id)
	taskStatus(t, h, id, succeeded)
	expectMetrics(t, observeGET(t, h, "/metrics", 200, nil), "opsagent_restored_total 1", `opsagent_tasks_total{state="succeeded"} 1`, `opsagent_deliveries_total{result="accepted"} 0`, "opsagent_task_duration_seconds_count 0")
	var trace []taskEvent
	observeGET(t, h, "/v1/tasks/"+id+"/trace", 200, &trace)
	if trace[0].Event != "restored" {
		t.Fatal(trace)
	}
	stopLab(t, h)
	h = openLab(t, builtins, path, time.Now)
	taskStatus(t, h, id, succeeded)
	observeGET(t, h, "/v1/tasks/"+id+"/trace", 404, nil)
	expectMetrics(t, observeGET(t, h, "/metrics", 200, nil), `opsagent_tasks_total{state="succeeded"} 0`)
	t.Log("恢复任务不算新投递，不用剩余耗时估算全程。再重启只读取历史报告，终态不重复计数")
}

func TestObservabilitySaturation(t *testing.T) {
	gate := make(chan struct{})
	entered := make(chan struct{}, 40)
	resume := sync.OnceFunc(func() { close(gate) })
	h := testHandler(t, instrumentAPI(func() { entered <- struct{}{}; <-gate }))
	defer resume()
	raw := slowBody(t)
	var ids []string
	for i := 0; i < 40; i++ {
		body := strings.Replace(raw, "orders-api", fmt.Sprintf("test-%d", i), 1)
		id := receipt(t, asyncAlert(h, body, "test"), 202, false).TaskID
		ids = append(ids, id)
		if i < 8 {
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("未进入工具")
			}
		}
	}
	if asyncAlert(h, raw, "busy").Code != 503 {
		t.Fatal("容量未生效")
	}
	expectMetrics(t, observeGET(t, h, "/metrics", 200, nil), "opsagent_running 8", "opsagent_queued 32", `opsagent_deliveries_total{result="busy"} 1`)
	var v monitorView
	observeGET(t, h, "/v1/monitor", 200, &v)
	if !slices.Contains(v.Alerts, "capacity_full") {
		t.Fatal(v)
	}
	resume()
	for _, id := range ids {
		waitTask(t, h.alerts, id)
		observeGET(t, h, "/metrics", 200, nil)
	}
	var logs []taskEvent
	observeGET(t, h, "/v1/events", 200, &logs)
	if len(logs) != recentEvents || logs[len(logs)-1].Event != "finished" {
		t.Fatal(len(logs))
	}
	expectMetrics(t, observeGET(t, h, "/metrics", 200, nil), "opsagent_running 0", "opsagent_queued 0", `opsagent_tasks_total{state="succeeded"} 40`)
	t.Log("8 个运行、32 个排队，触发容量告警。放行后 40 个任务完成，事件日志只保留最近 256 条")
}

func TestObservabilityStorageFailure(t *testing.T) {
	h := openLab(t, builtins, filepath.Join(t.TempDir(), "store.db"), time.Now)
	if err := h.alerts.store.db.Close(); err != nil {
		t.Fatal(err)
	}
	if asyncAlert(h, slowBody(t), "fail").Code != 503 {
		t.Fatal("应拒绝写入")
	}
	var v monitorView
	observeGET(t, h, "/v1/monitor", 200, &v)
	if v.Rejected != 1 || v.Completed != 0 || !slices.Contains(v.Alerts, "storage_failed") {
		t.Fatal(v)
	}
	expectMetrics(t, observeGET(t, h, "/metrics", 200, nil), "opsagent_storage_failed 1", `opsagent_deliveries_total{result="storage_error"} 1`)
}

func TestObservabilityMissingAndDuration(t *testing.T) {
	h := testHandler(t, builtins)
	raw, err := examples.ReadFile("examples/missing.json")
	if err != nil {
		t.Fatal(err)
	}
	id := receipt(t, asyncAlert(h, string(raw), "missing"), 202, false).TaskID
	waitTask(t, h.alerts, id)
	taskStatus(t, h, id, succeeded)
	expectMetrics(t, observeGET(t, h, "/metrics", 200, nil), `opsagent_tool_reads_total{tool="sql",result="missing"} 1`, `opsagent_tool_reads_total{tool="sql",result="error"} 0`)
	var trace []taskEvent
	observeGET(t, h, "/v1/tasks/"+id+"/trace", 200, &trace)
	last := trace[len(trace)-1]
	if last.Seconds <= 0 || last.Event != "finished" || last.At.Before(trace[0].At) {
		t.Fatal(trace)
	}
	t.Logf("真实时钟单次本地排查耗时 %.6f 秒，原输入缺组与工具执行错误分别计数", last.Seconds)
}
