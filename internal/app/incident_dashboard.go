package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/sky-bai/opsagent/internal/dashboard"
)

func (j *journal) handler(host string) http.Handler {
	assets := dashboard.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		origin := r.Header.Get("Origin")
		site := r.Header.Get("Sec-Fetch-Site")
		if r.Host != host || (origin != "" && origin != "http://"+host) || (site != "" && site != "none" && site != "same-origin") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/api/incidents" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_ = json.NewEncoder(w).Encode(j.snapshot())
			return
		}
		assets.ServeHTTP(w, r)
	})
}

func (j *journal) serveDashboard(ctx context.Context, port int, run func(context.Context) error) error {
	if port < 1 || port > 65535 {
		return errors.New("控制台端口应在 1 到 65535 之间")
	}
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return errors.New("无法监听本机控制台端口")
	}
	server := http.Server{Handler: j.handler(ln.Addr().String()), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(ln)
		cancel()
	}()
	err = run(child)
	_ = server.Close()
	if serveErr := <-done; !errors.Is(serveErr, http.ErrServerClosed) {
		return errors.New("控制台已意外停止")
	}
	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return nil
	}
	return err
}

func dashboardCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("dashboard", flag.ContinueOnError)
	path := fs.String("history", "", "已停止写入的监控历史库")
	port := fs.Int("port", 8787, "仅在 127.0.0.1 监听")
	if err := parseLocal(ctx, fs, args, out); err != nil {
		return err
	}
	j, err := openJournal(*path, "", false, true)
	if err != nil {
		return err
	}
	defer j.close()
	return j.serveDashboard(ctx, *port, func(ctx context.Context) error {
		if _, err := fmt.Fprintf(out, "http://127.0.0.1:%d/\n", *port); err != nil {
			return err
		}
		<-ctx.Done()
		return nil
	})
}
