package app

import (
	"reflect"
	"testing"
)

func TestFleetConfidenceEvidenceAndCounterexamples(t *testing.T) {
	base := fleetRequestCheck{Service: "svc", Kind: "redis", Failed: 3, Successful: 3, FailedMatched: 3, Errors: 3}
	for _, tc := range []struct {
		name, want string
		counter    bool
		mutate     func(*fleetRequestCheck, *fleetBusinessReview)
	}{
		{"consistent", "strong", false, func(c *fleetRequestCheck, b *fleetBusinessReview) {}},
		{"small", "moderate", false, func(c *fleetRequestCheck, b *fleetBusinessReview) { c.Successful = 1 }},
		{"gap", "moderate", false, func(c *fleetRequestCheck, b *fleetBusinessReview) { c.PrecisionLimitedInside = 1 }},
		{"mixed signals", "moderate", false, func(c *fleetRequestCheck, b *fleetBusinessReview) { c.Slow = 2; c.Errors = 1 }},
		{"partial", "moderate", true, func(c *fleetRequestCheck, b *fleetBusinessReview) { c.Failed = 30 }},
		{"mixed controls", "moderate", true, func(c *fleetRequestCheck, b *fleetBusinessReview) { c.SuccessfulMatched = 1 }},
		{"equal rates", "weak", true, func(c *fleetRequestCheck, b *fleetBusinessReview) { c.SuccessfulMatched = 3 }},
		{"no controls", "weak", false, func(c *fleetRequestCheck, b *fleetBusinessReview) { c.Successful = 0 }},
		{"rejection", "weak", true, func(c *fleetRequestCheck, b *fleetBusinessReview) { b.Rejected = 1 }},
		{"unknown class", "moderate", false, func(c *fleetRequestCheck, b *fleetBusinessReview) { b.Unclassified = 1 }},
		{"slow only", "weak", false, func(c *fleetRequestCheck, b *fleetBusinessReview) { c.Slow = 3; c.Errors = 0 }},
		{"keyword", "insufficient", false, func(c *fleetRequestCheck, b *fleetBusinessReview) { c.Keywords = 50; c.Errors = 0; c.FailedMatched = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := diagnosisFixture(t, fleetServiceInput("svc", fleetCleanWindow, fleetErrorWindow))
			c, b := base, fleetBusinessReview{Service: "svc"}
			tc.mutate(&c, &b)
			r.RequestChecks = []fleetRequestCheck{c}
			r.Business = []fleetBusinessReview{b}
			got := assessFleet(r)
			if len(got) != 1 || got[0].Level != tc.want || (len(got[0].Counter) > 0) != tc.counter || len(got[0].Missing) == 0 {
				t.Fatal(got)
			}
			r.Investigation = &fleetInvestigation{Hypothesis: fleetHypothesis{Source: "model", Kind: "redis", Verdict: "observed"}}
			r.Priorities = nil
			if !reflect.DeepEqual(got, assessFleet(r)) || r.RootCause != "unknown" {
				t.Fatal("grade must be independent of ranking and model")
			}
		})
	}
}

func TestFleetConfidenceNoRequests(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("svc", fleetCleanWindow, fleetErrorWindow))
	r.Investigation = &fleetInvestigation{Rows: []fleetEvidence{{Service: "svc", Errors: r.Services[0].latestErrors(), Redis: 1}}}
	a := assessFleet(r)
	if len(a) != 1 || a[0].Kind != "redis" || a[0].Level != "insufficient" {
		t.Fatal(a)
	}
	r.Investigation.Rows[0].Errors++
	if a = assessFleet(r); len(a) != 1 || a[0].Kind != "application" || a[0].Level != "insufficient" {
		t.Fatal(a)
	}
}
