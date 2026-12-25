package main

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"testing"
)

func TestFixtures(t *testing.T) {
	for name, want := range map[string][]string{
		"alert":   {"near_cap", "rtt_up", "probe_loss"},
		"limited": {"near_cap", "limit_drops_observed", "download_heavy"},
		"burst":   {"limit_drops_observed"},
		"unknown": {"limit_unknown"},
		"dial":    {"dial_errors"},
		"other":   {"scope_mismatch"},
		"reset":   {"counter_reset"},
		"acquire": {"acquire_heavy"},
		"wait":    {"first_byte_wait"},
		"read":    {"response_read"},
		"reused":  {"acquire_heavy"},
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := run(name, false, &buf); err != nil {
				t.Fatal(err)
			}
			var r report
			if err := json.Unmarshal(buf.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, f := range r.Findings {
				if f.Next == "" {
					t.Fatal("missing next check")
				}
				got = append(got, f.Signal)
			}
			if !slices.Equal(got, want) {
				t.Fatal(buf.String())
			}
			switch name {
			case "other", "reset":
				if r.Mbps != nil || r.Util != nil || r.Loss != nil || r.DialFailure != nil {
					t.Fatal("unverified evidence used")
				}
			case "unknown":
				if r.Util != nil || r.Mbps == nil || *r.Mbps != 975 {
					t.Fatal(buf.String())
				}
			case "alert":
				if r.Util == nil || *r.Util != 97.5 || r.Loss == nil || *r.Loss != 3 || r.DropPPS != nil || r.DialFailure != nil {
					t.Fatal(buf.String())
				}
			case "limited":
				if r.DownloadShare == nil || *r.DownloadShare != 80 || r.DropPPS == nil || *r.DropPPS != 45 {
					t.Fatal(buf.String())
				}
			case "dial":
				if r.DialFailure == nil || *r.DialFailure != 6 || r.Loss == nil || *r.Loss != 0 {
					t.Fatal(buf.String())
				}
			case "burst":
				if r.Util == nil || *r.Util != 10 {
					t.Fatal(buf.String())
				}
			default:
				p := r.Phases
				if p == nil || p.Acquire+p.Write+p.Wait+p.Read != 300000 {
					t.Fatal(buf.String())
				}
				if name == "reused" && (!p.Reused || r.Findings[0].Next != "inspect_client_pool_and_scheduling") {
					t.Fatal(buf.String())
				}
			}
		})
	}
	var buf bytes.Buffer
	if err := run("alert", true, &buf); err != nil || !bytes.Contains(buf.Bytes(), []byte("tx_bytes_end")) {
		t.Fatal(err)
	}
	if err := run("bad", false, &buf); err == nil {
		t.Fatal("unknown fixture accepted")
	}
}

func TestBoundaries(t *testing.T) {
	for _, change := range []func(*sample){
		func(s *sample) { s.Link.Scope.Seconds = 0; s.Path = nil },
		func(s *sample) { s.Link.Before = -1 },
		func(s *sample) { s.Link.DropPPS = number(-1) },
		func(s *sample) { s.Link.DownloadBytes = number(s.Link.After) },
		func(s *sample) { s.Path.Errors = 1 },
		func(s *sample) { s.Path.Lost = 101 },
		func(s *sample) { s.Call = &timeline{10, 20, 15, 30, false} },
	} {
		s, _ := example("alert")
		change(&s)
		if _, err := analyze(s); err == nil {
			t.Fatal("invalid evidence accepted")
		}
	}
	s, _ := example("alert")
	s.Path.For.Start++
	if r, _ := analyze(s); r.Mbps != nil || r.Findings[0].Signal != "scope_mismatch" {
		t.Fatal(r)
	}
	s.Path = nil
	s.Link.After = s.Link.Before
	s.Link.DownloadBytes = number(0)
	s.Link.DropPPS = number(0)
	r, err := analyze(s)
	if err != nil || r.DownloadShare != nil || *r.Util != 0 || *r.DropPPS != 0 {
		t.Fatal(r, err)
	}
	s.Link.After = math.MaxInt64
	r, err = analyze(s)
	if err != nil || *r.Mbps <= 0 {
		t.Fatal(r, err)
	}
}

func TestLoopback(t *testing.T) {
	var buf bytes.Buffer
	if err := run("loopback", false, &buf); err != nil {
		t.Fatal(err)
	}
	var results map[string]report
	if err := json.Unmarshal(buf.Bytes(), &results); err != nil {
		t.Fatal(err)
	}
	// Check injection and connection reuse, not machine-specific upper bounds.
	a, b := results["before_headers"].Phases, results["after_headers"].Phases
	if a == nil || b == nil || a.Reused || !b.Reused || a.Wait < 40_000 || b.Wait+b.Read < 40_000 {
		t.Fatal(buf.String())
	}
}
