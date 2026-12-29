package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	planHTTP     = `{"primary":"http","evidence":"errors_5xx","counter":"","incident_id":"","alternative":"stop"}`
	stopHTTP     = `{"primary":"stop","evidence":"requests","counter":"","incident_id":"","alternative":"http"}`
	keepHTTP     = `{"primary":"http","evidence":"checked_matched","counter":"","incident_id":"","alternative":"latency"}`
	probeLatency = `{"primary":"latency","evidence":"p95_ms","counter":"","incident_id":"","alternative":"stop"}`
)

func TestModelProbeOptions(t *testing.T) {
	t.Setenv(ollamaCloud.keyEnv, lessonFakeKey)
	args := victoriaArgs(t, "https://example.invalid")
	parse := func(flags string) (monitorConfig, error) {
		return parseMonitor(context.Background(), append(args, strings.Fields(flags)...), io.Discard)
	}
	for _, f := range []string{"", "--ai", "--discovery-rca", "--discovery-rca --ai --ai-case-references", "--discovery-rca --ai --once --vl-end 2025-01-01T00:00:00Z", "--discovery-rca --ai --once --vl-backfill-days 1"} {
		if _, err := parse("--ai-investigate " + f); err == nil {
			t.Fatal(f)
		}
	}
	const base = "--ai --discovery-rca"
	plain, err := parse(base)
	if err != nil || plain.aiInvestigate {
		t.Fatal(err)
	}
	c, err := parse(base + " --ai-investigate")
	if err != nil || !c.aiInvestigate || c.victoriaScope() == plain.victoriaScope() {
		t.Fatal("history isolation", err)
	}
	// Trace correlation requires the top-level message field.
	for i, arg := range args {
		if arg == "_msg" {
			args[i] = "message"
		}
	}
	if _, err := parse(base + " --ai-investigate --vl-trace-field traceid --vl-investigate"); err != nil {
		t.Fatal(err)
	}
}

func TestModelProbeDecisions(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		together              bool
		budget                int
		replies               []string
		status, stop, primary string
	}{
		{"disjoint", false, 3, []string{planHTTP, probeLatency}, "selected", "hypothesis_selected", "latency"},
		{"coincident", true, 3, []string{planHTTP, keepHTTP}, "selected", "hypothesis_selected", "http"},
		{"stop", false, 3, []string{stopHTTP}, "skipped", "model_stop", ""},
		{"abstain", true, 3, []string{planHTTP, stopHTTP}, "skipped", "model_abstained", ""},
		{"no budget for reassessment", true, 1, []string{planHTTP}, "budget", "reassessment_unavailable", ""},
		{"unsupported hypothesis", false, 3, []string{planHTTP, keepHTTP}, "fallback", "reassessment_unavailable", ""},
		{"unverified evidence", true, 3, []string{planHTTP, planHTTP}, "fallback", "reassessment_unavailable", ""},
		{"invalid tool", true, 3, []string{strings.Replace(planHTTP, "http", "private-command", 1)}, "fallback", "plan_unavailable", ""},
		{"timeout", true, 3, []string{planHTTP, "timeout"}, "fallback", "reassessment_unavailable", ""},
		{"missing joint", true, 3, nil, "skipped", "", ""},
		{"unknown", true, 3, []string{planHTTP}, "skipped", "insufficient_overlap", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := probeFixture(t, tc.together)
			r := &d.Routes[0]
			if r.P95MS != 1800 || r.Requests != 100 || r.Errors5xx != 10 {
				t.Fatal("marginals")
			}
			switch tc.name {
			case "missing joint":
				r.httpOverlap = nil
			case "unknown":
				r.httpOverlap.ThresholdMS++
			}
			m := aiMonitor(t)
			m.cfg.aiInvestigate, m.cfg.budget = true, tc.budget
			calls := 0
			m.transport = cloudTransport(func(req *http.Request) (*http.Response, error) {
				if calls >= len(tc.replies) {
					t.Fatal("unexpected model request")
				}
				raw, err := io.ReadAll(req.Body)
				if err != nil {
					t.Fatal(err)
				}
				for _, private := range []string{"private-", "fixture-route", lessonFakeKey, "verify", "slow_failed", "incident_ids"} {
					if strings.Contains(string(raw), private) {
						t.Fatal("unexpected model input", private)
					}
				}
				var body struct{ Input string }
				var in rcaInput
				if json.Unmarshal(raw, &body) != nil || json.Unmarshal([]byte(body.Input), &in) != nil {
					t.Fatal("input")
				}
				if calls == 0 && (in.Entry != "probe" || strings.Contains(body.Input, "checked_") || in.Facts["errors_5xx"] != "10") {
					t.Fatal("planning projection")
				}
				if calls == 1 && (in.Entry != "reassess" || in.Facts["checked_slow"] != "10" || in.Facts["checked_matched"] != fmt.Sprint(r.httpOverlap.Failed)) {
					t.Fatal("check projection")
				}
				a := tc.replies[calls]
				calls++
				if a == "timeout" {
					return nil, context.DeadlineExceeded
				}
				return cloudResponse(200, responsesFixture(a)), nil
			})
			at := time.Now()
			e, err := m.discoveryTransition(context.Background(), at, d, incident{})
			if err != nil || e.Status != "alert" || e.AIStatus != tc.status || e.AIRepair != nil || r.RCA.RootCause != "unknown" || calls != len(tc.replies) || *e.AIAttempts != calls || e.AIBudget.Attempts != calls || e.AIBudget.InFlight != 0 {
				t.Fatal(err, e.AIStatus, e.AIReason, e.AIBudget)
			}
			if tc.stop == "" {
				if e.AIProbe != nil {
					t.Fatal("unexpected plan")
				}
				return
			}
			p := e.AIProbe
			if p == nil || p.Stop != tc.stop || p.Route != r.ID || (p.FirstUsage != nil) != (calls == 2) {
				t.Fatal(p)
			}
			if tc.name == "timeout" {
				if e.Usage != nil || e.AIBudget.UnknownRequests != 1 || e.AIBudget.TotalTokens != 77 {
					t.Fatal(e.AIBudget)
				}
			} else if e.Usage == nil || e.Usage.Total != 77 || e.AIBudget.TotalTokens != 77*calls {
				t.Fatal(e.AIBudget)
			}
			if v := r.RCA.Review; (v == nil) != (tc.primary == "") || v != nil && (v.Primary != tc.primary || v.NextCheck == "") {
				t.Fatal(v)
			}
			raw, _ := json.Marshal(e)
			if strings.Contains(string(raw), "private-command") {
				t.Fatal("unvalidated output persisted")
			}
			next, err := m.discoveryTransition(context.Background(), at.Add(time.Minute), probeFixture(t, tc.together), e)
			if err != nil || next.AIProbe != nil || *next.AIAttempts != 0 {
				t.Fatal("duplicate request")
			}
		})
	}
}

func TestModelProbeNarrowing(t *testing.T) {
	row := aiAlert("private-route").Routes[0]
	row.BusinessFailures, row.BusinessKnown = 2, 21
	row.Reasons = append(row.Reasons, "business_failure")
	row.Overlap = &discoveryOverlap{ThresholdMS: 1000, Slow: 4, SlowFailed: 2}
	data := discoveryEvidence(row)
	plan := probeOptions(row, data)
	if len(plan.Candidates) != 3 || plan.Facts["slow_failed"] != "" {
		t.Fatal(plan)
	}
	next := reassessInput(data, "mysql", checkProbe(row, "mysql"))
	if len(next.Candidates) != 3 || next.Facts["business_failures"] != "" || next.Facts["checked_samples_only"] != "1" || next.Facts["mysql_window_disagreement"] != "1" {
		t.Fatal(next)
	}
	answer := strings.Replace(mysqlChoice, "mysql_slow_samples", "checked_matched", 1)
	if _, err := next.parseChoice(answer); err != nil {
		t.Fatal(err)
	}
	if _, err := next.parseChoice(strings.Replace(answer, "mysql_window_disagreement", "", 1)); err == nil {
		t.Fatal("counter lost")
	}
}

func TestModelProbeVictoria(t *testing.T) {
	var queries atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries.Add(1)
		for range 20 {
			fmt.Fprintln(w, `{"_time":"2025-03-02T08:24:30Z","method":"GET","path":"/private/42","status":"503","duration":1200}`)
		}
	}))
	defer srv.Close()
	args := victoriaArgs(t, srv.URL)
	t.Setenv("OPSAGENT_VICTORIALOGS_TOKEN", "")
	t.Setenv(ollamaCloud.keyEnv, lessonFakeKey)
	ctx := context.Background()
	c, err := parseMonitor(ctx, append(args, "--once", "--api-p95-ms", "1000", "--discovery-rca", "--ai", "--ai-investigate", "--ai-provider", "ollama-cloud", "--ai-budget", "2"), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	j, err := openJournal(c.history, c.victoriaScope(), false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.close()
	m := monitor{cfg: c, journal: j}
	calls := 0
	m.transport = cloudTransport(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		for _, s := range []string{"orders-api", "/private", "2025-03", "sandbox", "request.done", lessonFakeKey} {
			if strings.Contains(string(b), s) {
				t.Fatal("source identifier", s)
			}
		}
		calls++
		if calls == 1 {
			return cloudResponse(200, ollamaFixture(planHTTP)), nil
		}
		return cloudResponse(200, ollamaFixture(keepHTTP)), nil
	})
	at := time.Date(2025, 3, 2, 8, 26, 0, 0, time.UTC)
	e, err := m.discoveryRound(ctx, at)
	if err != nil || e.AIStatus != "selected" || e.AIProbe == nil || e.AIProbe.Check == nil || e.AIProbe.Check.Matched != 20 || calls != 2 || queries.Load() != 1 {
		t.Fatal(err, e.AIStatus, e.AIReason, e.AIProbe, queries.Load())
	}
}

func TestModelProbeCompetition(t *testing.T) {
	for _, httpFirst := range []bool{false, true} {
		row := competingWindow(t, httpFirst).Routes[0]
		in := discoveryEvidence(row)
		plan := probeOptions(row, in)
		if len(plan.Candidates) != 3 || len(plan.Facts) != 5 || plan.Facts["slow_failed"] != "" || plan.Facts["business_known"] != "100" {
			t.Fatal(plan)
		}
		for _, tool := range []string{"business", "http"} {
			r := checkProbe(row, tool)
			want := 0
			if httpFirst == (tool == "http") {
				want = 10
			}
			if r == nil || r.Slow != 10 || r.Matched != want || r.Unknown != 0 {
				t.Fatal(r)
			}
			next := reassessInput(in, tool, r)
			for _, c := range next.Candidates {
				if c.ID != "latency" && c.ID != "stop" && (c.ID != tool || want == 0) {
					t.Fatal(c)
				}
			}
		}
	}
}
