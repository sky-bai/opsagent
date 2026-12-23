package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"
)

const (
	queueCapacity = 32
	taskTimeout   = 3 * time.Second
	queued        = "queued"
	running       = "running"
	succeeded     = "succeeded"
	partial       = "partial"
	failed        = "failed"
)

type taskView struct {
	BlockedTool string     `json:"blocked_tool,omitempty"`
	Attempts    int        `json:"attempts"`
	LastError   string     `json:"last_error,omitempty"`
	NextRetryAt *time.Time `json:"next_retry_at,omitempty"`
	NeedsReview bool       `json:"needs_review,omitempty"`
	ID          string     `json:"task_id"`
	State       string     `json:"state"`
	Report      *Report    `json:"report,omitempty"`
	Error       string     `json:"error,omitempty"`
}

func (j *alertTask) view() taskView {
	return taskView{ID: j.id, State: j.state, Report: j.report, Error: j.failure,
		BlockedTool: j.blockedTool, Attempts: j.attempts, LastError: j.lastError, NextRetryAt: j.nextRetryAt,
		NeedsReview: j.state == partial || (j.state == failed && j.failure != "shutdown" && j.failure != "storage_error")}
}

type alertTask struct {
	trace       taskTrace
	blockedTool string
	attempts    int
	lastError   string
	nextRetryAt *time.Time
	id          string
	key         alertKey
	snapshot    Snapshot
	done        chan struct{}
	state       string
	report      *Report
	failure     string
	expires     time.Time
}

type diagnosisFunc func(context.Context, Snapshot, int) (Report, error)

// 一个服务内两种投递方式共用队列、去重键和任务状态。报告发布后只读。
type alertHandler struct {
	obs           telemetry
	waiting       map[*alertTask]struct{}
	wake          chan struct{}
	runAttempt    diagnosisFunc
	reg           *Registry
	store         *taskStore
	storageFailed bool
	now           func() time.Time
	mu            sync.Mutex
	records       map[alertKey]*alertTask
	tasks         map[string]*alertTask
	queue         chan *alertTask
	closed        bool
	stopped       chan struct{}
	ctx           context.Context
	cancel        context.CancelFunc
}

func newAlertHandler(reg *Registry, now func() time.Time) *alertHandler {
	a, err := startAlerts(reg, now, nil)
	if err != nil {
		panic(err)
	}
	return a
}

func startAlerts(reg *Registry, now func() time.Time, store *taskStore) (*alertHandler, error) {
	return startPlannedAlerts(reg, now, store, nil)
}

func startPlannedAlerts(reg *Registry, now func() time.Time, store *taskStore, planner *alertPlanner) (*alertHandler, error) {
	ctx, cancel := context.WithCancel(context.Background())
	a := &alertHandler{
		obs:     newTelemetry(),
		reg:     reg,
		waiting: make(map[*alertTask]struct{}),
		wake:    make(chan struct{}, 1),
		runAttempt: guardedPlanner(reg, now, func(_ context.Context, s Snapshot, name string) (Observation, error) {
			return s.read(name)
		}, planner),
		store:   store,
		now:     now,
		ctx:     ctx,
		cancel:  cancel,
		records: make(map[alertKey]*alertTask),
		tasks:   make(map[string]*alertTask),
		queue:   make(chan *alertTask, queueCapacity),
		stopped: make(chan struct{}),
	}
	var pending []*alertTask
	if store != nil {
		var err error
		pending, err = store.restore(a)
		if err != nil {
			cancel()
			return nil, err
		}
	}
	for _, j := range a.tasks {
		if j.expires.IsZero() {
			a.obs.start(j, a.now(), true)
		}
	}
	var workers sync.WaitGroup
	workers.Add(maxActiveAlerts)
	for range maxActiveAlerts {
		go func() {
			defer workers.Done()
			for job := range a.queue {
				a.execute(job)
			}
		}()
	}
	// 恢复队列先投递完毕，再启动重试调度器，避免两个发送者争用队列。
	for _, job := range pending {
		a.queue <- job
	}
	workers.Add(1)
	go func() {
		defer workers.Done()
		a.schedule()
	}()
	go func() {
		workers.Wait()
		if store != nil {
			_ = store.db.Close()
		}
		close(a.stopped)
	}()
	return a, nil
}

// 先去重再尝试入队。发送、建立索引、关闭队列都用同一把锁，满队列不阻塞。
func (a *alertHandler) submit(key alertKey, s Snapshot) (task *alertTask, duplicate bool, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	defer func() {
		kind := "accepted"
		switch {
		case errors.Is(err, errStoreUnavailable):
			kind = "storage_error"
		case errors.Is(err, errAlertBusy):
			kind = "busy"
		case err != nil:
			kind = "internal"
		case duplicate:
			kind = "duplicate"
		}
		a.obs.delivery(a.now(), kind, task)
	}()
	if a.storageFailed {
		return nil, false, errStoreUnavailable
	}
	if a.closed {
		return nil, false, errAlertBusy
	}
	now := a.now()
	if prev := a.records[key]; prev != nil && !prev.expired(now) {
		return prev, true, nil
	}
	active := 0
	for _, job := range a.tasks {
		if job.expired(now) {
			a.forget(job)
		} else if job.expires.IsZero() {
			active++
		}
	}
	if active >= maxActiveAlerts+queueCapacity || len(a.tasks) >= maxAlertKeys || len(a.queue) == cap(a.queue) {
		return nil, false, errAlertBusy
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, false, err
	}
	job := &alertTask{id: hex.EncodeToString(b[:]), key: key, snapshot: s, state: queued, done: make(chan struct{})}
	// 所有发送者都持有 mu，消费者只会腾出容量。确认有位置后先提交，成功才投递。
	if !a.persist(job, now) {
		return nil, false, errStoreUnavailable
	}
	a.records[key] = job
	a.tasks[job.id] = job
	a.queue <- job
	return job, false, nil
}

// 仅在 mu 内写库。写失败时停收新告警，保留上一个已提交版本供重启恢复。
func (a *alertHandler) persist(job *alertTask, now time.Time) bool {
	if a.store == nil {
		return true
	}
	if a.storageFailed || a.store.save(job, now) != nil {
		a.storageFailed = true
		return false
	}
	return true
}

func (a *alertHandler) unavailable() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.storageFailed
}

func (j *alertTask) expired(now time.Time) bool {
	return !j.expires.IsZero() && !now.Before(j.expires)
}

// 失败任务的 ID 仍然可查，同一个键可能已关联到新的重试任务。
func (a *alertHandler) forget(job *alertTask) {
	delete(a.tasks, job.id)
	if a.records[job.key] == job {
		delete(a.records, job.key)
	}
}

func (a *alertHandler) lookup(id string) (taskView, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if job := a.tasks[id]; job != nil {
		if !job.expired(now) {
			if job.failure == "storage_error" {
				return taskView{}, false, errStoreUnavailable
			}
			return job.view(), true, nil
		}
		a.forget(job)
	}
	if a.store != nil {
		return a.store.history(id, now)
	}
	return taskView{}, false, nil
}

func (a *alertHandler) execute(job *alertTask) {
	a.mu.Lock()
	if len(a.waiting) > 0 {
		a.wakeScheduler()
	}
	if job.attempts >= maxAttempts {
		// 上一进程已领取最后一次机会，结果未知。
		a.finishLocked(job, Report{}, "attempts_exhausted")
		a.mu.Unlock()
		return
	}
	if a.ctx.Err() != nil {
		a.finishLocked(job, Report{}, "shutdown")
		a.mu.Unlock()
		return
	}
	job.state = running
	job.attempts++
	if !a.persist(job, a.now()) {
		a.finishLocked(job, Report{}, "storage_error")
		a.mu.Unlock()
		return
	}
	a.obs.phase(job, a.now(), "dequeued", "")
	events := attemptEvents{now: a.now}
	runAttempt := a.runAttempt
	a.mu.Unlock()

	// HTTP 等待与单次排查各自计时。只在调用工具时占用工作协程。
	ctx, cancel := context.WithTimeout(a.ctx, taskTimeout)
	ctx = context.WithValue(ctx, observationKey{}, &events)
	result, err := attempt(ctx, job.snapshot, job.attempts, runAttempt)
	cancel()
	code, retry, minimum := classify(err)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.obs.tools(job, events.list)
	outcome := code
	if outcome == "" {
		outcome = "ok"
		if len(result.Unavailable) > 0 {
			outcome = partial
		}
	}
	a.obs.phase(job, a.now(), "attempt_done", outcome)
	if a.ctx.Err() != nil {
		a.finishLocked(job, Report{}, "shutdown")
		return
	}
	var blocked circuitOpenError
	if errors.As(err, &blocked) {
		job.blockedTool = blocked.tool
	}
	if code != "" {
		job.lastError = code
	}
	if retry && job.attempts < maxAttempts {
		now := a.now()
		next := now.Add(retryDelay(job.attempts, minimum)).UTC()
		job.state, job.nextRetryAt = retryWait, &next
		if !a.persist(job, now) {
			a.finishLocked(job, Report{}, "storage_error")
		} else if a.closed {
			a.finishLocked(job, Report{}, "shutdown")
		} else {
			a.obs.totals.retries++
			a.obs.log(job, taskEvent{At: now, Event: "retry_scheduled", Result: code})
			a.waiting[job] = struct{}{}
			a.wakeScheduler()
		}
		return
	}
	a.finishLocked(job, result, code)
}

func attempt(ctx context.Context, s Snapshot, number int, run diagnosisFunc) (result Report, err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("排查发生异常")
		}
	}()
	result, err = run(ctx, s, number)
	if err == nil {
		err = ctx.Err()
	}
	result.Source = "Webhook 快照"
	return result, err
}

// 调用方持有 mu。只有终态才能释放快照并通知等待者。
func (a *alertHandler) finishLocked(job *alertTask, result Report, failure string) {
	job.nextRetryAt = nil
	job.snapshot = Snapshot{}
	now := a.now()
	job.expires = now.Add(alertTTL)
	if failure != "" {
		job.state, job.failure = failed, failure
		delete(a.records, job.key)
	} else if len(result.Unavailable) > 0 {
		job.state, job.report = partial, &result
		for _, gap := range result.Unavailable {
			job.lastError = gap.Reason
			if gap.Reason == "circuit_open" && job.blockedTool == "" {
				job.blockedTool = gap.Tool
			}
		}
		// 旧报告继续按 ID 可查，恢复后的同一证据允许重新取证。
		delete(a.records, job.key)
	} else {
		job.state, job.report = succeeded, &result
	}
	// 服务退出时的中断保留为未完成任务。其余终态必须先提交，再唤醒等待者。
	if failure != "shutdown" && !a.persist(job, now) {
		job.state, job.failure, job.report = failed, "storage_error", nil
		delete(a.records, job.key)
	}
	a.obs.finish(job, a.now())
	close(job.done)
}

// 停止接收，正常情况下排空队列。超过停机预算则通知任务取消。
func (a *alertHandler) stopAccepting() {
	a.mu.Lock()
	if !a.closed {
		a.closed = true
		// 等待中的任务留在磁盘，关停时不提前执行。
		for job := range a.waiting {
			delete(a.waiting, job)
			a.finishLocked(job, Report{}, "shutdown")
		}
		a.wakeScheduler()
		close(a.queue)
	}
	a.mu.Unlock()
}

func (a *alertHandler) shutdown(ctx context.Context) error {
	a.stopAccepting()
	defer a.cancel()
	select {
	case <-a.stopped:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
