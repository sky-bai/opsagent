package app

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestTerminalLifecycle(t *testing.T) {
	for _, tc := range []struct{ scope, start, progress, ok, failed, cancel string }{
		{"device", "sent", "accepted", "receipt_success", "receipt_failure", "receipt_cancelled"},
		{"job", "queued", "running", "succeeded", "failed", "cancelled"},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			event := func(id, attempt int, at int64, state string, deadline ...int64) terminalEvent {
				e := terminalEvent{ID: id, Attempt: attempt, At: &at, State: state}
				if len(deadline) > 0 {
					e.Deadline = &deadline[0]
				}
				return e
			}
			events := []terminalEvent{
				event(64444, 1, 0, tc.start), event(64444, 1, 2, tc.progress),
				event(2, 1, 0, tc.start, 99), event(2, 1, 99, tc.progress),
				event(2, 2, 1, tc.start, 100), event(2, 2, 2, tc.progress),
				event(3, 1, 4, tc.start, 10), event(3, 1, 10, tc.ok), event(3, 1, 10, tc.ok),
				event(4, 1, 5, tc.start, 10), event(4, 1, 11, tc.failed),
				event(5, 1, 1, tc.start), event(5, 1, 5, "timeout"),
				event(5, 2, 7, tc.start), event(5, 2, 7, tc.cancel),
				event(6, 1, 1, tc.start), event(6, 1, 3, "timeout"), event(6, 1, 7, tc.ok),
				event(7, 1, 7, tc.ok), event(7, 2, 8, tc.start),
				event(8, 1, 7, tc.progress),
			}
			want := terminalLifecycle{Attempts: 11, Success: 2, Failure: 1, Cancelled: 1, Pending: 3, Overdue: 1, TimedOut: 1, Orphan: 2, Late: 2, Retries: 3, Duplicates: 1}
			for i := 0; i < 2; i++ {
				got, err := analyzeTerminalEvents(tc.scope, events, 100)
				if err != nil || got != want {
					t.Fatalf("got %+v %v want %+v", got, err, want)
				}
				data, err := json.Marshal(got)
				if err != nil || strings.Contains(string(data), "64444") || strings.Contains(string(data), "at_us") {
					t.Fatal("raw evidence leaked")
				}
				slices.Reverse(events)
			}
		})
	}
}

func TestTerminalLifecycleConflict(t *testing.T) {
	event := func(at int64, state string) terminalEvent {
		return terminalEvent{ID: 1, Attempt: 1, At: &at, State: state}
	}
	for _, events := range [][]terminalEvent{
		{event(0, "sent"), event(1, "sent")},
		{event(1, "sent"), event(0, "accepted")},
		{event(3, "sent"), event(2, "receipt_success")},
		{event(0, "sent"), event(2, "receipt_success"), event(2, "receipt_failure")},
		{event(0, "sent"), event(2, "receipt_success"), event(3, "accepted")},
		{event(0, "sent"), event(2, "receipt_success"), event(3, "timeout")},
		{event(0, "sent"), event(2, "receipt_success"), event(2, "timeout")},
	} {
		for i := 0; i < 2; i++ {
			got, err := analyzeTerminalEvents("device", events, 10)
			if err != nil || got != (terminalLifecycle{Attempts: 1, Conflict: 1}) {
				t.Fatalf("got %+v %v", got, err)
			}
			slices.Reverse(events)
		}
	}
}

func TestTerminalLifecycleBounds(t *testing.T) {
	p := func(n int64) *int64 { return &n }
	valid := terminalEvent{65535, 65535, p(9), "queued", p(15)}
	bad := func(scope string, events []terminalEvent, window int64) {
		t.Helper()
		got, err := analyzeTerminalEvents(scope, events, window)
		if err != errTerminalEvidence || got != (terminalLifecycle{}) {
			t.Fatalf("unexpected result %+v %v", got, err)
		}
	}
	for _, e := range []terminalEvent{
		{0, 1, p(0), "queued", nil}, {65536, 1, p(0), "queued", nil},
		{1, 0, p(0), "queued", nil}, {1, 65536, p(0), "queued", nil},
		{1, 1, nil, "queued", nil}, {1, 1, p(-1), "queued", nil}, {1, 1, p(10), "queued", nil},
		{1, 1, p(0), "sent", nil}, {1, 1, p(0), "receipt_success", nil},
		{1, 1, p(0), "running", p(1)}, {1, 1, p(2), "queued", p(1)},
	} {
		bad("job", []terminalEvent{valid, e}, 10)
	}
	bad("device", []terminalEvent{valid}, 10)
	bad("rpc", nil, 10)
	bad("job", nil, 0)
	bad("job", nil, 3_600_000_001)
	events := make([]terminalEvent, 2049)
	for i := range events {
		events[i] = valid
	}
	bad("job", events, 10)
	got, err := analyzeTerminalEvents("job", events[:2048], 10)
	if err != nil || got != (terminalLifecycle{Attempts: 1, Pending: 1, Retries: 1, Duplicates: 2047}) {
		t.Fatal(got, err)
	}
}

func TestTerminalJobStepStart(t *testing.T) {
	start, done := int64(0), int64(4)
	events := []terminalEvent{{ID: 1, Attempt: 1, State: "started", At: &start}, {ID: 1, Attempt: 1, State: "succeeded", At: &done}}
	got, err := analyzeTerminalEvents("job", events, 10)
	if err != nil || got != (terminalLifecycle{Attempts: 1, Success: 1}) {
		t.Fatal(got, err)
	}
	if _, err := analyzeTerminalEvents("device", events, 10); err == nil {
		t.Fatal("a job start is not a command")
	}
}
