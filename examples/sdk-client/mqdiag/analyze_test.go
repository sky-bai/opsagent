package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
)

func TestCases(t *testing.T) {
	for _, tc := range []struct{ name, state, signal, next string }{
		{"burst", "growing", "arrivals_up", "compare_producer_traffic"},
		{"slow", "growing", "successes_down", "inspect_handler_latency"},
		{"retry", "growing", "retries_and_failures", "group_errors_by_message_alias"},
		{"mysql", "growing", "dependency_heavy_sample", "inspect_database_timing"},
		{"redis", "growing", "dependency_heavy_sample", "inspect_redis_client"},
		{"http", "growing", "dependency_heavy_sample", "inspect_upstream_latency"},
		{"offline", "growing", "no_active_workers", "verify_consumer_membership"},
		{"recovery", "shrinking", "observe_trend", "compare_next_window"},
		{"empty", "empty", "observe_trend", "compare_next_window"},
		{"flat", "flat", "observe_trend", "compare_next_window"},
		{"skew", "shrinking", "partition_growth", "inspect_partition_assignment"},
		{"dlq", "shrinking", "dead_letters", "inspect_failed_items"},
		{"gap", "unverified", "balance_mismatch", "reconcile_backlog_boundary"},
		{"other", "unverified", "scope_mismatch", "align_group_and_windows"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := example(tc.name)
			if err != nil {
				t.Fatal(err)
			}
			r, err := analyze(s)
			if err != nil || r.State != tc.state || !slices.Contains(r.Findings, finding{tc.signal, tc.next}) {
				t.Fatalf("%+v %v", r, err)
			}
			var buf bytes.Buffer
			if err := run(tc.name, false, &buf); err != nil || !json.Valid(buf.Bytes()) {
				t.Fatal(err)
			}
			if r.State == "unverified" {
				if r.metrics != nil || bytes.Contains(buf.Bytes(), []byte("closing")) {
					t.Fatal(buf.String())
				}
				return
			}
			if tc.name == "recovery" {
				if r.ETA == nil || *r.ETA != 151 {
					t.Fatal(buf.String())
				}
			} else if r.ETA != nil {
				t.Fatal(buf.String())
			}
			switch tc.name {
			case "empty":
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(buf.Bytes(), &fields); err != nil {
					t.Fatal(err)
				}
				if _, hasETA := fields["drain_seconds"]; hasETA || string(fields["state"]) != `"empty"` ||
					string(fields["closing"]) != "0" || string(fields["backlog_delta"]) != "-90050" {
					t.Fatal(buf.String())
				}
			case "burst", "slow":
				if r.Delta != 90000 || r.In != 500 || r.Out != 200 || r.AttemptRate != nil {
					t.Fatal(buf.String())
				}
			case "retry":
				if r.AttemptRate == nil || *r.AttemptRate != 600 || r.Out != 200 || r.Delta != 90000 {
					t.Fatal(buf.String())
				}
			case "skew":
				if !slices.Equal(r.Growing, []string{"P1"}) {
					t.Fatal(buf.String())
				}
			}
		})
	}
	var buf bytes.Buffer
	if err := run("burst", true, &buf); err != nil || !bytes.Contains(buf.Bytes(), []byte("before")) {
		t.Fatal(err)
	}
	if err := run("bad", false, &buf); err == nil {
		t.Fatal("accepted unknown example")
	}
}

func TestBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		change     func(*sample)
	}{
		{"wrong period", "scope_mismatch", func(s *sample) { s.Now.End++ }},
		{"gap", "scope_mismatch", func(s *sample) { s.Now.Start++; s.Now.End++ }},
		{"old balance", "balance_mismatch", func(s *sample) { s.Before.Opening++ }},
		{"missing partition", "partition_mismatch", func(s *sample) { s.Partitions = s.Partitions[:1] }},
		{"duplicate partition", "partition_mismatch", func(s *sample) { s.Partitions[1].ID = "P0" }},
		{"negative", "", func(s *sample) { s.Now.Dead = -1 }},
		{"too long", "", func(s *sample) { s.Now.End = 100000 }},
		{"too many retries", "", func(s *sample) { s.Now.Attempts.Retries = s.Now.Success + 1 }},
		{"bad trace", "", func(s *sample) { s.Trace = &trace{"mysql", 20, 21} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := example("skew")
			tc.change(&s)
			r, err := analyze(s)
			if tc.want == "" {
				if err == nil {
					t.Fatal("bad observation accepted")
				}
				return
			}
			if err != nil || r.metrics != nil || r.State != "unverified" || r.Findings[0].Signal != tc.want {
				t.Fatal(r, err)
			}
		})
	}
}

func TestExactDrain(t *testing.T) {
	s, _ := example("recovery")
	s.Now.Success = 150001
	s.Now.Closing = 90049
	r, err := analyze(s)
	if err != nil || r.ETA == nil || *r.ETA != 90049*300 {
		t.Fatal(r, err)
	}
	s.Now.Success = 240050
	s.Now.Closing = 0
	r, err = analyze(s)
	if err != nil || r.State != "empty" || r.ETA != nil {
		t.Fatal(r, err)
	}
}
