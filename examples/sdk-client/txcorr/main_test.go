package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestWaitPairExistsInChain(t *testing.T) {
	c, _ := example("matched")
	f, err := os.Open("../lockwait/testdata/chain.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row[0] == c.target.waiter && row[1] == c.target.blocker {
			return
		}
	}
	t.Fatal("target missing from the chain fixture")
}

func TestCases(t *testing.T) {
	for _, tc := range []struct{ name, status, next string }{
		{"matched", "matched", "inspect_transaction_boundary"},
		{"idle", "matched", "inspect_transaction_boundary"},
		{"expired", "event_unavailable", "check_event_history"},
		{"untagged", "missing_link", "check_instrumentation"},
		{"ambiguous", "ambiguous_link", "verify_operation_tag"},
		{"reused", "request_conflict", "verify_application_event"},
		{"restarted", "event_unavailable", "check_event_history"},
		{"mismatch", "session_conflict", "resample_threads"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := run(tc.name, &out); err != nil {
				t.Fatal(err)
			}
			var got report
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Status != tc.status || got.Next != tc.next || got.Waiter != "T102" || got.Blocker != "T101" {
				t.Fatal(out.String())
			}
			for _, private := range []string{"op-", "db-a", "boot-", "other_write", "previous_read", "R3", "R5"} {
				if strings.Contains(out.String(), private) {
					t.Fatal("unexpected source field", private)
				}
			}
			if tc.status != "matched" {
				if got.Request != nil || strings.Contains(out.String(), "/orders") {
					t.Fatal("unverified attribution")
				}
				return
			}
			if got.Request == nil || *got.Request != (request{"R8", "S7", 2, "POST /orders/{id}/pay"}) ||
				got.Connection != "C17" || got.Thread != "H42" || got.Event != "E71" || got.Operation != "order_update" {
				t.Fatal(out.String())
			}
			if tc.name == "matched" && got.Current != "E72" || tc.name == "idle" && got.Current != "" {
				t.Fatal(got)
			}
		})
	}
}

func TestFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		edit       func(*capture)
	}{
		{"missing_event", "incomplete_wait", func(c *capture) { c.target.event = "" }},
		{"wrong_server", "unresolved_transaction", func(c *capture) { c.transactions[0].server = "db-b" }},
		{"duplicate_tx", "unresolved_transaction", func(c *capture) { c.transactions = append(c.transactions, c.transactions[0]) }},
		{"recycled_session", "session_conflict", func(c *capture) { c.threads = append(c.threads, thread{c.target.scope, "H2", "C17"}) }},
		{"same_event_other_thread", "event_unavailable", func(c *capture) { c.history[2].thread = "H9" }},
		{"before_tx", "event_conflict", func(c *capture) { c.history[2].at = 99 }},
		{"future", "event_conflict", func(c *capture) { c.history[2].at = 181 }},
		{"event_collision", "event_conflict", func(c *capture) { c.history = append(c.history, c.history[2]) }},
		{"same_tag_other_event", "ambiguous_link", func(c *capture) { c.history[0].tag = "op-7" }},
		{"no_application_event", "request_unavailable", func(c *capture) { c.calls = nil }},
		{"old_capture", "request_unavailable", func(c *capture) { c.calls[2].capture = "old" }},
		{"bad_connection", "request_conflict", func(c *capture) { c.calls[2].connection = "C9" }},
		{"end_excluded", "request_conflict", func(c *capture) { c.calls[2].until = 120 }},
		{"missing_attempt", "request_conflict", func(c *capture) { c.calls[2].attempt = 0 }},
		{"missing_span", "request_conflict", func(c *capture) { c.calls[2].span = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := example("matched")
			tc.edit(&c)
			got := correlate(c)
			if got.Status != tc.want || got.Request != nil {
				t.Fatal(got)
			}
		})
	}
}

func TestOrderAndAttempts(t *testing.T) {
	c, _ := example("matched")
	first := c.calls[2]
	first.attempt, first.span, first.tag = 1, "S6", "op-6"
	first.from, first.until = 70, 95
	c.calls = append(c.calls, first)
	c.calls[2].from = 120
	slices.Reverse(c.history)
	slices.Reverse(c.calls)
	r := correlate(c)
	if r.Request == nil || r.Request.Attempt != 2 || r.Request.Span != "S7" {
		t.Fatal(r)
	}
}

func TestRejectUnknown(t *testing.T) {
	var out bytes.Buffer
	if err := run("unknown", &out); err == nil || out.Len() != 0 {
		t.Fatal("expected rejection")
	}
}
