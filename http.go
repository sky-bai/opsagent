package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"time"
)

// 一个 HTTP 服务持有一个告警队列，手动诊断仍按请求独立运行。
type apiHandler struct {
	http.Handler
	alerts *alertHandler
}

func (reg *Registry) handler() *apiHandler {
	return reg.routes(newAlertHandler(reg, time.Now))
}

func (reg *Registry) persistentHandler(path string, now func() time.Time) (*apiHandler, error) {
	return reg.alertService(path, now, nil)
}

func (reg *Registry) alertService(path string, now func() time.Time, planner *alertPlanner) (*apiHandler, error) {
	var store *taskStore
	var err error
	if path != "" {
		store, err = openTaskStore(path)
	}
	if err != nil {
		return nil, err
	}
	alerts, err := startPlannedAlerts(reg, now, store, planner)
	if err != nil {
		if store != nil {
			_ = store.db.Close()
		}
		return nil, err
	}
	return reg.routes(alerts), nil
}

func (reg *Registry) routes(alerts *alertHandler) *apiHandler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if alerts.unavailable() {
			storageError(w)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /metrics", alerts.handleMetrics)
	mux.HandleFunc("GET /v1/monitor", alerts.handleMonitor)
	mux.HandleFunc("GET /v1/events", alerts.handleEvents)
	mux.HandleFunc("GET /v1/tasks/{id}/trace", alerts.handleTrace)
	mux.HandleFunc("POST /v1/diagnose", reg.handleDiagnose)
	mux.HandleFunc("POST /v1/alerts", alerts.handle)
	mux.HandleFunc("POST /v1/alerts/async", alerts.handleAsync)
	mux.HandleFunc("GET /v1/tasks/{id}", alerts.handleTask)
	return &apiHandler{mux, alerts}
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	// 写入失败时响应头已发送，不再尝试发送第二份报告。
	_ = json.NewEncoder(w).Encode(body)
}

func (reg *Registry) readSnapshot(w http.ResponseWriter, r *http.Request) (Snapshot, bool) {
	fail := func(status int, code string) {
		writeJSON(w, status, map[string]string{"error": code})
	}
	if r.URL.RawQuery != "" {
		fail(http.StatusBadRequest, "unexpected_query")
		return Snapshot{}, false
	}
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || r.Header.Get("Content-Encoding") != "" {
		fail(http.StatusUnsupportedMediaType, "json_required")
		return Snapshot{}, false
	}
	// load 最多读上限加一个字节，分块请求没有 Content-Length 时也受限。
	if r.ContentLength > maxSnapshotBytes {
		fail(http.StatusRequestEntityTooLarge, "snapshot_too_large")
		return Snapshot{}, false
	}
	s, err := reg.load(r.Body)
	if errors.Is(err, errSnapshotTooLarge) {
		fail(http.StatusRequestEntityTooLarge, "snapshot_too_large")
		return Snapshot{}, false
	}
	if err != nil {
		// 不把原始字段值、内部错误或整份快照回显到响应中。
		fail(http.StatusBadRequest, "invalid_snapshot")
		return Snapshot{}, false
	}
	return s, true
}

func (reg *Registry) handleDiagnose(w http.ResponseWriter, r *http.Request) {
	s, ok := reg.readSnapshot(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	result, err := diagnose(ctx, s, nil)
	if err != nil {
		writeDiagnosisError(w, err)
		return
	}
	result.Source = "HTTP 快照"
	writeJSON(w, http.StatusOK, result)
}

func writeDiagnosisError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, context.Canceled):
		return // 客户端已断开
	case errors.Is(err, context.DeadlineExceeded):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "diagnosis_timeout"})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "diagnosis_failed"})
	}
}

// 本机练习入口。监听地址固定，端口 0 便于并行测试。
func (reg *Registry) serve(ctx context.Context, port int, db string, planner *alertPlanner, out io.Writer) error {
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	defer ln.Close()
	api, err := reg.alertService(db, time.Now, planner)
	if err != nil {
		return err
	}
	// 正常退出走下面的限时排空。异常返回时也释放工作协程。
	defer api.alerts.cancel()
	defer api.alerts.stopAccepting()
	srv := &http.Server{
		Handler:           api,
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	if _, err := fmt.Fprintf(out, "OpsAgent http://%s\n", ln.Addr()); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		// 停止接收新连接，给正在处理的请求留下完成时间。
		grace, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := srv.Shutdown(grace); err != nil {
			_ = srv.Close()
			return err
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return api.alerts.shutdown(grace)
	}
}
