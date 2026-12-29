package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestVictoriaInvestigation(t *testing.T) {
	const stamp = "2025-03-02T08:24:30Z"
	const request = `{"_time":"` + stamp + `","method":"GET","path":"/secret-path/42","status":"502","duration":"420","traceid":"secret-key"}` + "\n"
	const event = `{"_time":"` + stamp + `","service":"orders","traceid":"secret-key","level":"info"}` + "\n"
	const timing = `{"_time":"` + stamp + `","service":"orders","traceid":"secret-key","dependency":"db","duration_ms":240}` + "\n"
	warning := strings.Replace(event, "info", "warn", 1)
	slow := strings.Replace(request, "420", "1700", 1)
	second := func(s string) string {
		return strings.NewReplacer("secret-key", "other-key", "secret-path", "other-path").Replace(s)
	}
	for _, tc := range []struct {
		name, req, events, deps, stop string
		reads                         int
	}{
		{"healthy", strings.Replace(request, "502", "200", 1), "", "", "no_samples", 1},
		{"ambiguous", request + strings.Replace(request, "secret-key", "other-key", 1), "", "", "no_unique_key", 1},
		{"no key", strings.Replace(request, "secret-key", "", 1), "", "", "no_unique_key", 1},
		{"duplicate", request + strings.Replace(request, "420", "421", 1), "", "", "no_unique_key", 1},
		{"failed first read", request, event + "broken", "", "events_unavailable", 2},
		{"no events", slow, "", "", "no_aligned_event", 2},
		{"skew", slow, strings.Replace(warning, "24:30", "24:15", 1), "", "no_aligned_event", 2},
		{"fast info", request, event, "", "no_dependency_signal", 2},
		{"slow warning", slow, warning, timing, "request_timing_found", 3},
		{"fast warning", request, warning, timing, "request_timing_found", 3},
		{"slow info", slow, event, timing, "request_timing_found", 3},
		{"wait only", slow, event, strings.Replace(timing, "duration_ms", "wait_ms", 1), "request_timing_found", 3},
		{"wrong key", slow, event, second(timing), "no_request_timing", 3},
		{"late", slow, event, strings.Replace(timing, "24:30", "24:31", 1), "no_request_timing", 3},
		{"resource only", slow, event, strings.Replace(timing, `"db","duration_ms":240`, `"redis","memory_pct":97`, 1), "no_request_timing", 3},
		{"partial dependency", slow, warning, timing + "broken", "dependencies_unavailable", 3},
		{"different scope", slow, warning, strings.Replace(timing, "orders", "elsewhere", 1), "dependencies_unavailable", 3},
		{"mixed routes", slow + second(request), event + second(event), timing + second(timing), "request_timing_found", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := int(calls.Add(1))
				args := r.URL.Query()
				q := args.Get("query")
				if r.Method != "GET" || r.URL.Path != "/select/logsql/query" || strings.Contains(q, "secret") || strings.Contains(q, "other-key") || !strings.Contains(q, `"service":="orders"`) || args.Get("start") != "2025-03-02T08:20:00Z" || args.Get("end") != "2025-03-02T08:25:00Z" || args.Get("allow_partial_response") != "0" {
					t.Error("unsafe query")
				}
				switch n {
				case 1:
					io.WriteString(w, tc.req)
				case 2:
					if !strings.Contains(q, "AND NOT") || strings.Contains(q, "dependency") {
						t.Error("expected application projection")
					}
					io.WriteString(w, tc.events)
				case 3:
					if !strings.Contains(q, "AND dependency:in(") || !strings.Contains(q, "duration_ms") {
						t.Error("expected filtered dependency projection")
					}
					io.WriteString(w, tc.deps)
				default:
					t.Error("repeated probe")
				}
			}))
			defer srv.Close()
			t.Setenv("OPSAGENT_VICTORIALOGS_URL", srv.URL)
			t.Setenv("OPSAGENT_VICTORIALOGS_TOKEN", "")
			path := filepath.Join(t.TempDir(), "history.db")
			base := []string{"monitor", "--live", "--once", "--service", "orders", "--victorialogs", "--vl-end", "2025-03-02T08:25:00Z", "--window", "5m", "--history", path, "--cri-request-message", "done", "--cri-min-requests", "1", "--discovery-rca"}
			args := append(base, "--vl-trace-field", "traceid", "--vl-investigate")
			var first *investigation
			for i := range 2 {
				var out bytes.Buffer
				if err := Run(context.Background(), args, &out); err != nil {
					t.Fatal(err)
				}
				var e incident
				if err := json.Unmarshal(out.Bytes(), &e); err != nil || e.Discovery == nil || e.Discovery.Investigation == nil {
					t.Fatal(err, out.String())
				}
				d := e.Discovery
				plan := d.Investigation
				if plan.Stop != tc.stop || len(plan.Steps) != tc.reads-1 || plan.Next == "" || int(calls.Load()) != tc.reads || e.AIStatus != "disabled" {
					t.Fatal(out.String(), calls.Load())
				}
				if i == 0 {
					first = plan
					if d.QueryStats.Queries != tc.reads {
						t.Fatal(d.QueryStats)
					}
				} else if !reflect.DeepEqual(first, plan) || d.QueryStats.Queries != 0 || d.QueryStats.CacheHits != 1 {
					t.Fatal("cache changed decision", out.String())
				}
				if tc.name != "healthy" && e.Status != "alert" {
					t.Fatal("lost alert", out.String())
				}
				for _, row := range d.Routes {
					if row.RCA == nil {
						continue
					}
					if row.RCA.RootCause != "unknown" {
						t.Fatal("inferred root cause")
					}
					for _, link := range row.RCA.Application {
						if tc.reads == 3 && (link.State != "matched" || link.Events != 1) {
							t.Fatal("first observation lost or counted twice", link)
						}
						if tc.stop == "dependencies_unavailable" && link.Dependencies != nil {
							t.Fatal("partial evidence retained")
						}
						if tc.name == "mixed routes" && ((row.MaxMS == 420) != (link.Dependencies == nil)) {
							t.Fatal("wrong sample investigated")
						}
					}
				}
				if tc.reads == 3 {
					step := plan.Steps[1]
					expected := map[string]string{"fast warning": "aligned_warning_or_error", "slow info": "slow_sample", "slow warning": "slow_and_event_signals"}
					if name := expected[tc.name]; name != "" && name != step.Reason {
						t.Fatal(step)
					}
					if step.Samples != 1 || (step.Matched == 1) != (tc.stop == "request_timing_found") {
						t.Fatal(step)
					}
				}
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				for _, secret := range []string{"secret-key", "other-key", "secret-path", "other-path"} {
					if strings.Contains(out.String(), secret) || bytes.Contains(raw, []byte(secret)) {
						t.Fatal("leaked identifier")
					}
				}
			}
			if err := Run(context.Background(), args[:len(args)-1], io.Discard); err == nil || int(calls.Load()) != tc.reads {
				t.Fatal("reused incompatible cache")
			}
		})
	}
}

func TestVictoriaInvestigationConfig(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer srv.Close()
	t.Setenv("OPSAGENT_VICTORIALOGS_URL", srv.URL)
	t.Setenv("OPSAGENT_VICTORIALOGS_TOKEN", "")
	for i, extra := range [][]string{nil, {"--victorialogs", "--discovery-rca"}, {"--victorialogs", "--vl-trace-field", "traceid"}, {"--victorialogs", "--discovery-rca", "--vl-trace-field", "traceid", "--vl-dependencies"}, {"--victorialogs", "--discovery-rca", "--vl-trace-field", "traceid", "--vl-service-field", "dependency"}} {
		args := []string{"monitor", "--live", "--once", "--service", "orders", "--history", filepath.Join(t.TempDir(), fmt.Sprintf("cache-%d.db", i)), "--vl-investigate", "--cri-request-message", "done"}
		if err := Run(context.Background(), append(args, extra...), io.Discard); err == nil || calls.Load() != 0 {
			t.Fatal("invalid flag combination", i)
		}
	}
}
