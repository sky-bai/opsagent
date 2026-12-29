package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const proposalChoice = `{"evidence":1,"hypothesis":"retry_amplification","check":"inspect_attempts","refute":"unique_operations","related":2,"prediction":"coincident"}`

func proposalSample(t *testing.T) fleetReport {
	t.Helper()
	d, err := readExport("../../examples/fleet/windows.json", readFleet)
	if err != nil {
		t.Fatal(err)
	}
	r := d.analyze()
	r.Trends = analyzeFleetTrends(r)
	r.Patterns, err = analyzeFleetPatterns(r, "../../examples/fleet/signals.json")
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func TestFleetProposalValidate(t *testing.T) {
	r := proposalSample(t)
	for _, tc := range []struct{ answer, want string }{
		{proposalChoice, "model"},
		{strings.Replace(proposalChoice, "coincident", "independent", 1), "model"},
		{`{"evidence":0}`, "stop"},
		{`{"evidence":0,"related":0}`, "invalid"},
		{strings.Replace(proposalChoice, "2,", "1,", 1), "invalid"},
		{strings.Replace(proposalChoice, "coincident", "persists", 1), "invalid"},
		{strings.Replace(proposalChoice, "inspect_attempts", "check_spans", 1), "invalid"},
		{strings.Replace(proposalChoice, "unique_operations", "private-text", 1), "invalid"},
		{strings.Replace(proposalChoice, "1,", "1,\"evidence\":2,", 1), "invalid"},
		{strings.Replace(proposalChoice, "1,", "10,", 1), "invalid"},
		{strings.Replace(proposalChoice, "1,", "1,\"text\":\"no\",", 1), "invalid"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			q := func(context.Context, []chatMessage) (string, *cloudUsage, string) {
				return tc.answer, &cloudUsage{Total: 10}, ""
			}
			p, err := proposeFleet(context.Background(), r, fleetInputs{auto: true, state: filepath.Join(t.TempDir(), "review")}, "ollama-cloud", q, time.Now())
			if err != nil || p.Usage == nil || p.Usage.Total != 10 {
				t.Fatal(err, p)
			}
			switch tc.want {
			case "invalid":
				if p.Source != "rules" || p.Fallback != "invalid" || p.Related != 0 || strings.Contains(p.Note, "private-text") {
					t.Fatal(p)
				}
			case "model":
				if p.Source != "model" || p.Service != "payments" || p.Related != 2 || p.Prediction == "" || !strings.Contains(p.Note, "timeout") {
					t.Fatal(p)
				}
			case "stop":
				if p.Source != "model" || p.Hypothesis != "stop" || p.Service != "" {
					t.Fatal(p)
				}
			}
		})
	}
}
func TestFleetProposalGateCLI(t *testing.T) {
	args := []string{"--file", "../../examples/fleet/windows.json", "--signals", "../../examples/fleet/signals.json", "--auto-review"}
	state := filepath.Join(t.TempDir(), "review")
	var b bytes.Buffer
	if err := fleetCLI(context.Background(), append(args, "--review", "preview", "--review-state", state), &b); err != nil {
		t.Fatal(err)
	}
	var report fleetReport
	if err := json.Unmarshal(b.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Proposal == nil || report.Proposal.Gate != "preview" || len(report.Proposal.Preview) != 2 || len(report.Diagnosis.Preview) != 0 {
		t.Fatal(report.Proposal)
	}
	raw := report.Proposal.Preview[1].Content
	for _, s := range []string{"payments", "orders", "service", "gateway", "2026", "job_anomaly", "source", "note"} {
		if strings.Contains(raw, s) {
			t.Fatal(raw)
		}
	}
	if _, err := os.Stat(state); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, opts := range [][]string{{"--review", "ollama-cloud"}, {"--plan", "evidence-first"}, {"--rounds", "2"}, {"--review", "preview", "--format", "markdown"}} {
		b.Reset()
		if err := fleetCLI(context.Background(), append(args, opts...), &b); err == nil || b.Len() != 0 {
			t.Fatal(opts)
		}
	}
	b.Reset()
	if err := fleetCLI(context.Background(), append(args, "--format", "markdown"), &b); err != nil || !strings.Contains(b.String(), "retry_amplification") {
		t.Fatal(err)
	}
}
func TestFleetAutoReviewSinglePath(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	state := filepath.Join(t.TempDir(), "review")
	in := fleetInputs{propose: true, auto: true, state: state, signals: "../../examples/fleet/signals.json", file: "../../examples/fleet/evidence.json", rounds: 1}
	r := proposalSample(t)
	calls := 0
	q := func(context.Context, []chatMessage) (string, *cloudUsage, string) { calls++; return "", nil, "timeout" }
	if err := r.investigate(context.Background(), in, "ollama-cloud", q); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || r.Proposal.Fallback != "timeout" || r.RootCause != "unknown" {
		t.Fatal(calls, r.Proposal)
	}
	p, err := proposeFleet(context.Background(), r, in, "ollama-cloud", q, now)
	if err != nil || calls != 1 || p.Gate != "replayed_window" {
		t.Fatal(p, err)
	}
	r = diagnosisFixture(t, fleetServiceInput("private", fleetCleanWindow, fleetCleanWindow))
	r.Trends = analyzeFleetTrends(r)
	r.Patterns = []fleetPattern{{Service: "private", Window: 1, Kind: "retry_storm", Count: 10}}
	p, err = proposeFleet(context.Background(), r, in, "ollama-cloud", q, now)
	if err != nil || calls != 1 || p.Gate != "below_threshold" {
		t.Fatal(p, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := proposeFleet(ctx, r, in, "ollama-cloud", q, now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestFleetReviewReservations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stream")
	now := time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	var sent atomic.Int32
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g, err := reserveFleetReview(path, now, now)
			if err != nil {
				t.Error(err)
			}
			switch g {
			case "reserved":
				sent.Add(1)
			case "busy", "replayed_window":
			default:
				t.Error(g)
			}
		}()
	}
	wg.Wait()
	if sent.Load() != 1 {
		t.Fatal(sent.Load())
	}
	check := func(end, at time.Time, want string) {
		t.Helper()
		g, err := reserveFleetReview(path, end, at)
		if err != nil || g != want {
			t.Fatal(g, err)
		}
	}
	check(now, now.Add(time.Hour), "replayed_window")
	check(now.Add(time.Minute), now.Add(time.Minute), "cooldown")
	for i := 1; i < 8; i++ {
		ts := now.Add(time.Duration(i) * fleetReviewCooldown)
		check(ts, ts, "reserved")
	}
	check(now.Add(3*time.Hour), now.Add(3*time.Hour), "daily_limit")
	check(now.Add(24*time.Hour), now.Add(24*time.Hour), "reserved")
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := reserveFleetReview(path, now, now); !errors.Is(err, errFleetReviewState) {
		t.Fatal(err)
	}
}

func TestFleetJobProposalsRespectObservedStarts(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("worker", fleetCleanWindow, fleetCleanWindow))
	r.Trends = analyzeFleetTrends(r)
	for _, tc := range []struct {
		started, failed int
		want            string
	}{{1, 0, "schedule_gap"}, {2, 1, "execution_failure"}} {
		row := fleetSignalRow{Service: "worker", Window: 2, Errors: new(int), Invalid: new(int), Timeout: new(int), Rejected: new(int), Expected: new(int), Started: &tc.started, Failed: &tc.failed}
		*row.Expected = 2
		r.Patterns = row.appendPatterns(nil, r.Services[0].Windows)
		facts := proposalFacts(r, true)
		if len(facts) != 1 || len(facts[0].Options) != 1 || facts[0].Options[0].Hypothesis != tc.want {
			t.Fatal(facts)
		}
	}
}
