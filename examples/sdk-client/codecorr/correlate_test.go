package main

import (
	"slices"
	"testing"
)

func TestReplay(t *testing.T) {
	s, err := replay()
	if err != nil {
		t.Fatal(err)
	}
	if s.deployed == "" || s.head == "" || s.deployed == s.head {
		t.Fatalf("expected different commits: %s %s", s.deployed, s.head)
	}
	const path = "example.com/orders/orders.go"
	want := []frame{{"PayHandler", path, 4}, {"PayOrder", path, 8}, {"UpdateOrder", path, 12}}
	got := correlate(s)
	if got.Request == nil || *got.Request != target || got.Status != "matched" || got.Deployed != s.deployed || got.Head != s.head || !slices.Equal(got.Chain, want) || got.Next != "inspect_transaction_boundary" {
		t.Fatalf("unexpected attribution: %+v, event %+v", got, s.event)
	}
	for name, status := range map[string]string{
		"other-span": "scope_mismatch", "unstamped": "unknown_build", "dirty": "unverified_tree",
		"conflict": "revision_mismatch", "missing": "missing_source", "no-stack": "unverified_stack", "wrong-source": "unverified_stack",
	} {
		t.Run(name, func(t *testing.T) {
			changed := s
			cases[name](&changed)
			checkStop(t, changed, status)
		})
	}
}

func fixtureSample(t *testing.T) sample {
	t.Helper()
	data, err := fixture.ReadFile("testdata/v1/orders.go")
	if err != nil {
		t.Fatal(err)
	}
	const path = "example.com/orders/orders.go"
	return sample{deployed: "v1-sha", head: "v2-sha", source: data, event: observation{
		request: target, VCS: "git", Revision: "v1-sha", Modified: "false",
		Callers: []frame{{"UpdateOrder", path, 12}, {"PayOrder", path, 8}, {"PayHandler", path, 4}},
	}}
}

func checkStop(t *testing.T, s sample, status string) {
	t.Helper()
	if got := correlate(s); got.Request != nil || got.Status != status || len(got.Chain) != 0 || got.Deployed != "" || got.Next == "" || got.Next == "inspect_transaction_boundary" {
		t.Fatalf("want %s without attribution, got %+v", status, got)
	}
}

func TestEvidence(t *testing.T) {
	if got := correlate(fixtureSample(t)); got.Status != "matched" {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		name, status string
		change       func(*sample)
	}{
		{"attempt", "scope_mismatch", func(s *sample) { s.event.Attempt = 1 }},
		{"instance", "scope_mismatch", func(s *sample) { s.event.Instance = "orders-b" }},
		{"release", "scope_mismatch", func(s *sample) { s.event.Version = "v2" }},
		{"operation", "scope_mismatch", func(s *sample) { s.event.Operation = "other_write" }},
		{"manifest", "unknown_build", func(s *sample) { s.deployed = "" }},
		{"tree", "unknown_build", func(s *sample) { s.event.Modified = "" }},
		{"line", "unverified_stack", func(s *sample) { s.event.Callers[1].Line++ }},
		{"file", "unverified_stack", func(s *sample) { s.event.Callers[0].File = "other/orders.go" }},
		{"function", "unverified_stack", func(s *sample) { s.event.Callers[0].Function = "PayOrder" }},
		{"syntax", "unverified_stack", func(s *sample) { s.source = []byte("broken") }},
		{"truncated", "unverified_stack", func(s *sample) { s.event.Callers = s.event.Callers[:2] }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fixtureSample(t)
			tc.change(&s)
			checkStop(t, s, tc.status)
		})
	}
}
