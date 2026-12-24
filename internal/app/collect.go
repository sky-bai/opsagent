package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/sky-bai/opsagent/internal/config"
	"github.com/sky-bai/opsagent/pkg/provider"
)

// Both demo adapters use the same fictional aggregates. The selected span
// controls replay timestamps only. It does not recompute real metrics.
type demoSource struct {
	sample Snapshot
	end    time.Time
	fault  string
}

func newDemoSource(s Snapshot, at time.Time, fault string) demoSource {
	return demoSource{s, at.UTC().Truncate(time.Duration(s.Minutes) * time.Minute), fault}
}

func (d demoSource) Fetch(ctx context.Context, q provider.Query) (provider.Window, error) {
	s := d.sample
	span := time.Duration(s.Minutes) * time.Minute
	previous := q.End.Equal(d.end.Add(-span))
	if q.Service != s.Service || q.End.Sub(q.Start) != span || (!previous && !q.End.Equal(d.end)) {
		return provider.Window{}, errors.New("模拟窗口与请求不符")
	}
	if err := ctx.Err(); err != nil {
		return provider.Window{}, err
	}
	if d.fault == "timeout" {
		<-ctx.Done()
		return provider.Window{}, ctx.Err()
	}
	w := provider.Window{Query: q, Metrics: map[string]map[string]int{}}
	if d.fault == "skew" {
		w.Start = w.Start.Add(-time.Minute)
	}
	for name, group := range s.Signals {
		for k, n := range group {
			field, base := strings.CutPrefix(k, "previous_")
			if base != previous {
				continue
			}
			if w.Metrics[name] == nil {
				w.Metrics[name] = map[string]int{}
			}
			w.Metrics[name][field] = n
		}
	}
	return w, nil
}

func demoMetrics(s Snapshot, at time.Time, fault string) http.Handler {
	source := newDemoSource(s, at, fault)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query()
		start, err1 := time.Parse(time.RFC3339, v.Get("start"))
		stop, err2 := time.Parse(time.RFC3339, v.Get("end"))
		if r.Method != http.MethodGet || r.URL.Path != "/metrics" || err1 != nil || err2 != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		window, err := source.Fetch(r.Context(), provider.Query{Service: v.Get("service"), Start: start, End: stop})
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(window)
	})
}

func (reg *Registry) collectCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("collect", flag.ContinueOnError)
	// The flag package includes untrusted arguments in parse errors.
	fs.SetOutput(io.Discard)
	path := fs.String("config", "", "显式读取一个 YAML 采集配置文件")
	check := fs.Bool("check-config", false, "仅检查并输出有效的非敏感配置和来源")
	fs.String("provider", "", "模拟来源 http（默认回环）或 memory（内存）")
	fs.String("case", "", "内置虚构监控场景，默认 slow")
	fs.String("window-minutes", "", "重放窗口分钟数 1 到 1440，默认跟随场景")
	fs.String("timeout", "", "两窗共用采集时限 1ms 到 1m，默认 1s")
	when := fs.String("at", "", "带时区的 RFC3339 时间，默认使用当前时刻，按 UTC 对齐最近完整窗")
	fault := fs.String("fault", "none", "模拟监控故障 none、skew（错窗）或 timeout（超时）")
	snapshot := fs.Bool("snapshot", false, "仅输出快照 JSON，供 -file 回放")
	usage := errors.New("请使用 collect -h 查看参数")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(out)
			fs.Usage()
			return err
		}
		return usage
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if fs.NArg() != 0 || (*fault != "none" && *fault != "skew" && *fault != "timeout") || (*check && (*snapshot || *fault != "none")) {
		return usage
	}
	at := time.Now()
	if *when != "" {
		var err error
		at, err = time.Parse(time.RFC3339, *when)
		if err != nil || at.IsZero() {
			return errors.New("请使用带时区的 RFC3339 时间")
		}
	}
	pathSet := false
	overrides := make(map[string]string)
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "config":
			pathSet = true
		case "case", "provider", "window-minutes", "timeout":
			overrides[strings.ReplaceAll(f.Name, "-", "_")] = f.Value.String()
		}
	})
	if pathSet && *path == "" {
		return usage
	}
	cfg, err := config.Resolve(*path, os.LookupEnv, overrides)
	if err != nil {
		return err
	}
	s, err := reg.example(cfg.Case)
	if err != nil {
		return errors.New("collection.case 必须是 -list 中的内置场景")
	}
	if cfg.WindowMinutes != 0 {
		s.Minutes = cfg.WindowMinutes
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if *check {
		return enc.Encode(map[string]any{
			"provider": cfg.Provider, "case": cfg.Case, "window_minutes": s.Minutes,
			"timeout": cfg.Timeout.String(), "sources": cfg.Sources,
		})
	}
	collected, err := reg.collectDemo(ctx, s, at, *fault, cfg)
	if err != nil {
		return err
	}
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

func (reg *Registry) collectDemo(ctx context.Context, s Snapshot, at time.Time, fault string, cfg config.Collection) (Snapshot, error) {
	var source provider.Provider
	switch cfg.Provider {
	case "memory":
		source = newDemoSource(s, at, fault)
	case "http":
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return Snapshot{}, errors.New("无法启动本机模拟监控接口")
		}
		server := &http.Server{Handler: demoMetrics(s, at, fault), ReadHeaderTimeout: time.Second}
		defer listener.Close()
		defer server.Close()
		go server.Serve(listener)
		adapter := newHTTPMetrics("http://" + listener.Addr().String() + "/metrics")
		defer adapter.client.CloseIdleConnections()
		source = adapter
	default:
		return Snapshot{}, errors.New("不支持的模拟数据源")
	}
	readCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	return reg.collectSnapshot(readCtx, source, s.Service, s.Entry, s.Minutes, at)
}
