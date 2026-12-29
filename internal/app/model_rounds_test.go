package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	roundBusiness  = `{"primary":"check_business","evidence":"business_failures","counter":"","incident_id":"","alternative":"stop"}`
	roundMySQL     = `{"primary":"check_mysql","evidence":"mysql_slow_samples","counter":"","incident_id":"","alternative":"stop"}`
	selectBusiness = `{"primary":"business","evidence":"checked_business_matched","counter":"","incident_id":"","alternative":"latency"}`
	selectMySQL    = `{"primary":"mysql","evidence":"checked_mysql_matched","counter":"mysql_window_disagreement","incident_id":"","alternative":"latency"}`
)

// The first two checks cover the full window. Only the slowest retained
// request has a linked dependency, with a conflicting resource observation.
func roundFixture(t *testing.T) *discoveryReport {
	t.Helper()
	d := competingWindow(t, false)
	r := d.Routes[0].RCA
	r.Application = make([]eventLink, len(r.Samples))
	r.Application[0] = aiAlert("private-route").Routes[0].RCA.Application[0]
	return d
}

func runProbeRounds(t *testing.T, d *discoveryReport, checks, budget int, replies ...string) (incident, []rcaInput) {
	t.Helper()
	m := aiMonitor(t)
	m.cfg.aiInvestigate, m.cfg.aiMaxChecks, m.cfg.budget = true, checks, budget
	var inputs []rcaInput
	m.transport = cloudTransport(func(req *http.Request) (*http.Response, error) {
		n := len(inputs)
		if n >= len(replies) {
			t.Fatal("unexpected model request", n+1)
		}
		var body struct{ Input string }
		var in rcaInput
		if json.NewDecoder(req.Body).Decode(&body) != nil || json.Unmarshal([]byte(body.Input), &in) != nil {
			t.Fatal("cannot decode request")
		}
		for _, forbidden := range []string{"private-", "fixture-route", "1281", "slow_failed", "incident_ids", "verify", lessonFakeKey} {
			if strings.Contains(body.Input, forbidden) {
				t.Fatal("unexpected model input", forbidden)
			}
		}
		inputs = append(inputs, in)
		if replies[n] == "timeout" {
			return nil, context.DeadlineExceeded
		}
		// Make each usage distinct to detect double counting and swapped slots.
		answer := responsesFixture(replies[n])
		answer = strings.Replace(answer, `"input_tokens":55`, fmt.Sprintf(`"input_tokens":%d`, 55+n), 1)
		answer = strings.Replace(answer, `"total_tokens":77`, fmt.Sprintf(`"total_tokens":%d`, 77+n), 1)
		return cloudResponse(200, answer), nil
	})
	e, err := m.discoveryTransition(context.Background(), time.Now(), d, incident{})
	n := len(inputs)
	if err != nil || n != len(replies) || e.Status != "alert" || e.AIRepair != nil || e.AIProbe == nil ||
		e.AIAttempts == nil || *e.AIAttempts != n || e.AIBudget == nil || e.AIBudget.Attempts != n || e.AIBudget.InFlight != 0 || d.Routes[0].RCA.RootCause != "unknown" {
		t.Fatalf("calls=%d status=%s reason=%s validation=%s budget=%+v error=%v", n, e.AIStatus, e.AIReason, e.AIValidation, e.AIBudget, err)
	}
	p := e.AIProbe
	if p.Tool != "http" || p.Check == nil || p.Check.Slow != 10 || p.Check.Matched != 0 || p.FirstUsage == nil || p.FirstUsage.Total != 77 || len(p.IntermediateUsage) != n-2 {
		t.Fatalf("unexpected first check or usage %+v", p)
	}
	for i, u := range p.IntermediateUsage {
		if u == nil || u.Total != 78+i {
			t.Fatal("intermediate usage", i, u)
		}
	}
	known := n
	if replies[n-1] == "timeout" {
		known--
		if e.Usage != nil {
			t.Fatal("stale final usage")
		}
	} else if e.Usage == nil || e.Usage.Total != 76+n {
		t.Fatal("last usage", e.Usage)
	}
	if e.AIBudget.UnknownRequests != n-known || e.AIBudget.TotalTokens != 77*known+known*(known-1)/2 {
		t.Fatal(e.AIBudget)
	}
	return e, inputs
}

func TestModelRoundsEvidence(t *testing.T) {
	for _, final := range []string{selectMySQL, selectBusiness} {
		e, inputs := runProbeRounds(t, roundFixture(t), 3, 4, planHTTP, roundBusiness, roundMySQL, final)
		p := e.AIProbe
		if e.AIStatus != "selected" || p.Stop != "hypothesis_selected" || len(p.Additional) != 2 {
			t.Fatal(e.AIStatus, p)
		}
		b, m := p.Additional[0], p.Additional[1]
		if b.Tool != "business" || b.Evidence != "business_failures" || b.Check == nil || b.Check.Scope != "window" || b.Check.Matched != 10 ||
			m.Tool != "mysql" || m.Check == nil || m.Check.Scope != "samples" || m.Check.Matched != 1 {
			t.Fatal(b, m)
		}
		for i, in := range inputs {
			var ids []string
			for _, c := range in.Candidates {
				ids = append(ids, c.ID)
			}
			if i > 0 && (slices.Contains(ids, "http") || slices.Contains(ids, "check_http") || in.Facts["checked_http_matched"] != "0") {
				t.Fatal("HTTP resurfaced", i, ids)
			}
			if i > 0 && slices.Contains(ids, "check_business") != (i == 1) || i > 0 && slices.Contains(ids, "check_mysql") != (i < 3) {
				t.Fatal("unexpected remaining checks", i, ids)
			}
			if i < 2 && in.Facts["checked_business_matched"] != "" || i < 3 && in.Facts["checked_mysql_matched"] != "" {
				t.Fatal("future evidence", i)
			}
		}
		last := inputs[3].Facts
		if last["checked_business_matched"] != "10" || last["checked_business_samples_only"] != "0" || last["checked_mysql_samples_only"] != "1" || last["checked_mysql_matched"] != "1" ||
			last["mysql_window_disagreement"] != "1" {
			t.Fatal(last)
		}
		r := e.Discovery.Routes[0].RCA.Review
		var want rcaChoice
		if json.Unmarshal([]byte(final), &want) != nil || r == nil || r.Primary != want.Primary || r.Evidence != want.Evidence || r.Counter != want.Counter || r.NextCheck == "" {
			t.Fatal(r)
		}
	}
}

func TestModelRoundsBoundaries(t *testing.T) {
	stop := strings.Replace(stopHTTP, `"http"`, `"latency"`, 1)
	repeat := strings.Replace(planHTTP, `"http"`, `"check_http"`, 1)
	unchecked := strings.Replace(roundBusiness, "check_business", "business", 1)
	for _, tc := range []struct {
		name                       string
		checks, budget, additional int
		replies                    []string
		status, stop               string
	}{
		{"two checks", 2, 4, 1, []string{planHTTP, roundBusiness, selectBusiness}, "selected", "hypothesis_selected"},
		{"early stop", 3, 4, 0, []string{planHTTP, stop}, "skipped", "model_abstained"},
		{"stop after two", 3, 4, 1, []string{planHTTP, roundBusiness, stop}, "skipped", "model_abstained"},
		{"first check repeated", 3, 4, 0, []string{planHTTP, repeat}, "fallback", "reassessment_unavailable"},
		{"second check repeated", 3, 4, 1, []string{planHTTP, roundBusiness, roundBusiness}, "fallback", "reassessment_unavailable"},
		{"not checked", 3, 4, 0, []string{planHTTP, unchecked}, "fallback", "reassessment_unavailable"},
		{"outside catalog", 3, 4, 0, []string{planHTTP, strings.Replace(roundBusiness, "check_business", "private-command", 1)}, "fallback", "reassessment_unavailable"},
		{"wrong evidence", 3, 4, 1, []string{planHTTP, roundBusiness, strings.Replace(selectBusiness, "checked_business_matched", "checked_http_matched", 1)}, "fallback", "reassessment_unavailable"},
		{"missing counter", 3, 5, 2, []string{planHTTP, roundBusiness, roundMySQL, strings.Replace(selectMySQL, "mysql_window_disagreement", "", 1)}, "fallback", "reassessment_unavailable"},
		{"check limit", 2, 4, 1, []string{planHTTP, roundBusiness, roundMySQL}, "fallback", "reassessment_unavailable"},
		{"budget", 3, 2, 1, []string{planHTTP, roundBusiness}, "budget", "reassessment_unavailable"},
		{"timeout", 3, 4, 1, []string{planHTTP, roundBusiness, "timeout"}, "fallback", "reassessment_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := runProbeRounds(t, roundFixture(t), tc.checks, tc.budget, tc.replies...)
			p := e.AIProbe
			if e.AIStatus != tc.status || p.Stop != tc.stop || len(p.Additional) != tc.additional || (e.Discovery.Routes[0].RCA.Review != nil) != (tc.status == "selected") {
				t.Fatal(e.AIStatus, e.AIReason, p)
			}
			if tc.additional > 0 && (p.Additional[0].Check == nil || p.Additional[0].Check.Matched != 10) {
				t.Fatal("lost prior evidence")
			}
			raw, _ := json.Marshal(e)
			if strings.Contains(string(raw), "private-command") {
				t.Fatal("unknown tool persisted")
			}
		})
	}
}

func TestModelRoundsInconclusive(t *testing.T) {
	d := roundFixture(t)
	// An unavailable cross-section must not be promoted to a measured zero.
	d.Routes[0].Overlap.ThresholdMS++
	e, _ := runProbeRounds(t, d, 3, 4, planHTTP, roundBusiness)
	p := e.AIProbe
	if e.AIStatus != "skipped" || p.Stop != "insufficient_overlap" || len(p.Additional) != 1 || p.Additional[0].Tool != "business" || p.Additional[0].Check != nil || d.Routes[0].RCA.Review != nil {
		t.Fatal(e.AIStatus, p)
	}
}

func TestModelRoundsUnknownUsage(t *testing.T) {
	m := aiMonitor(t)
	m.cfg.aiInvestigate, m.cfg.aiMaxChecks, m.cfg.budget = true, 3, 4
	replies := []string{planHTTP, roundBusiness, roundMySQL, selectBusiness}
	m.transport = cloudTransport(func(*http.Request) (*http.Response, error) {
		if len(replies) == 0 {
			t.Fatal("unexpected model request")
		}
		answer := responsesFixture(replies[0])
		if len(replies) == 3 {
			answer = strings.Replace(answer, `"total_tokens":77`, `"total_tokens":0`, 1)
		}
		replies = replies[1:]
		return cloudResponse(200, answer), nil
	})
	e, err := m.discoveryTransition(context.Background(), time.Now(), roundFixture(t), incident{})
	if err != nil || e.AIStatus != "selected" || len(replies) != 0 || e.AIBudget.TotalTokens != 3*77 || e.AIBudget.UnknownRequests != 1 {
		t.Fatal(err, e.AIStatus, e.AIBudget)
	}
	// The cost reader needs the unknown slot to survive JSON serialization.
	raw, err := json.Marshal(e)
	var wire struct {
		Probe struct {
			Usage []*cloudUsage `json:"intermediate_usage"`
		} `json:"ai_probe"`
	}
	if err != nil || json.Unmarshal(raw, &wire) != nil || len(wire.Probe.Usage) != 2 || wire.Probe.Usage[0] != nil || wire.Probe.Usage[1] == nil || wire.Probe.Usage[1].Total != 77 {
		t.Fatal("lost or reordered intermediate usage")
	}
}
