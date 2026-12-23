package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/sky-bai/opsagent/internal/collection"
)

// 演示数据来自内置虚构快照。把前窗字段拆到独立响应，按指定时间重放。
func demoMetrics(s Snapshot, at time.Time, fault string) http.Handler {
	span := time.Duration(s.Minutes) * time.Minute
	end := at.UTC().Truncate(span)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query()
		start, err1 := time.Parse(time.RFC3339, v.Get("start"))
		stop, err2 := time.Parse(time.RFC3339, v.Get("end"))
		previous := stop.Equal(end.Add(-span))
		if r.Method != http.MethodGet || r.URL.Path != "/metrics" || v.Get("service") != s.Service || err1 != nil || err2 != nil || stop.Sub(start) != span || (!previous && !stop.Equal(end)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if fault == "timeout" {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
			return
		}
		window := collection.Window{Query: collection.Query{Service: s.Service, Start: start, End: stop}, Metrics: map[string]map[string]int{}}
		if fault == "skew" {
			window.Start = window.Start.Add(-time.Minute)
		}
		for name, group := range s.Signals {
			for k, n := range group {
				field, base := strings.CutPrefix(k, "previous_")
				if base != previous {
					continue
				}
				if window.Metrics[name] == nil {
					window.Metrics[name] = map[string]int{}
				}
				window.Metrics[name][field] = n
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(window)
	})
}

func (reg *Registry) collectCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("collect", flag.ContinueOnError)
	fs.SetOutput(out)
	name := fs.String("case", "slow", "内置虚构监控场景")
	when := fs.String("at", "", "带时区的 RFC3339 时间，默认使用当前时刻，按 UTC 对齐最近完整窗")
	fault := fs.String("fault", "none", "模拟监控故障 none、skew（错窗）或 timeout（超时）")
	snapshot := fs.Bool("snapshot", false, "仅输出快照 JSON，供 -file 回放")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || (*fault != "none" && *fault != "skew" && *fault != "timeout") {
		return errors.New("请使用 collect -h 查看参数")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	at := time.Now()
	if *when != "" {
		var err error
		at, err = time.Parse(time.RFC3339, *when)
		if err != nil || at.IsZero() {
			return errors.New("请使用带时区的 RFC3339 时间")
		}
	}
	s, err := reg.example(*name)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return errors.New("无法启动本机模拟监控接口")
	}
	server := &http.Server{Handler: demoMetrics(s, at, *fault), ReadHeaderTimeout: time.Second}
	defer listener.Close()
	defer server.Close()
	go server.Serve(listener)
	provider := newHTTPMetrics("http://" + listener.Addr().String() + "/metrics")
	defer provider.client.CloseIdleConnections()
	readCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	collected, err := reg.collectSnapshot(readCtx, provider, s.Service, s.Entry, s.Minutes, at)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if *snapshot {
		return enc.Encode(collected)
	}
	r, err := diagnose(ctx, collected, nil)
	if err != nil {
		return err
	}
	r.Source = "本机模拟监控（虚构数据）"
	return enc.Encode(r)
}
