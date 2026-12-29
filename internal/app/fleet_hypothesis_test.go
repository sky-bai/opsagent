package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestFleetHypothesisSelection(t *testing.T) {
	ctx := context.Background()
	r := diagnosisFixture(t, fleetServiceInput("private-alpha", fleetCleanWindow, fleetErrorWindow), fleetServiceInput("private-beta", "null", fleetErrorWindow))
	deps := []fleetDependency{
		{Kind: "mysql", Target: "private-1", Affected: []string{"private-alpha"}},
		{Kind: "mysql", Target: "private-2", Affected: []string{"private-beta"}},
		{Kind: "redis", Target: "private-cache", Affected: []string{"private-alpha", "private-beta"}},
	}
	h, err := chooseFleetHypothesis(ctx, r, deps, "off", nil)
	if err != nil || h.Kind != "redis" || h.Source != "rules" || h.Model != "" {
		t.Fatal(h, err)
	}
	preview, err := chooseFleetHypothesis(ctx, r, deps, "preview", nil)
	if err != nil || len(preview.Preview) != 2 || preview.Kind != "redis" {
		t.Fatal(preview, err)
	}
	raw, _ := json.Marshal(preview.Preview)
	if strings.Contains(string(raw), "private-") || strings.Contains(string(raw), "2026") || !strings.Contains(preview.Preview[1].Content, `"peak_affected":{"mq":0,"mysql":1,"redis":2}`) {
		t.Fatal("unexpected projection")
	}
	calls := 0
	h, err = chooseFleetHypothesis(ctx, r, deps, "ollama-cloud", func(_ context.Context, m []chatMessage) (string, *cloudUsage, string) {
		calls++
		if !slices.Equal(m, preview.Preview) {
			t.Fatal("message mismatch")
		}
		return `{"kind":"mq"}`, &cloudUsage{3, 2, 5}, ""
	})
	if err != nil || calls != 1 || h.Kind != "mq" || h.Source != "model" || h.Fallback != "" || h.Usage.Total != 5 || len(h.Preview) > 0 {
		t.Fatal(h, err)
	}
}

func TestFleetHypothesisAbstainAndFallback(t *testing.T) {
	ctx := context.Background()
	r := diagnosisFixture(t, fleetServiceInput("solo", fleetCleanWindow, fleetErrorWindow))
	quiet := diagnosisFixture(t, fleetServiceInput("solo", fleetErrorWindow, fleetCleanWindow))
	h, err := chooseFleetHypothesis(ctx, quiet, nil, "ollama-cloud", nil)
	if err != nil || h.Kind != "stop" || h.Source != "rules" || h.Verdict != "skipped" {
		t.Fatal(h, err)
	}
	for _, tc := range []struct{ reply, fail, kind, source, want string }{
		{`{"kind":"stop"}`, "", "stop", "model", ""},
		{`{"kind":"redis"}`, "", "redis", "model", ""},
		{`{"kind":"private-unknown"}`, "", "mysql", "rules", "invalid"},
		{`{"kind":"mq","kind":"stop"}`, "", "mysql", "rules", "invalid"},
		{`{"kind":"redis","cause":"private-unknown"}`, "", "mysql", "rules", "invalid"},
		{`{"Kind":"mq"}`, "", "mysql", "rules", "invalid"},
		{`{"kind":null}`, "", "mysql", "rules", "invalid"},
		{`{"kind":"mq"}{}`, "", "mysql", "rules", "invalid"},
		{"private-unknown", "timeout", "mysql", "rules", "timeout"},
	} {
		got, err := chooseFleetHypothesis(ctx, r, nil, "ollama-cloud", func(context.Context, []chatMessage) (string, *cloudUsage, string) {
			return tc.reply, &cloudUsage{10, 5, 15}, tc.fail
		})
		raw, _ := json.Marshal(got)
		if err != nil || got.Kind != tc.kind || got.Source != tc.source || got.Fallback != tc.want || got.Usage.Total != 15 || strings.Contains(string(raw), "private-unknown") {
			t.Fatal(got, err)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	_, err = chooseFleetHypothesis(ctx, r, nil, "ollama-cloud", func(context.Context, []chatMessage) (string, *cloudUsage, string) {
		cancel()
		return "", nil, "cancelled"
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err = chooseFleetHypothesis(ctx, r, nil, "ollama-cloud", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestFleetHypothesisEvidence(t *testing.T) {
	rows := []fleetEvidence{
		{Service: "a", Errors: 1_000_000_000, MySQL: 1_000_000_000, Redis: 3},
		{Service: "b", Errors: 1_000_000_000, MySQL: 1_000_000_000, Redis: 1},
		{Service: "c", Errors: 1_000_000_000, MySQL: 1_000_000_000},
	}
	for _, tc := range []struct {
		kind, verdict string
		rows          []fleetEvidence
		n             int
		matched       int64
	}{
		{"mysql", "observed", rows, 3, 3_000_000_000},
		{"redis", "observed", rows, 3, 4},
		{"mq", "no_match", rows, 3, 0},
		{"stop", "skipped", rows, 3, 0},
		{"redis", "inconclusive", rows[:1], 3, 3},
		{"mq", "inconclusive", rows[:1], 3, 0},
		{"mq", "inconclusive", nil, 0, 0},
		{"mq", "inconclusive", []fleetEvidence{rows[0], rows[0]}, 2, 0},
		{"redis", "inconclusive", []fleetEvidence{{Service: "d"}}, 1, 0},
	} {
		h := verifyFleetHypothesis(fleetHypothesis{Kind: tc.kind, Limit: "停止"}, tc.rows, tc.n)
		if h.Verdict != tc.verdict || h.Matched != tc.matched || h.Limit == "" {
			t.Fatal(h)
		}
	}
}

func TestFleetInvestigationSingleDecision(t *testing.T) {
	data, err := readExport("../../examples/fleet/windows.json", readFleet)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a := data.analyze()
	p, err := chooseFleetHypothesis(ctx, a, []fleetDependency{{Kind: "redis", Target: "unknown", Affected: []string{"orders"}}}, "preview", nil)
	if err != nil || !strings.Contains(p.Preview[1].Content, `"redis":0`) {
		t.Fatal(p, err)
	}
	for _, kind := range []string{"stop", "mysql", "mq", "redis"} {
		r := data.analyze()
		inputs := fleetInputs{topology: "../../examples/fleet/topology.json", file: "../../examples/fleet/evidence.json"}
		if kind == "stop" {
			inputs.file = "does-not-exist"
		}
		calls := 0
		err := r.investigate(ctx, inputs, "ollama-cloud", func(_ context.Context, msg []chatMessage) (string, *cloudUsage, string) {
			calls++
			if strings.Contains(msg[1].Content, "orders") || strings.Contains(msg[1].Content, "payments") {
				t.Fatal("leaked service")
			}
			return `{"kind":"` + kind + `"}`, &cloudUsage{10, 5, 15}, ""
		})
		if err != nil || calls != 1 || r.RootCause != "unknown" || r.Diagnosis.Source != "rules" {
			t.Fatal(err, calls, r)
		}
		a := r.Investigation
		if a.Hypothesis.Kind != kind || a.Hypothesis.Source != "model" || a.Hypothesis.Usage.Total != 15 {
			t.Fatal(a)
		}
		if kind == "stop" {
			if a.Status != "skipped" || len(a.Rows) != 0 {
				t.Fatal("stop ignored")
			}
			continue
		}
		if a.Status != "complete" || len(a.Alternatives) != 2 || len(a.Targets) != 1 || !slices.Equal(a.Targets[0].WithSignal, []string{"orders"}) || !slices.Equal(a.Targets[0].WithoutSignal, []string{"payments"}) {
			t.Fatal(a)
		}
	}
}
