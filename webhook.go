package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"time"
)

const (
	alertTTL        = time.Minute
	maxAlertKeys    = 1024
	maxActiveAlerts = 8
)

var (
	alertLabel   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
	errAlertBusy = errors.New("告警处理容量已满")
)

// 事件编号只追踪投递。快照摘要包含服务、入口、采样时间窗与所有指标。
type alertKey struct {
	environment, rule string
	snapshot          [sha256.Size]byte
}

func makeAlertKey(environment, rule string, s Snapshot) (alertKey, error) {
	s.Start = s.Start.UTC()
	data, err := json.Marshal(s)
	if err != nil {
		return alertKey{}, err
	}
	return alertKey{environment, rule, sha256.Sum256(data)}, nil
}

type alertResult struct {
	TaskID      string `json:"task_id"`
	State       string `json:"state"`
	NeedsReview bool   `json:"needs_review,omitempty"`
	EventID     string `json:"event_id"`
	Duplicate   bool   `json:"duplicate"`
	Report      Report `json:"report"`
}

func (a *alertHandler) handle(w http.ResponseWriter, r *http.Request) {
	a.submitAlert(w, r, false)
}

func (a *alertHandler) handleAsync(w http.ResponseWriter, r *http.Request) {
	a.submitAlert(w, r, true)
}

func (a *alertHandler) submitAlert(w http.ResponseWriter, r *http.Request, async bool) {
	for _, name := range []string{"X-Environment", "X-Alert-Rule", "X-Event-ID"} {
		if len(r.Header.Values(name)) != 1 || !alertLabel.MatchString(r.Header.Get(name)) {
			a.reject("invalid")
			writeJSON(w, 400, map[string]string{"error": "invalid_alert_headers"})
			return
		}
	}
	s, ok := a.reg.readSnapshot(w, r)
	if !ok {
		a.reject("invalid")
		return
	}
	key, err := makeAlertKey(r.Header.Get("X-Environment"), r.Header.Get("X-Alert-Rule"), s)
	if err != nil {
		a.reject("invalid")
		writeJSON(w, 400, map[string]string{"error": "invalid_snapshot"})
		return
	}
	if r.Context().Err() != nil {
		a.reject("canceled")
		return
	}
	job, duplicate, err := a.submit(key, s)
	if errors.Is(err, errStoreUnavailable) {
		storageError(w)
		return
	}
	if errors.Is(err, errAlertBusy) {
		retryAlert(w)
		return
	}
	if err != nil {
		writeDiagnosisError(w, err)
		return
	}

	event := r.Header.Get("X-Event-ID")
	if async {
		w.Header().Set("Location", "/v1/tasks/"+job.id)
		status := http.StatusAccepted
		if duplicate {
			select {
			case <-job.done:
				if job.state == succeeded {
					status = http.StatusOK
				}
			default:
			}
		}
		writeJSON(w, status, taskReceipt{event, job.id, duplicate})
		return
	}
	// 同步调用仍等报告。停止等待不会取消已交给工作协程的任务。
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	select {
	case <-ctx.Done():
		writeDiagnosisError(w, ctx.Err())
	case <-job.done:
		if job.failure == "storage_error" {
			storageError(w)
			return
		}
		if job.state != succeeded && job.state != partial {
			if job.failure == "shutdown" {
				retryAlert(w)
				return
			}
			// 已达到任务终态，避免引导调用方用新的任务编号无限重试。
			writeJSON(w, http.StatusInternalServerError, job.view())
			return
		}
		writeJSON(w, http.StatusOK, alertResult{
			EventID: event, Duplicate: duplicate, TaskID: job.id,
			State: job.state, NeedsReview: job.state == partial, Report: *job.report,
		})
	}
}

func retryAlert(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "retry_alert"})
}

type taskReceipt struct {
	EventID   string `json:"event_id"`
	TaskID    string `json:"task_id"`
	Duplicate bool   `json:"duplicate"`
}

func (a *alertHandler) handleTask(w http.ResponseWriter, r *http.Request) {
	view, ok, err := a.lookup(r.PathValue("id"))
	if err != nil {
		storageError(w)
		return
	}
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func storageError(w http.ResponseWriter) {
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "storage_unavailable"})
}
