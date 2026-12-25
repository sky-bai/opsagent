package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestScenarios(t *testing.T) {
	for _, tc := range []struct {
		name, next                     string
		limit, waits, locks, txs, kept int
	}{
		{"full", "observe_next_window", 2, 0, 0, 0, 0},
		{"burst", "compare_arrivals_and_hold_times", 2, 4, 0, 0, 0},
		{"tx", "inspect_transaction_lifetime", 2, 4, 0, 2, 0},
		{"retained", "audit_connection_ownership", 2, 4, 0, 0, 2},
		{"lock", "inspect_blocking_sessions", 2, 4, 2, 0, 0},
		{"wide", "inspect_blocking_sessions", 6, 0, 6, 0, 0},
		{"unknown", "collect_missing_lock_evidence", 2, 4, -1, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := experiment(context.Background(), tc.name, 5*time.Millisecond)
			if err != nil {
				t.Fatal(err)
			}
			at, after, e := r.Pressure, r.Settled, r.Observed
			if at.Limit != tc.limit || at.InUse != tc.limit || at.Idle != 0 || at.Waits != int64(tc.waits) || at.WaitUS != 0 {
				t.Fatalf("unstable pressure sample: %+v", at)
			}
			if after.InUse != tc.kept || after.Waits != at.Waits || (after.WaitUS > 0) != (tc.waits > 0) || r.AfterCleanup != 0 {
				t.Fatalf("wrong final state: %+v", r)
			}
			if r.Next != tc.next || e.Transactions != int64(tc.txs) || e.ReturnedWithConn != tc.kept {
				t.Fatalf("unexpected evidence or check: %+v", r)
			}
			if tc.locks < 0 {
				if e.LockWaiters != nil {
					t.Fatal("missing lock evidence became a measurement")
				}
			} else if e.LockWaiters == nil || *e.LockWaiters != int64(tc.locks) {
				t.Fatal("wrong lock evidence")
			}
			if tc.kept > 0 {
				if r.Canceled != 4 || r.ProbeWorkUS != nil {
					t.Fatal("borrowers reached the driver")
				}
			} else if r.Canceled != 0 || r.ProbeWorkUS == nil {
				t.Fatal("unexpected cancellation")
			}
			if r.ProbeAcquireUS == nil || r.ElapsedUS <= 0 {
				t.Fatal("missing timings")
			}
			buf, err := json.Marshal(r)
			if err != nil || strings.Contains(string(buf), "SELECT") || strings.Contains(string(buf), "password") {
				t.Fatal("unexpected report")
			}
		})
	}
}

func TestSamePoolDifferentEvidence(t *testing.T) {
	at := snapshot{Limit: 2, InUse: 2, Waits: 4}
	after := snapshot{Limit: 2, Idle: 2, Waits: 4, WaitUS: 200000}
	for _, tc := range []struct {
		locks int64
		want  string
	}{
		{-1, "collect_missing_lock_evidence"}, {0, "compare_arrivals_and_hold_times"}, {2, "inspect_blocking_sessions"},
	} {
		e := evidence{}
		if tc.locks >= 0 {
			e.LockWaiters = &tc.locks
		}
		if got := nextCheck(at, after, e); got != tc.want {
			t.Fatal(got)
		}
	}
}

func TestCounterBoundaries(t *testing.T) {
	base := sql.DBStats{MaxOpenConnections: 2, WaitCount: 15000, WaitDuration: 5 * time.Minute}
	now := base
	now.InUse = 2
	at := sample(base, now)
	if at.Waits != 0 || at.WaitUS != 0 || nextCheck(at, at, evidence{}) != "observe_next_window" {
		t.Fatal(at)
	}
	for _, change := range []func(*sql.DBStats){
		func(s *sql.DBStats) { s.WaitCount = 1 },
		func(s *sql.DBStats) { s.WaitDuration = 0 },
		func(s *sql.DBStats) { s.MaxOpenConnections = 6 },
	} {
		end := now
		change(&end)
		if nextCheck(at, sample(base, end), evidence{}) != "resample_same_pool" {
			t.Fatal(end)
		}
	}
}

func TestCancellationAndInvalidCase(t *testing.T) {
	if _, err := experiment(context.Background(), "bad", 0); err == nil {
		t.Fatal("invalid case accepted")
	}
	for _, name := range cases {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		_, err := experiment(ctx, name, time.Second)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(name, err)
		}
	}
}
