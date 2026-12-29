package app

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestFleetRankSampleAndStreak(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("persistent", fleetErrorWindow, fleetErrorWindow), fleetServiceInput("tiny", fleetCleanWindow, fleetCleanWindow), fleetServiceInput("wide", fleetCleanWindow, fleetCleanWindow), fleetServiceInput("denied", fleetCleanWindow, fleetCleanWindow))
	r.Outcomes = []fleetOutcomeSummary{{Service: "tiny", Requests: 1, Failed: 1}, {Service: "wide", Requests: 100, Failed: 80}, {Service: "denied", Requests: 100, Failed: 100}}
	r.Business = []fleetBusinessReview{{Service: "denied", Rejected: 100}, {Service: "wide", Faults: 80}}
	r.Traces = []fleetTraceReview{{Service: "wide", Status: "linked", RelatedServices: []string{"tiny", "tiny"}}, {Service: "tiny", Status: "incomplete", RelatedServices: []string{"wide"}}}
	if err := r.diagnose(context.Background(), "off", nil); err != nil {
		t.Fatal(err)
	}
	q := r.Ranking
	if len(q) != 4 || q[0].Service != "wide" || q[0].Related != 1 || q[0].RatePoints <= fleetRatePoints(1, 1) || q[3].Score != 0 || q[3].Rejected != 100 {
		t.Fatal(q)
	}
	for i, x := range q {
		if x.Service != r.Priorities[i].Service || x.Score != x.RatePoints+x.ReachPoints+x.DurationPoints+x.EvidencePoints || x.Score > 100 {
			t.Fatal(x)
		}
		if x.Service == "persistent" && x.DurationPoints != 9 || x.Service == "tiny" && x.Related != 0 {
			t.Fatal(x)
		}
	}
	slices.Reverse(r.Services)
	if err := r.diagnose(context.Background(), "off", nil); err != nil || !slices.Equal(q, r.Ranking) {
		t.Fatal(err, r.Ranking)
	}
}

func TestFleetRankPrivacy(t *testing.T) {
	const ex = "../../examples/fleet/"
	args := []string{"fleet", "--file", ex + "windows.json", "--requests", ex + "review.json", "--traces", ex + "traces.json", "--inventory", ex + "inventory.json", "--evidence", ex + "evidence.json", "--plan", "evidence-first", "--review", "preview"}
	var b bytes.Buffer
	if err := Run(context.Background(), args, &b); err != nil {
		t.Fatal(err)
	}
	var r fleetReport
	if err := json.Unmarshal(b.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Ranking) != 7 || r.Ranking[0].Service != "orders" || r.Ranking[0].Related != 2 || len(r.Gaps) == 0 || r.RootCause != "unknown" {
		t.Fatal(r.Ranking)
	}
	for _, m := range r.Investigation.Hypothesis.Preview {
		for _, k := range []string{"orders", "payments", "shop", "hidden", "start_ms", "business_code", "observed_peers", "secret"} {
			if strings.Contains(m.Content, k) {
				t.Fatal(k)
			}
		}
	}
	if !strings.Contains(r.Investigation.Hypothesis.Preview[1].Content, "linked_requests") {
		t.Fatal("missing anonymous trace totals")
	}
	b.Reset()
	if err := Run(context.Background(), []string{"fleet", "--file", ex + "windows.json", "--traces", ex + "traces.json"}, &b); err == nil || b.Len() != 0 {
		t.Fatal("traces without requests")
	}
}
