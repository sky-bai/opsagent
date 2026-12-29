package app

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/sky-bai/opsagent/pkg/outcomes"
)

// Identical marginals, distinct request-level intersections. Use the
// discovery accumulator rather than handing the answer to the probe.
func probeFixture(t *testing.T, together bool) *discoveryReport {
	t.Helper()
	offset := 10
	if together {
		offset = 0
	}
	return modelProbeWindow(t, offset, 10, 0, 0)
}

// Two competing checks. The minority signal occurs outside the slow set.
func competingWindow(t *testing.T, dominantHTTP bool) *discoveryReport {
	t.Helper()
	if dominantHTTP {
		return modelProbeWindow(t, 0, 10, 10, 1)
	}
	return modelProbeWindow(t, 10, 1, 0, 10)
}

func modelProbeWindow(t *testing.T, httpStart, httpN, businessStart, businessN int) *discoveryReport {
	t.Helper()
	end := time.Unix(1800000000, 0).UTC()
	s := discoveryStore{end: end, width: time.Minute, rca: true, investigate: true, absolute: 1000}
	if businessN > 0 {
		s.rules.business = &outcomes.BusinessRule{Field: "code", SuccessCodes: []int{0}}
	}
	const id = "fixture-route"
	for i := 0; i < 100; i++ {
		r := outcomes.CRIRequestSample{At: end.Add(-time.Second), ID: id, Method: "GET", DurationMS: 80, Status: 200}
		if i < 10 {
			r.DurationMS = 1800
		}
		r.BusinessKnown = businessN > 0
		r.BusinessFailed = i >= businessStart && i < businessStart+businessN
		if i >= httpStart && i < httpStart+httpN {
			r.Status = 503
		}
		if err := s.visit(r); err != nil {
			t.Fatal(err)
		}
	}
	h := s.delta[end.Add(-time.Minute).Unix()].Routes[id]
	p := s.rules.resolve(id, 20, s.absolute)
	row := classifyDiscovery(h.sample(), nil, nil, p.MinRequests, p.APIP95MS)
	row.ID = id
	row.addEvidence(h, p)
	row.RCA = diagnoseDiscovery(row, h.Samples)
	return &discoveryReport{State: "ready", AlertCount: 1, Routes: []discoveryRow{row}, Open: map[string]int{id: 0}}
}

// Make the more frequent anomaly occur entirely outside the slow set.
// A count-only planner needs another check to find the overlap.
func competingRounds(t *testing.T, httpOverlap bool) *discoveryReport {
	t.Helper()
	if httpOverlap {
		return modelProbeWindow(t, 0, 8, 10, 20)
	}
	return modelProbeWindow(t, 10, 20, 0, 8)
}

// Explicit opt-in only. Two fixtures, up to four calls in standard mode
// or six in the separate multi-check experiment.
func TestModelProbeLive(t *testing.T) {
	fixture := probeFixture
	checks := 1
	switch os.Getenv("OPSAGENT_LIVE_PROBE") {
	case "ollama-cloud-max":
	case "ollama-cloud-max-competing":
		fixture = competingWindow
	case "ollama-cloud-max-rounds":
		fixture = competingRounds
		checks = 2
	default:
		t.Skip("paid synthetic probe disabled")
	}
	if !validRankKey(os.Getenv(ollamaCloud.keyEnv)) {
		t.Fatal("missing cloud credential")
	}
	for _, httpOverlap := range []bool{false, true} {
		m := &monitor{cfg: monitorConfig{ai: true, aiInvestigate: true, aiProvider: ollamaCloud.command, thinking: "max", maxOutput: 8192, budget: checks + 1, aiMaxChecks: checks, incidentReport: checks > 1, service: "fixture", stream: streamConfig{discover: true, rca: true}}}
		d := fixture(t, httpOverlap)
		e, err := m.discoveryTransition(context.Background(), time.Now(), d, incident{})
		if err != nil || e.AIProbe == nil || e.AIBudget == nil {
			t.Fatal("fixture did not reach planner")
		}
		p, b := e.AIProbe, e.AIBudget
		direction := ""
		if review := d.Routes[0].RCA.Review; review != nil {
			direction = review.Primary
		}
		t.Logf("PROBE together=%t model=%s tool=%s check=%+v next=%s status=%s stop=%s reason=%s validation=%s requests=%d unknown=%d input=%d output=%d total=%d", httpOverlap, e.AIModel, p.Tool, p.Check, direction, e.AIStatus, p.Stop, e.AIReason, e.AIValidation, b.Attempts, b.UnknownRequests, b.PromptTokens, b.CompletionTokens, b.TotalTokens)
		if checks > 1 {
			if e.Report == nil || e.Report.RootCause != "unknown" {
				t.Fatal("missing bounded report")
			}
			for _, s := range p.Additional {
				t.Logf("PROBE together=%t additional=%s result=%+v", httpOverlap, s.Tool, s.Check)
			}
		}
		if b.Attempts < 1 || b.Attempts > checks+1 || e.AIStatus != "selected" && p.Stop != "model_stop" && p.Stop != "model_abstained" {
			t.Error("no valid cloud decision")
		}
	}
}
