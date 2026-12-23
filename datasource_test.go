package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sky-bai/opsagent/internal/collection"
)

type windowFunc func(context.Context, collection.Query) (collection.Window, error)

func (f windowFunc) Fetch(ctx context.Context, q collection.Query) (collection.Window, error) {
	return f(ctx, q)
}

func TestDataSourceWindows(t *testing.T) {
	at := time.Date(2026, 1, 8, 14, 17, 9, 0, time.FixedZone("UTC+8", 8*3600))
	want := time.Date(2026, 1, 8, 6, 0, 0, 0, time.UTC)
	var queries []collection.Query
	current := map[string]map[string]int{
		"api": {"p95_ms": 3200, "requests": 10000, "errors_5xx": 35},
		"sql": {"count": 156, "max_ms": 2750},
	}
	provider := windowFunc(func(_ context.Context, q collection.Query) (collection.Window, error) {
		queries = append(queries, q)
		if len(queries) == 1 {
			return collection.Window{Query: q, Metrics: current}, nil
		}
		return collection.Window{Query: q, Metrics: map[string]map[string]int{"api": {"p95_ms": 120}, "sql": {"count": 0}}}, nil
	})
	got, err := builtins.collectSnapshot(context.Background(), provider, "orders-api", "api", 15, at)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(queries, []collection.Query{{Service: "orders-api", Start: want, End: want.Add(15 * time.Minute)}, {Service: "orders-api", Start: want.Add(-15 * time.Minute), End: want}}) {
		t.Fatal(queries)
	}
	if n, ok := got.Signals["sql"]["previous_count"]; !ok || n != 0 || got.Signals["api"]["previous_p95_ms"] != 120 || len(current["api"]) != 3 {
		t.Fatal(got)
	}
	t.Log(queries)
}

func TestDataSourceRoundTrip(t *testing.T) {
	for _, name := range cases() {
		t.Run(name, func(t *testing.T) {
			original, err := example(name)
			if err != nil {
				t.Fatal(err)
			}
			at := original.Start.Add(time.Duration(original.Minutes) * time.Minute)
			var calls atomic.Int32
			handler := demoMetrics(original, at, "none")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				handler.ServeHTTP(w, r)
			}))
			defer srv.Close()
			client := newHTTPMetrics(srv.URL + "/metrics")
			defer client.client.CloseIdleConnections()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			got, err := builtins.collectSnapshot(ctx, client, original.Service, original.Entry, original.Minutes, at)
			if err != nil || !reflect.DeepEqual(original.Signals, got.Signals) || !got.Start.Equal(original.Start) || got.Service != original.Service || got.Entry != original.Entry {
				t.Fatal(err, got)
			}
			want := int32(2)
			if name == "network" {
				want = 1
			}
			if calls.Load() != want {
				t.Fatal(calls.Load(), want)
			}
		})
	}
}

func TestDataSourceReject(t *testing.T) {
	for _, mode := range []string{"wrong_service", "skew", "stale_previous", "no_baseline", "invalid_current", "injected", "empty", "unknown", "out_of_range"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			p := windowFunc(func(_ context.Context, q collection.Query) (collection.Window, error) {
				calls++
				w := collection.Window{Query: q, Metrics: map[string]map[string]int{"api": {"p95_ms": 120, "requests": 10, "errors_5xx": 0}}}
				switch mode {
				case "wrong_service":
					w.Service = "another"
				case "skew":
					w.End = w.End.Add(time.Second)
				case "stale_previous":
					if calls == 2 {
						w.Start = w.Start.Add(-time.Minute)
					}
				case "no_baseline":
					if calls == 2 {
						delete(w.Metrics, "api")
					}
				case "invalid_current":
					delete(w.Metrics["api"], "errors_5xx")
				case "injected":
					w.Metrics["api"]["previous_p95_ms"] = 1
				case "empty":
					w.Metrics["api"] = nil
				case "unknown":
					w.Metrics["other"] = map[string]int{"x": 1}
				case "out_of_range":
					w.Metrics["api"]["errors_5xx"] = 11
				}
				return w, nil
			})
			got, err := builtins.collectSnapshot(context.Background(), p, "orders-api", "api", 15, time.Now())
			if err == nil || got.Signals != nil {
				t.Fatal(got, err)
			}
		})
	}
}

func TestDataSourceProtocol(t *testing.T) {
	var redirects atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/trap", http.StatusFound)
		case "/trap":
			redirects.Add(1)
		case "/error":
			http.Error(w, "private", http.StatusBadGateway)
		case "/large":
			fmt.Fprint(w, strings.Repeat(" ", maxSnapshotBytes+1))
		case "/duplicate":
			fmt.Fprint(w, `{"metrics":{},"metrics":{}}`)
		case "/null":
			fmt.Fprint(w, `{"metrics":{"api":{"requests":null}}}`)
		}
	}))
	defer s.Close()
	for _, path := range []string{"/redirect", "/error", "/large", "/duplicate", "/null"} {
		p := newHTTPMetrics(s.URL + path)
		_, err := p.Fetch(context.Background(), collection.Query{})
		p.client.CloseIdleConnections()
		if err == nil || strings.Contains(err.Error(), "private") || redirects.Load() != 0 {
			t.Fatal(path, err)
		}
	}
}

func TestDataSourceCLI(t *testing.T) {
	var out bytes.Buffer
	args := []string{"collect", "-case", "slow", "-at", "2026-01-08T14:17:00+08:00", "-snapshot"}
	if err := cli(context.Background(), args, &out); err != nil {
		t.Fatal(err)
	}
	s, err := load(&out)
	if err != nil || s.Signals["sql"]["previous_count"] != 3 || s.Start.Format(time.RFC3339) != "2026-01-08T06:00:00Z" {
		t.Fatal(err, s)
	}
	out.Reset()
	if err := cli(context.Background(), []string{"collect", "-case", "missing"}, &out); err != nil {
		t.Fatal(err)
	}
	var r Report
	if json.Unmarshal(out.Bytes(), &r) != nil || !slices.Equal(r.Missing, []string{"logs", "db", "sql"}) || len(r.Findings) != 0 {
		t.Fatal(out.String())
	}
	for _, bad := range [][]string{{"-url", "private"}, {"-live"}, {"-at", "14:17"}, {"-fault", "unknown"}, {"-fault", "skew"}, {"extra"}} {
		if cli(context.Background(), append([]string{"collect"}, bad...), io.Discard) == nil {
			t.Fatal(bad)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(cli(ctx, []string{"collect"}, io.Discard), context.Canceled) {
		t.Fatal("未响应取消")
	}
	ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	out.Reset()
	if err := cli(ctx, []string{"collect", "-fault", "timeout"}, &out); !errors.Is(err, context.DeadlineExceeded) || out.Len() != 0 {
		t.Fatal(err, out.String())
	}
}
