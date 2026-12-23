package main

import (
	"fmt"
	"maps"
	"net/http"
	"strings"
)

var bounds = [...]float64{.001, .01, .05, .1, .5, 1, 2, 3, 5, 10, 30, 60}

type distribution struct {
	buckets [len(bounds)]uint64
	count   uint64
	sum     float64
}

func (h *distribution) observe(seconds float64) {
	h.sum += seconds
	h.count++
	for i, b := range bounds {
		if seconds <= b {
			h.buckets[i]++
		}
	}
}
func (h distribution) export(out *strings.Builder, name string) {
	fmt.Fprintf(out, "# TYPE %s histogram\n", name)
	for i, b := range bounds {
		fmt.Fprintf(out, "%s_bucket{le=\"%g\"} %d\n", name, b, h.buckets[i])
	}
	fmt.Fprintf(out, "%s_bucket{le=\"+Inf\"} %d\n%s_sum %g\n%s_count %d\n", name, h.count, name, h.sum, name, h.count)
}

type toolCounts struct{ ok, missing, blocked, errors uint64 }
type counters struct {
	deliveries, finished, decisions          map[string]uint64
	tools                                    map[string]toolCounts
	attempts, retries, restored, interrupted uint64
	task, queue, attempt, backoff            distribution
}

func newTelemetry() telemetry {
	return telemetry{totals: counters{decisions: map[string]uint64{}, deliveries: map[string]uint64{}, finished: map[string]uint64{}, tools: map[string]toolCounts{}}}
}

type loadSnapshot struct {
	queued        int
	running       int
	waiting       int
	storageFailed bool
}

func (a *alertHandler) loadLocked() loadSnapshot {
	load := loadSnapshot{storageFailed: a.storageFailed}
	for _, j := range a.tasks {
		switch j.state {
		case queued:
			load.queued++
		case running:
			load.running++
		case retryWait:
			load.waiting++
		}
	}
	return load
}

// 抓取只复制快照。格式化和写网络时不占用工作池的锁。
func (a *alertHandler) handleMetrics(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	c := a.obs.totals
	c.deliveries = maps.Clone(c.deliveries)
	c.finished = maps.Clone(c.finished)
	c.tools = maps.Clone(c.tools)
	c.decisions = maps.Clone(c.decisions)
	load := a.loadLocked()
	a.mu.Unlock()

	var out strings.Builder
	metric := func(name, kind string, value any) {
		fmt.Fprintf(&out, "# TYPE opsagent_%s %s\nopsagent_%s %v\n", name, kind, name, value)
	}
	out.WriteString("# TYPE opsagent_deliveries_total counter\n")
	for _, kind := range []string{"accepted", "duplicate", "busy", "invalid", "storage_error", "canceled", "internal"} {
		fmt.Fprintf(&out, "opsagent_deliveries_total{result=%q} %d\n", kind, c.deliveries[kind])
	}
	out.WriteString("# TYPE opsagent_tasks_total counter\n")
	for _, state := range []string{succeeded, partial, failed} {
		fmt.Fprintf(&out, "opsagent_tasks_total{state=%q} %d\n", state, c.finished[state])
	}
	out.WriteString("# TYPE opsagent_planner_decisions_total counter\n")
	for _, result := range []string{"model", "timeout", "invalid", "unavailable", "busy", "budget"} {
		fmt.Fprintf(&out, "opsagent_planner_decisions_total{result=%q} %d\n", result, c.decisions[result])
	}
	metric("attempts_total", "counter", c.attempts)
	metric("retries_scheduled_total", "counter", c.retries)
	metric("restored_total", "counter", c.restored)
	metric("interrupted_total", "counter", c.interrupted)
	metric("queued", "gauge", load.queued)
	metric("running", "gauge", load.running)
	metric("retry_wait", "gauge", load.waiting)
	storage := 0
	if load.storageFailed {
		storage = 1
	}
	metric("storage_failed", "gauge", storage)
	out.WriteString("# TYPE opsagent_tool_reads_total counter\n")
	for _, name := range a.reg.order {
		v := c.tools[name]
		for i, result := range []string{"ok", "missing", "blocked", "error"} {
			fmt.Fprintf(&out, "opsagent_tool_reads_total{tool=%q,result=%q} %d\n", name, result, []uint64{v.ok, v.missing, v.blocked, v.errors}[i])
		}
	}
	c.task.export(&out, "opsagent_task_duration_seconds")
	c.queue.export(&out, "opsagent_queue_duration_seconds")
	c.attempt.export(&out, "opsagent_attempt_duration_seconds")
	c.backoff.export(&out, "opsagent_retry_wait_duration_seconds")
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = fmt.Fprint(w, out.String())
}
