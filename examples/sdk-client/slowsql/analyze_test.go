package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
)

func TestCases(t *testing.T) {
	for _, tc := range []struct {
		name, finding, next, coverage string
		wait                          int64
	}{
		{"lock", "wait_dominant", "inspect_blocking_transaction", "complete", 2900},
		{"scan", "full_scan_candidate", "check_predicate_and_indexes", "complete", 0},
		{"wide", "wide_index_candidate", "check_index_selectivity", "complete", 0},
		{"mixed", "scan_and_wait", "inspect_blocker_and_access_path", "complete", 1800},
		{"estimate", "missing_counter", "collect_rows_examined", "complete", 0},
		{"partial", "many_rows_wait_unknown", "collect_row_wait_intervals", "partial", -1},
		{"foreign", "scope_mismatch", "verify_execution_identity", "unknown", -1},
		{"tiny", "unexplained", "inspect_other_statement_waits", "complete", 0},
		{"unknown", "wait_unknown", "collect_row_wait_intervals", "unknown", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := run(tc.name, false, &buf); err != nil {
				t.Fatal(err)
			}
			var r report
			if err := json.Unmarshal(buf.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
			if r.Elapsed != 3000 || r.Finding != tc.finding || r.Next != tc.next || r.Coverage != tc.coverage {
				t.Fatal(buf.String())
			}
			if tc.wait < 0 {
				if bytes.Contains(buf.Bytes(), []byte("observed_row_wait_ms")) {
					t.Fatal(buf.String())
				}
			} else if r.KnownWait == nil || *r.KnownWait != tc.wait {
				t.Fatal(buf.String())
			}
			if tc.name == "estimate" && (r.Examined != nil || r.Estimate == nil || *r.Estimate != 800_000) {
				t.Fatal(buf.String())
			}
		})
	}
	var buf bytes.Buffer
	if err := run("lock", true, &buf); err != nil || !bytes.Contains(buf.Bytes(), []byte("possible_keys")) {
		t.Fatal(err, buf.String())
	}
	if err := run("invalid", false, &buf); err == nil {
		t.Fatal("accepted unknown case")
	}
}

func TestEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		change     func(*sample)
	}{
		{"boot", "scope_mismatch", func(s *sample) { s.Plan.For.Boot = "boot-2" }},
		{"event", "scope_mismatch", func(s *sample) { s.Waits.For.Event = "E20" }},
		{"instance", "scope_mismatch", func(s *sample) { s.Plan.For.Instance = "db-b" }},
		{"lower bound", "wait_dominant", func(s *sample) { s.Waits.Complete = false }},
		{"odd just below", "unexplained", func(s *sample) { s.Elapsed = 3001; s.Waits.Intervals = []interval{{0, 1500}} }},
		{"half", "wait_dominant", func(s *sample) { s.Waits.Intervals = []interval{{0, 1500}} }},
		{"no plan", "many_rows", func(s *sample) { s.Plan = nil; s.Waits.Intervals = nil; *s.Examined = manyRows }},
		{"no chosen key", "many_rows", func(s *sample) { s.Plan.Key = ""; s.Waits.Intervals = nil; *s.Examined = manyRows }},
		{"missing scope", "", func(s *sample) { s.Target.Thread = "" }},
		{"bad estimate", "", func(s *sample) { s.Plan.Estimate = -1 }},
		{"bad counter", "", func(s *sample) { *s.Examined = -1 }},
		{"no duration", "", func(s *sample) { s.Elapsed = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := example("lock")
			if err != nil {
				t.Fatal(err)
			}
			tc.change(&s)
			r, err := analyze(s)
			if (tc.want == "") != (err != nil) || r.Finding != tc.want {
				t.Fatalf("%+v %v", r, err)
			}
			if tc.want == "scope_mismatch" && (r.KnownWait != nil || r.Estimate != nil) {
				t.Fatal("joined foreign evidence")
			}
		})
	}
}

func TestUnion(t *testing.T) {
	input := []interval{{9, 10}, {1, 5}, {3, 4}, {1, 5}, {5, 7}, {0, 2}}
	before := slices.Clone(input)
	if got, err := unionMS(input, 10); err != nil || got != 8 || !slices.Equal(before, input) {
		t.Fatal(got, err, input)
	}
	for _, bad := range []interval{{-1, 1}, {1, 1}, {3, 2}, {2, 11}} {
		if _, err := unionMS([]interval{bad}, 10); err == nil {
			t.Fatal(bad)
		}
	}
}
