package main

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"time"
)

const (
	retryWait   = "retry_wait"
	maxAttempts = 3 // 包含首次执行
	maxDelay    = 30 * time.Second
)

// 只读依赖适配器可将明确的临时故障和限流映射为以下错误。
// 快照中的超时日志、5xx 和缺失指标是证据，不经过这里。
var errTemporary = errors.New("临时依赖故障")

type rateLimited struct{ after time.Duration }

func (rateLimited) Error() string { return "依赖限流" }

func classify(err error) (code string, retry bool, minimum time.Duration) {
	var blocked circuitOpenError
	var limited rateLimited
	var network net.Error
	switch {
	case err == nil:
		return "", false, 0
	case errors.Is(err, context.Canceled):
		return "diagnosis_canceled", false, 0
	case errors.As(err, &blocked):
		// 本次没有访问依赖，避免把拒绝再次送回重试队列。
		return "circuit_open", false, 0
	case errors.As(err, &limited):
		// 不把依赖要求的等待时间截短后抢跑。
		return "rate_limited", limited.after >= 0 && limited.after <= maxDelay, limited.after
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &network) && network.Timeout()):
		return "diagnosis_timeout", true, 0
	case errors.Is(err, errTemporary):
		return "dependency_unavailable", true, 0
	default:
		return "diagnosis_failed", false, 0
	}
}

// 第一次失败等 1~1.5 秒，第二次等 2~3 秒。抖动让不同任务错开重试。
func retryDelay(attempts int, minimum time.Duration) time.Duration {
	base := time.Second << (attempts - 1)
	return min(maxDelay, max(minimum, base)+rand.N(base/2))
}

// 只在持锁时调用。通知可以合并，调度器每次都会重新检查等待表。
func (a *alertHandler) wakeScheduler() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

func (a *alertHandler) schedule() {
	for {
		a.mu.Lock()
		if a.closed {
			a.mu.Unlock()
			return
		}
		delay := a.dispatchDue()
		a.mu.Unlock()
		// 没有待重试任务，或队列已满，等新增任务、出队或关停通知。
		if delay == 0 {
			<-a.wake
			continue
		}
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-a.wake:
			timer.Stop()
		}
	}
}

// waiting 最多 40 项。队列满时保留原截止时间，工作协程出队后再唤醒。
func (a *alertHandler) dispatchDue() time.Duration {
	if len(a.waiting) == 0 {
		return 0
	}
	now := a.now()
	var delay time.Duration
	for job := range a.waiting {
		if len(a.queue) == cap(a.queue) {
			return 0
		}
		if d := job.nextRetryAt.Sub(now); d > 0 {
			if delay == 0 || d < delay {
				delay = d
			}
			continue
		}
		// 磁盘保留已到期的 retry_wait，直到工作协程提交下一次 running。
		delete(a.waiting, job)
		a.obs.phase(job, now, "retry_queued", "")
		job.state, job.nextRetryAt = queued, nil
		a.queue <- job
	}
	return delay
}
