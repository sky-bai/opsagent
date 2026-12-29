package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/sky-bai/opsagent/pkg/outcomes"
)

func TestModelProbeStoreMerge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	s := openOverlapStore(t, path)
	s.investigate = true
	add := func(ms, status int, known, failed bool) {
		t.Helper()
		if err := s.visit(outcomes.CRIRequestSample{
			At: s.end.Add(-time.Second), ID: "route", Method: "GET", Status: status,
			DurationMS: ms, BusinessKnown: known, BusinessFailed: failed,
		}); err != nil {
			t.Fatal(err)
		}
	}
	add(1500, 500, true, false)
	add(1499, 503, true, true)
	add(1800, 200, false, false)
	if err := s.Commit(nil, []byte("a")); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	s = openOverlapStore(t, path)
	defer s.db.Close()
	s.investigate = true
	add(1500, 503, true, true)
	add(1600, 499, true, false)
	for range 16 {
		add(100, 200, true, false)
	}
	if err := s.Commit([]byte("a"), []byte("b")); err != nil {
		t.Fatal(err)
	}
	row := overlapRow(t, s, 1500)
	if row.Requests != 21 || row.Errors5xx != 3 || row.BusinessFailures != 2 || row.SlowRequests != 5 {
		t.Fatalf("unexpected window totals: %+v", row)
	}
	// The absolute threshold takes precedence over the slow fraction limit.
	// Four qualifying requests exceed the retention cap of three samples.
	for kind, want := range map[string]probeResult{
		"http":     {Scope: "window", Threshold: 1500, Slow: 4, Matched: 2},
		"business": {Scope: "window", Threshold: 1500, Slow: 4, Matched: 1, Unknown: 1},
	} {
		if got := checkProbe(row, kind); got == nil || *got != want {
			t.Errorf("%s: got %+v, want %+v", kind, got, want)
		}
		if got := checkProbe(overlapRow(t, s, 0), kind); got != nil {
			t.Errorf("%s reused a different threshold: %+v", kind, got)
		}
	}
}

func TestModelProbeStorePartialCoverage(t *testing.T) {
	for _, tc := range []struct {
		name          string
		first, second bool
		threshold     int
	}{
		{"disabled", false, false, 1500},
		{"legacy", false, true, 1500},
		{"missing_delta", true, false, 1500},
		{"changed_threshold", true, true, 1200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openOverlapStore(t, filepath.Join(t.TempDir(), "history.db"))
			defer s.db.Close()
			s.investigate = tc.first
			addOverlapRequest(t, s, 1800, false, false)
			if err := s.Commit(nil, []byte("a")); err != nil {
				t.Fatal(err)
			}
			first := overlapRow(t, s, 1500)
			if got := checkProbe(first, "http"); (got != nil) != tc.first || (got != nil && got.Matched != 0) {
				t.Fatalf("missing and measured zero must differ: %+v", got)
			}
			if got := checkProbe(first, "business"); got != nil {
				t.Fatalf("entirely unknown outcomes: %+v", got)
			}
			s.investigate, s.absolute = tc.second, tc.threshold
			addOverlapRequest(t, s, 1900, true, false)
			if err := s.Commit([]byte("a"), []byte("b")); err != nil {
				t.Fatal(err)
			}
			row := overlapRow(t, s, tc.threshold)
			if row.Requests != 2 || row.httpOverlap != nil || readEvidenceSlot(t, s).Routes["route"].HTTPJoint != nil {
				t.Fatalf("partial HTTP counts survived merge: %+v", row.httpOverlap)
			}
		})
	}
}

func TestModelProbeStoreSamples(t *testing.T) {
	row := aiAlert("route").Routes[0]
	slow, fast := dependencySlowMS, dependencySlowMS-1
	row.RCA.Samples = []requestEvidence{
		{DurationMS: 1800}, {DurationMS: 1000}, {DurationMS: 999},
	}
	row.RCA.Application = []eventLink{
		{State: "matched", Errors: 2, Dependencies: &requestDependencies{
			ByKind: map[string]*dependencyObservation{
				"mysql":    {State: "elevated", MaxWaitMS: &slow},
				"redis":    {State: "within_limits", MaxMS: &fast},
				"rabbitmq": {State: "elevated", MaxMS: &slow},
			},
		}},
		{State: "missing"},
		{State: "matched", Errors: 1},
	}
	for kind, matched := range map[string]int{"application": 1, "mysql": 1, "redis": 0, "rabbitmq": 1} {
		want := probeResult{Scope: "samples", Threshold: 1000, Slow: 2, Matched: matched, Unknown: 1}
		if got := checkProbe(row, kind); got == nil || *got != want {
			t.Errorf("%s: got %+v, want %+v", kind, got, want)
		}
	}
	row.RCA.Application[0].Dependencies.ByKind["rabbitmq"] = &dependencyObservation{State: "elevated", MaxLagGrowth: &slow}
	if got := checkProbe(row, "rabbitmq"); got != nil {
		t.Fatalf("resource signal counted as a request timing: %+v", got)
	}
	row.RCA.Application = row.RCA.Application[:1]
	if got := checkProbe(row, "application"); got != nil {
		t.Fatalf("misaligned sample links: %+v", got)
	}
}

func TestModelProbeStoreInvalidCounts(t *testing.T) {
	row := aiAlert("route").Routes[0]
	for _, o := range []discoveryOverlap{
		{Slow: 0},
		{Slow: row.Requests + 1},
		{Slow: 3, SlowFailed: -1},
		{Slow: 3, SlowUnknown: -1},
		{Slow: 3, SlowFailed: 2, SlowUnknown: 2},
	} {
		o.ThresholdMS = row.Policy.overlapThreshold()
		row.Overlap = &o
		if got := checkProbe(row, "business"); got != nil {
			t.Errorf("invalid overlap %+v produced %+v", o, got)
		}
	}
}
