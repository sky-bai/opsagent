package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetryPolicy(t *testing.T) {
	for _, tc := range []struct {
		err   error
		code  string
		retry bool
	}{
		{fmt.Errorf("读指标: %w", context.DeadlineExceeded), "diagnosis_timeout", true},
		{os.ErrDeadlineExceeded, "diagnosis_timeout", true},
		{fmt.Errorf("读指标: %w", errTemporary), "dependency_unavailable", true},
		{rateLimited{5 * time.Second}, "rate_limited", true},
		{rateLimited{31 * time.Second}, "rate_limited", false},
		{context.Canceled, "diagnosis_canceled", false},
		{errors.New("401 unauthorized"), "diagnosis_failed", false},
		{errors.New("timeout"), "diagnosis_failed", false},
	} {
		code, retry, minimum := classify(tc.err)
		if code != tc.code || retry != tc.retry {
			t.Fatal(tc.err, code, retry)
		}
		if !retry {
			continue
		}
		for i := 1; i < maxAttempts; i++ {
			d := retryDelay(i, minimum)
			base := time.Second << (i - 1)
			if d < max(base, minimum) || d >= max(base, minimum)+base/2 || d > maxDelay {
				t.Fatal(i, d)
			}
		}
	}
}

func TestRetryEvidence(t *testing.T) {
	h := testHandler(t, builtins)
	id := receipt(t, asyncAlert(h, slowBody(t), "evidence"), 202, false).TaskID
	waitTask(t, h.alerts, id)
	v := taskStatus(t, h, id, succeeded)
	if v.Attempts != 1 || v.LastError != "" || v.NeedsReview {
		t.Fatal(v)
	}
	t.Log("快照有 86 条连接等待超时日志，成功生成报告，只执行 1 次")
}

// 只在测试内替换单次排查。时钟和调度器共用服务锁，不用真实等待退避时间。
func fakeAttempts(a *alertHandler, failures ...error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var n atomic.Int32
	a.runAttempt = func(ctx context.Context, s Snapshot, _ int) (Report, error) {
		i := int(n.Add(1)) - 1
		if i < len(failures) {
			return Report{}, failures[i]
		}
		return diagnose(ctx, s, nil)
	}
}

func waitRetry(t *testing.T, h *apiHandler, id string, n int) taskView {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		v, ok, err := h.alerts.lookup(id)
		if !ok || err != nil || v.State == failed || v.State == succeeded || time.Now().After(deadline) {
			t.Fatal(v, err)
		}
		if v.State == retryWait && v.Attempts == n {
			v = taskStatus(t, h, id, retryWait)
			if v.NextRetryAt == nil || v.NeedsReview || v.Error != "" || v.LastError == "" {
				t.Fatal(v)
			}
			return v
		}
		time.Sleep(time.Millisecond)
	}
}

func advanceRetry(a *alertHandler, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.now = func() time.Time { return now }
	a.wakeScheduler()
}

func TestRetryRecovery(t *testing.T) {
	raw := slowBody(t)
	path := filepath.Join(t.TempDir(), "retry.db")
	start := time.Now().UTC()
	h := openLab(t, builtins, path, func() time.Time { return start })
	fakeAttempts(h.alerts, context.DeadlineExceeded)
	id := receipt(t, asyncAlert(h, raw, "first"), 202, false).TaskID
	v := waitRetry(t, h, id, 1)
	d1 := v.NextRetryAt.Sub(start)
	if v.LastError != "diagnosis_timeout" || d1 < time.Second || d1 >= 1500*time.Millisecond {
		t.Fatal(v)
	}
	stopLab(t, h)
	h = openLab(t, builtins, path, func() time.Time { return start.Add(500 * time.Millisecond) })
	fakeAttempts(h.alerts, errTemporary)
	restored := taskStatus(t, h, id, retryWait)
	if !restored.NextRetryAt.Equal(*v.NextRetryAt) || restored.Attempts != 1 || restored.LastError != v.LastError {
		t.Fatal(restored)
	}
	if got := receipt(t, asyncAlert(h, raw, "duplicate"), 202, true); got.TaskID != id {
		t.Fatal(got)
	}
	advanceRetry(h.alerts, *v.NextRetryAt)
	second := waitRetry(t, h, id, 2)
	d2 := second.NextRetryAt.Sub(*v.NextRetryAt)
	if second.LastError != "dependency_unavailable" || d2 < 2*time.Second || d2 >= 3*time.Second {
		t.Fatal(second)
	}
	advanceRetry(h.alerts, *second.NextRetryAt)
	waitTask(t, h.alerts, id)
	done := taskStatus(t, h, id, succeeded)
	if done.Attempts != 3 || done.NextRetryAt != nil || done.NeedsReview || done.LastError != second.LastError {
		t.Fatal(done)
	}
	t.Logf("取证超时 → 重启并复用原 ID → 临时故障 → 第 3 次成功。计划等待 %v、%v（模拟时钟）", d1, d2)
}

func TestRetryExhaustion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "retry.db")
	now := time.Now()
	h := openLab(t, builtins, path, func() time.Time { return now })
	fakeAttempts(h.alerts, rateLimited{5 * time.Second}, errTemporary, errTemporary)
	id := receipt(t, asyncAlert(h, slowBody(t), "limited"), 202, false).TaskID
	first := waitRetry(t, h, id, 1)
	if first.NextRetryAt.Sub(now) < 5*time.Second || first.LastError != "rate_limited" {
		t.Fatal(first)
	}
	advanceRetry(h.alerts, *first.NextRetryAt)
	second := waitRetry(t, h, id, 2)
	advanceRetry(h.alerts, *second.NextRetryAt)
	waitTask(t, h.alerts, id)
	stopLab(t, h)
	h = openLab(t, builtins, path, func() time.Time { return now.Add(time.Hour) })
	v := taskStatus(t, h, id, failed)
	if v.Attempts != 3 || !v.NeedsReview || v.Error != "dependency_unavailable" || v.NextRetryAt != nil {
		t.Fatal(v)
	}
	t.Log("限流要求至少等 5 秒，连续失败 3 次后停止，1 小时后原 ID 仍可查到待复核标记")
}

func TestRetryInterruptedFinalAttempt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "retry.db")
	h := openLab(t, builtins, path, time.Now)
	s := sample(t, "slow")
	key, err := makeAlertKey("lab", "api-slow", s)
	if err != nil {
		t.Fatal(err)
	}
	j := &alertTask{id: strings.Repeat("a", 32), state: running, snapshot: s, key: key, attempts: maxAttempts}
	if err := h.alerts.store.save(j, time.Now()); err != nil {
		t.Fatal(err)
	}
	stopLab(t, h)
	var calls atomic.Int32
	h = openLab(t, countEntries(&calls), path, time.Now)
	waitTask(t, h.alerts, j.id)
	v := taskStatus(t, h, j.id, failed)
	if calls.Load() != 0 || !v.NeedsReview || v.Error != "attempts_exhausted" || v.Attempts != 3 {
		t.Fatal(v, calls.Load())
	}
	t.Log("恢复 running 且 attempts=3 的记录，工具新增调用 0 次，转人工复核")
}

func TestRetryPermanent(t *testing.T) {
	h := testHandler(t, builtins)
	fakeAttempts(h.alerts, errors.New("401 secret"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, alertRequest(slowBody(t), "auth"))
	var v taskView
	if w.Code != 500 || w.Header().Get("Retry-After") != "" || strings.Contains(w.Body.String(), "secret") || json.Unmarshal(w.Body.Bytes(), &v) != nil || !v.NeedsReview || v.Attempts != 1 || v.Error != "diagnosis_failed" {
		t.Fatal(w.Code, w.Body)
	}
	taskStatus(t, h, v.ID, failed)
	t.Log("模拟鉴权失败，只执行 1 次，同步响应不再提示自动重投")
}

func TestRetryCapacity(t *testing.T) {
	h := testHandler(t, builtins)
	start := time.Now()
	advanceRetry(h.alerts, start)
	failures := make([]error, maxActiveAlerts+queueCapacity)
	for i := range failures {
		failures[i] = errTemporary
	}
	fakeAttempts(h.alerts, failures...)
	raw := slowBody(t)
	var ids []string
	for i := range failures {
		body := strings.Replace(raw, "orders-api", fmt.Sprintf("api-%d", i), 1)
		id := receipt(t, asyncAlert(h, body, "first"), 202, false).TaskID
		waitRetry(t, h, id, 1)
		ids = append(ids, id)
	}
	if w := asyncAlert(h, raw, "extra"); w.Code != 503 {
		t.Fatal(w.Code)
	}
	advanceRetry(h.alerts, start.Add(2*time.Second))
	for _, id := range ids {
		waitTask(t, h.alerts, id)
		if v := taskStatus(t, h, id, succeeded); v.Attempts != 2 {
			t.Fatal(v)
		}
	}
	t.Log("40 个任务等待时未占住 8 个工作协程，第 41 个新任务返回 503，到期后 40 个全部完成")
}

// 验证无新请求唤醒时，真实计时器也能独立驱动下一次排查。
func TestRetryTimer(t *testing.T) {
	h := testHandler(t, builtins)
	fakeAttempts(h.alerts, errTemporary)
	start := time.Now()
	id := receipt(t, asyncAlert(h, slowBody(t), "timer"), 202, false).TaskID
	waitTask(t, h.alerts, id)
	v := taskStatus(t, h, id, succeeded)
	if v.Attempts != 2 || time.Since(start) < time.Second {
		t.Fatal(v)
	}
	t.Logf("真实计时器唤醒，第 2 次成功，含排查共耗时 %v", time.Since(start))
}

func TestRetryStoredPlan(t *testing.T) {
	id := strings.Repeat("b", 32)
	s := sample(t, "slow")
	next := time.Now()
	rec := storedTask{taskView: taskView{ID: id, State: retryWait, Attempts: 1, LastError: "diagnosis_timeout", NextRetryAt: &next}, Environment: "lab", Rule: "slow", Input: &s}
	check := func(r storedTask, wantValid bool) {
		t.Helper()
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeTask([]byte(id), data); (err == nil) != wantValid {
			t.Fatal(r, err)
		}
	}
	check(rec, true)
	invalid := rec
	invalid.Attempts = maxAttempts
	check(invalid, false)
	invalid = rec
	invalid.NextRetryAt = nil
	check(invalid, false)
	invalid = rec
	invalid.LastError = "diagnosis_failed"
	check(invalid, false)
	legacy := storedTask{taskView: taskView{ID: id, State: running}, Environment: "lab", Rule: "slow", Input: &s}
	check(legacy, true)
}
