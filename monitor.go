package main

import (
	"net/http"
	"time"
)

// 教学窗口使用当前秒及之前 299 个自然秒，固定内存。监控只在读取时判断。
type monitorCounts struct {
	Deliveries uint64 `json:"deliveries"`
	Accepted   uint64 `json:"accepted"`
	Duplicates uint64 `json:"duplicates"`
	Rejected   uint64 `json:"rejected"`
	Completed  uint64 `json:"completed"`
	Succeeded  uint64 `json:"succeeded"`
	Partial    uint64 `json:"partial"`
	Failed     uint64 `json:"failed"`
}
type monitorBucket struct {
	second int64
	monitorCounts
}

func (o *telemetry) bucket(now time.Time) *monitorBucket {
	second := now.Unix()
	b := &o.window[uint64(second)%uint64(len(o.window))]
	if b.second != second {
		*b = monitorBucket{second: second}
	}
	return b
}

func (b *monitorBucket) complete(state string) {
	b.Completed++
	switch state {
	case succeeded:
		b.Succeeded++
	case partial:
		b.Partial++
	case failed:
		b.Failed++
	}
}

type monitorView struct {
	AsOf          time.Time `json:"as_of"`
	WindowSeconds int       `json:"window_seconds"`
	monitorCounts
	PartialRatio *float64 `json:"partial_ratio"`
	FailureRatio *float64 `json:"failure_ratio"`
	Alerts       []string `json:"alerts"`
}

func (o *telemetry) monitor(now time.Time, load loadSnapshot) monitorView {
	v := monitorView{AsOf: now.UTC(), WindowSeconds: len(o.window), Alerts: []string{}}
	for _, b := range o.window {
		age := now.Unix() - b.second
		if age < 0 || age >= int64(len(o.window)) {
			continue
		}
		v.Deliveries += b.Deliveries
		v.Accepted += b.Accepted
		v.Duplicates += b.Duplicates
		v.Rejected += b.Rejected
		v.Completed += b.Completed
		v.Succeeded += b.Succeeded
		v.Partial += b.Partial
		v.Failed += b.Failed
	}
	if v.Completed > 0 {
		p := float64(v.Partial) / float64(v.Completed)
		f := float64(v.Failed) / float64(v.Completed)
		v.PartialRatio, v.FailureRatio = &p, &f
	}
	if v.Completed >= 10 {
		if v.Partial*5 >= v.Completed {
			v.Alerts = append(v.Alerts, "high_partial_ratio")
		}
		if v.Failed*10 >= v.Completed {
			v.Alerts = append(v.Alerts, "high_failure_ratio")
		}
	}
	if load.storageFailed {
		v.Alerts = append(v.Alerts, "storage_failed")
	}
	if load.queued >= queueCapacity || load.queued+load.waiting+load.running >= queueCapacity+maxActiveAlerts {
		v.Alerts = append(v.Alerts, "capacity_full")
	}
	return v
}

func (a *alertHandler) handleMonitor(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	v := a.obs.monitor(a.now(), a.loadLocked())
	a.mu.Unlock()
	writeJSON(w, 200, v)
}
