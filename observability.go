package main

import (
	"context"
	"net/http"
	"slices"
	"time"
)

// 日志只使用服务端生成的 ID、固定事件名、注册工具名和规范结果码。
type taskEvent struct {
	At      time.Time `json:"at"`
	ID      string    `json:"task_id,omitempty"`
	Event   string    `json:"event"`
	Attempt int       `json:"attempt,omitempty"`
	Tool    string    `json:"tool,omitempty"`
	Result  string    `json:"result,omitempty"`
	Seconds float64   `json:"duration_seconds"`
}

type taskTrace struct {
	started  time.Time
	phase    time.Time
	restored bool
	events   []taskEvent
}

const recentEvents = 256

// 聚合与事件发布由任务锁保护。观测数据不参与任务库事务。
type telemetry struct {
	totals  counters
	recent  [recentEvents]taskEvent
	written uint64
	window  [300]monitorBucket
}

func (o *telemetry) log(j *alertTask, e taskEvent) {
	if j != nil {
		e.ID = j.id
		e.Attempt = j.attempts
		j.trace.events = append(j.trace.events, e)
	}
	o.recent[o.written%recentEvents] = e
	o.written++
}

func (o *telemetry) start(j *alertTask, now time.Time, restored bool) {
	j.trace = taskTrace{started: now, phase: now, restored: restored}
	event := "accepted"
	if restored {
		event = "restored"
		o.totals.restored++
	}
	o.log(j, taskEvent{At: now, Event: event, Result: j.state})
}

func (o *telemetry) delivery(now time.Time, kind string, j *alertTask) {
	o.totals.deliveries[kind]++
	b := o.bucket(now)
	b.Deliveries++
	switch kind {
	case "duplicate":
		b.Duplicates++
	case "accepted":
		b.Accepted++
		o.start(j, now, false)
		return
	default:
		b.Rejected++
	}
	e := taskEvent{At: now, Event: "delivery", Result: kind}
	if j != nil {
		e.ID = j.id
	}
	// 重复投递不向同一个任务的轨迹无限追加记录。
	o.log(nil, e)
}

func (a *alertHandler) reject(kind string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.obs.delivery(a.now(), kind, nil)
}

func (o *telemetry) phase(j *alertTask, now time.Time, event, result string) {
	elapsed := max(0, now.Sub(j.trace.phase).Seconds())
	j.trace.phase = now
	o.log(j, taskEvent{At: now, Event: event, Result: result, Seconds: elapsed})
	switch event {
	case "dequeued":
		o.totals.queue.observe(elapsed)
		o.totals.attempts++
	case "attempt_done":
		o.totals.attempt.observe(elapsed)
	case "retry_queued":
		o.totals.backoff.observe(elapsed)
	}
}

func (o *telemetry) finish(j *alertTask, now time.Time) {
	elapsed := max(0, now.Sub(j.trace.started).Seconds())
	if j.failure == "storage_error" || j.failure == "shutdown" {
		o.totals.interrupted++
		o.log(j, taskEvent{At: now, Event: "interrupted", Result: j.failure, Seconds: elapsed})
		return
	}
	o.totals.finished[j.state]++
	o.bucket(now).complete(j.state)
	// 未持久化原始接收时间，不能用重启后的剩余时间冒充端到端耗时。
	if !j.trace.restored {
		o.totals.task.observe(elapsed)
	}
	o.log(j, taskEvent{At: now, Event: "finished", Result: j.state, Seconds: elapsed})
}

// 每轮读取按顺序执行。先在工作协程内记录，退出本轮后再一起发布。
type attemptEvents struct {
	now  func() time.Time
	list []taskEvent
}
type observationKey struct{}

func observedRead(ctx context.Context, read Reader, name string) (obs Observation, err error) {
	events, _ := ctx.Value(observationKey{}).(*attemptEvents)
	if events == nil {
		return read(name)
	}
	start := events.now()
	result := "panic"
	defer func() {
		end := events.now()
		events.list = append(events.list, taskEvent{At: end, Event: "tool", Tool: name, Result: result, Seconds: max(0, end.Sub(start).Seconds())})
	}()
	obs, err = read(name)
	switch {
	case err != nil:
		result, _, _ = classify(err)
	case obs.Tool != name:
		result = "mismatch"
	case obs.Missing:
		result = "missing"
	default:
		result = "ok"
	}
	return obs, err
}

func (o *telemetry) tools(j *alertTask, events []taskEvent) {
	for _, e := range events {
		if e.Event == "decision" {
			o.totals.decisions[e.Result]++
			o.log(j, e)
			continue
		}
		counts := o.totals.tools[e.Tool]
		switch e.Result {
		case "ok":
			counts.ok++
		case "missing":
			counts.missing++
		case "circuit_open":
			counts.blocked++
		default:
			counts.errors++
		}
		o.totals.tools[e.Tool] = counts
		o.log(j, e)
	}
}

func (a *alertHandler) handleEvents(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	n := min(a.obs.written, uint64(recentEvents))
	events := make([]taskEvent, 0, n)
	for i := a.obs.written - n; i < a.obs.written; i++ {
		e := a.obs.recent[i%recentEvents]
		events = append(events, e)
	}
	a.mu.Unlock()
	writeJSON(w, 200, events)
}

func (a *alertHandler) handleTrace(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	var events []taskEvent
	j := a.tasks[r.PathValue("id")]
	if j != nil && !j.expired(a.now()) {
		events = slices.Clone(j.trace.events)
	}
	a.mu.Unlock()
	if len(events) == 0 {
		writeJSON(w, 404, map[string]string{"error": "trace_unavailable"})
		return
	}
	writeJSON(w, 200, events)
}
