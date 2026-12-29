package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFleetProbeCLI(t *testing.T) {
	const (
		start  = "2026-01-01T01:05:00Z"
		end    = "2026-01-01T01:10:00Z"
		doc    = `{"schema":1,"minutes":5,"series":[{"service":"api","source":"edge","fingerprint":"timeout","windows":[{"end":"` + end + `","lines":100,"labeled":100,"errors":1}]}]}`
		config = `{"schema":1,"minutes":5,"windows":3,"end":"` + end + `","sources":[{"source":"edge","profile":"LAB","services":["api","worker"],"service_field":"service","classify_errors":true,"clusters":true}]}`
		common = `{"_time":"` + start + `","trace_id":"private-001"`
		seed   = common + "}\n"
		entry  = common + `,"entry_route":"submit","entry_outcome":"failure"}` + "\n"
		parent = common + `,"service":"api","span_id":"span-secretA","parent_span_id":"root","span_status":"failed"}` + "\n"
		child  = common + `,"service":"worker","span_id":"span-secretB","parent_span_id":"span-secretA","span_status":"failed"}` + "\n"
	)
	dir := t.TempDir()
	file, cfg := filepath.Join(dir, "window"), filepath.Join(dir, "config")
	for path, value := range map[string]string{file: doc, cfg: config} {
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	when, err := time.Parse(time.RFC3339, end)
	if err != nil {
		t.Fatal(err)
	}
	id := investigationCaseID("api", "edge", "timeout", when, 5)
	for _, tc := range []struct {
		name     string
		bodies   []string
		status   string
		requests int
	}{
		{"linked", []string{seed, entry, parent + child}, "linked", 1},
		{"preview", nil, "not_selected", 0},
		{"no_trace", []string{`{"_time":"` + start + `"}` + "\n"}, "no_trace", 0},
		{"no_entry", []string{seed, ""}, "no_entry", 0},
		{"outside_window", []string{strings.Replace(seed, start, end, 1)}, "unavailable", 0},
		{"wrong_trace", []string{seed, strings.Replace(entry, "private-001", "private-002", 1)}, "unavailable", 0},
		{"extra_column", []string{common + `,"_msg":"do-not-export"}` + "\n"}, "unavailable", 0},
		{"partial", []string{seed, entry}, "unavailable", 0},
		{"wrong_peer", []string{seed, entry, parent + strings.Replace(child, "worker", "unlisted", 1)}, "unavailable", 1},
		{"missing_root_marker", []string{seed, entry, strings.Replace(parent, `"root"`, `""`, 1) + child}, "unavailable", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				i := int(hits.Add(1)) - 1
				if i >= len(tc.bodies) {
					t.Error("unexpected extra projection")
					http.Error(w, "", 400)
					return
				}
				q := r.URL.Query()
				if r.Method != "GET" || r.URL.Path != "/select/logsql/query" || q.Get("start") != start || q.Get("end") != end || q.Get("allow_partial_response") != "0" || q.Get("limit") != []string{"33", "129", "257"}[i] {
					t.Error("unexpected scope")
				}
				if !strings.Contains(q.Get("query"), []string{"_time,trace_id,traceid", "entry_route,entry_outcome", "span_id,parent_span_id,span_status"}[i]) || (i > 0 && !strings.Contains(q.Get("query"), "private-001")) {
					t.Error("unexpected order or trace projection")
				}
				if tc.name == "partial" && i == 1 {
					w.Header().Set("VL-Partial-Response", "true")
				}
				_, _ = io.WriteString(w, tc.bodies[i])
			}))
			defer server.Close()
			t.Setenv("OPSAGENT_VL_LAB_URL", server.URL)
			t.Setenv("OPSAGENT_VL_LAB_TOKEN", "private-credential")
			mode := "rules"
			if tc.name == "preview" {
				mode = "preview"
			}
			var out bytes.Buffer
			if err := fleetCLI(context.Background(), []string{"investigate", "--file", file, "--case", id, "--probe-config", cfg, "--review", mode}, &out); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"private-", "span-secret", "do-not-export", "submit", "unlisted", server.URL} {
				if strings.Contains(out.String(), key) {
					t.Fatal("private projection leaked")
				}
			}
			var r investigationReport
			if err := json.Unmarshal(out.Bytes(), &r); err != nil || len(r.Cases) != 1 {
				t.Fatal("invalid report", err)
			}
			c := r.Cases[0]
			if c.Probe == nil || c.Probe.Reads != len(tc.bodies) || int(hits.Load()) != len(tc.bodies) || c.Probe.Status != tc.status || c.Impact.Requests != tc.requests || c.Impact.FailureRate != nil || r.Quality.Requests != 0 {
				t.Fatalf("probe=%+v, hits=%d, requests=%d", c.Probe, hits.Load(), c.Impact.Requests)
			}
			if tc.name == "linked" {
				steps := c.Investigation.Steps
				if len(steps) != 3 || steps[0].Tool != "requests" || steps[1].Tool != "dependencies" || steps[2].Tool != "baseline" {
					t.Fatal("unexpected tool order")
				}

				if c.Impact.Calls != 1 || c.Impact.Failed != 1 || !slices.Equal(c.Impact.Candidates, []string{"worker"}) {
					t.Fatal("missing linked failure")
				}
			} else if c.Impact.Calls != 0 || len(c.Impact.Candidates) != 0 {
				t.Fatal("invented chain")
			}
		})
	}
}
