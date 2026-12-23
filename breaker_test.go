package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBreakerOutage(t *testing.T) {
	var b circuitBreaker
	now := time.Now()
	clock := func() time.Time { return now }
	calls, blocked := 0, 0
	fail := func(context.Context, Snapshot, string) (Observation, error) {
		calls++
		return Observation{}, fmt.Errorf("读取慢查询: %w", errTemporary)
	}
	for i := 0; i < 10000; i++ {
		_, err := b.read(context.Background(), Snapshot{}, "sql", clock, fail)
		if code, retry, _ := classify(err); code == "circuit_open" && !retry {
			blocked++
		}
	}
	if calls != 3 || blocked != 9997 {
		t.Fatal(calls, blocked)
	}
	t.Logf("同一冷却期内顺序尝试读 sql 10000 次，实际进入模拟工具 %d 次，直接拒绝 %d 次", calls, blocked)
}

func tripCircuit(t *testing.T, b *circuitBreaker, now time.Time, last error) {
	t.Helper()
	for _, err := range []error{errTemporary, context.DeadlineExceeded, last} {
		g, ok := b.allow(now)
		if !ok {
			t.Fatal("提前拒绝")
		}
		b.record(g, now, err)
	}
	if _, ok := b.allow(now); ok {
		t.Fatal("连续三次故障后仍放行")
	}
}

func TestBreakerHalfOpen(t *testing.T) {
	var b circuitBreaker
	start := time.Now()
	tripCircuit(t, &b, start, errTemporary)
	now := start.Add(breakerCooldown)
	if _, ok := b.allow(now.Add(-time.Nanosecond)); ok {
		t.Fatal("提前探测")
	}
	clock := func() time.Time { return now }
	const n = 100
	ready := make(chan struct{}, n)
	release := make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	var probes, blocked, success atomic.Int32
	read := func(context.Context, Snapshot, string) (Observation, error) {
		probes.Add(1)
		ready <- struct{}{}
		<-release
		return Observation{Tool: "sql"}, nil
	}
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := b.read(context.Background(), Snapshot{}, "sql", clock, read)
			if err == nil {
				success.Add(1)
				return
			}
			if code, _, _ := classify(err); code == "circuit_open" {
				blocked.Add(1)
			}
			ready <- struct{}{}
		}()
	}
	deadline := time.After(3 * time.Second)
	for range n {
		select {
		case <-ready:
		case <-deadline:
			t.Fatal("探测阻塞了其他调用")
		}
	}
	resume()
	wg.Wait()
	if probes.Load() != 1 || blocked.Load() != 99 || success.Load() != 1 {
		t.Fatal(probes.Load(), blocked.Load(), success.Load())
	}
	if _, ok := b.allow(now); !ok {
		t.Fatal("成功探测后没有恢复放行")
	}
	t.Log("冷却结束后 100 个并发请求，探测未返回时只放行 1 个，其余 99 个被拒绝。探测成功后恢复放行")
}

func TestBreakerGeneration(t *testing.T) {
	var b circuitBreaker
	start := time.Now()
	stale, _ := b.allow(start)
	tripCircuit(t, &b, start, rateLimited{after: 20 * time.Second})
	b.record(stale, start, nil)
	if _, ok := b.allow(start.Add(19 * time.Second)); ok {
		t.Fatal("旧请求的成功结果提前关闭熔断，或忽略了限流时间")
	}
	now := start.Add(20 * time.Second)
	probe, ok := b.allow(now)
	if !ok {
		t.Fatal("应当允许探测")
	}
	b.record(probe, now, context.DeadlineExceeded)
	if _, ok := b.allow(now.Add(9 * time.Second)); ok {
		t.Fatal("探测失败后应重新冷却")
	}
	now = now.Add(10 * time.Second)
	probe, ok = b.allow(now)
	if !ok {
		t.Fatal("没有再次探测")
	}
	b.record(probe, now, nil)
	b.record(stale, now, errTemporary)
	if b.state != closedCircuit || b.failures != 0 {
		t.Fatal("迟到结果污染新状态")
	}
	t.Log("限流要求 20 秒，旧成功结果未解除熔断，探测失败后再冷却 10 秒，下一次成功恢复")
}

func TestBreakerNeutralResults(t *testing.T) {
	var b circuitBreaker
	now := time.Now()
	for _, err := range []error{errTemporary, errTemporary, nil, context.Canceled, errors.New("401"), errTemporary, errTemporary} {
		g, ok := b.allow(now)
		if !ok {
			t.Fatal("成功没有清零或中性错误被计为故障")
		}
		b.record(g, now, err)
	}
	if b.state != closedCircuit || b.failures != 2 {
		t.Fatal(b.state, b.failures)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.read(ctx, Snapshot{}, "sql", time.Now, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestBreakerProbeInterrupted(t *testing.T) {
	var b circuitBreaker
	now := time.Now()
	tripCircuit(t, &b, now, errTemporary)
	clock := func() time.Time { return now }
	for i, read := range []toolReadFunc{
		func(context.Context, Snapshot, string) (Observation, error) { return Observation{}, context.Canceled },
		func(context.Context, Snapshot, string) (Observation, error) {
			return Observation{Tool: "sql", Missing: true}, nil
		},
		func(context.Context, Snapshot, string) (Observation, error) { panic("模拟工具异常") },
	} {
		now = now.Add(breakerCooldown)
		func() {
			defer func() {
				if got := recover(); (i == 2 && got != "模拟工具异常") || (i != 2 && got != nil) {
					t.Fatalf("第 %d 组异常 %v", i, got)
				}
			}()
			_, _ = b.read(context.Background(), Snapshot{}, "sql", clock, read)
		}()
		if b.state != openCircuit || !b.until.Equal(now.Add(breakerCooldown)) {
			t.Fatal("探测中断后未重新冷却")
		}
	}
}

// 通过真实告警处理函数、持久化与重试队列，只替换 sql 工具的数据来源。
func TestBreakerAlertLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "breaker.db")
	start := time.Now().UTC()
	var offset atomic.Int64
	clock := func() time.Time { return start.Add(time.Duration(offset.Load())) }
	h := openLab(t, builtins, path, clock)
	var calls atomic.Int32
	read := func(_ context.Context, s Snapshot, name string) (Observation, error) {
		if name == "sql" && calls.Add(1) <= 3 {
			return Observation{}, errTemporary
		}
		return s.read(name)
	}
	h.alerts.mu.Lock()
	h.alerts.runAttempt = guardedDiagnosis(builtins, clock, read)
	h.alerts.mu.Unlock()
	advance := func(until time.Time) {
		offset.Store(int64(until.Sub(start)))
		h.alerts.mu.Lock()
		h.alerts.wakeScheduler()
		h.alerts.mu.Unlock()
	}
	submit := func(body, event string) string {
		return receipt(t, asyncAlert(h, body, event), 202, false).TaskID
	}
	raw := slowBody(t)
	id := submit(raw, "first")
	for n := 1; n <= 2; n++ {
		v := waitRetry(t, h, id, n)
		advance(*v.NextRetryAt)
	}
	waitTask(t, h.alerts, id)
	if v := taskStatus(t, h, id, partial); v.LastError != "dependency_unavailable" || v.Attempts != 3 || calls.Load() != 3 {
		t.Fatal(v, calls.Load())
	}
	blocked := submit(strings.Replace(raw, "orders-api", "payment-api", 1), "second")
	waitTask(t, h.alerts, blocked)
	checkBlocked := func() {
		v := taskStatus(t, h, blocked, partial)
		if v.LastError != "circuit_open" || v.BlockedTool != "sql" || !v.NeedsReview || v.Attempts != 1 || v.NextRetryAt != nil {
			t.Fatal(v)
		}
	}
	checkBlocked()
	mq, err := examples.ReadFile("examples/mq.json")
	if err != nil {
		t.Fatal(err)
	}
	other := submit(string(mq), "mq")
	waitTask(t, h.alerts, other)
	taskStatus(t, h, other, succeeded)
	if calls.Load() != 3 {
		t.Fatal("冷却期调用了 sql")
	}
	advance(clock().Add(breakerCooldown))
	recovered := submit(raw, "third")
	waitTask(t, h.alerts, recovered)
	if v := taskStatus(t, h, recovered, succeeded); v.Attempts != 1 || calls.Load() != 4 {
		t.Fatal(v, calls.Load())
	}
	stopLab(t, h)
	h = openLab(t, builtins, path, clock)
	checkBlocked()
	advance(clock().Add(time.Hour))
	checkBlocked()
	t.Log("三次 sql 读取失败后另一服务得到部分报告，MQ 独立完成。10 秒后下一条告警探测成功，旧任务重开库后仍可查到 blocked_tool=sql")
}

// 先让 8 个调用全部进入工具，再允许它们报告故障。
func TestBreakerInFlight(t *testing.T) {
	var b circuitBreaker
	now := time.Now()
	clock := func() time.Time { return now }
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	results := make(chan error, 8)
	read := func(context.Context, Snapshot, string) (Observation, error) {
		entered <- struct{}{}
		<-release
		return Observation{}, errTemporary
	}
	for range 8 {
		go func() {
			_, err := b.read(context.Background(), Snapshot{}, "sql", clock, read)
			results <- err
		}()
	}
	deadline := time.After(3 * time.Second)
	for range 8 {
		select {
		case <-entered:
		case <-deadline:
			t.Fatal("工具调用不应占用熔断器锁")
		}
	}
	resume()
	for range 8 {
		if err := <-results; !errors.Is(err, errTemporary) {
			t.Fatal(err)
		}
	}
	if _, ok := b.allow(now); ok {
		t.Fatal("故障返回后仍允许新请求")
	}
	t.Log("8 个调用在首个失败返回前全部进入了工具。达到 3 次失败后拦截后续请求，已在执行的 8 个调用继续完成")
}
