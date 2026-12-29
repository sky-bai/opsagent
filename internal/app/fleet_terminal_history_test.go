package app

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const historyNamespace = "private-namespace-191"

func terminalHistoryFixture() (fleetReport, terminalDocument, terminalDocument) {
	end := time.Date(2026, 1, 1, 0, 15, 0, 0, time.UTC)
	r := fleetReport{Minutes: 5, End: end}
	for _, name := range []string{"sender", "receiver"} {
		series := fleetSeries{Service: name, Source: "logs"}
		for i := 0; i < 3; i++ {
			series.Windows = append(series.Windows, &fleetWindow{Lines: 120, Labeled: 120})
		}
		r.Services = append(r.Services, fleetFinding{fleetSeries: series})
	}
	doc := func(at time.Time) terminalDocument {
		return terminalDocument{Schema: 1, Start: at.Add(-5 * time.Minute), End: at, Streams: []terminalStream{
			{Service: "sender", Source: "logs", Scope: "device", ReceiptService: "receiver", ReceiptSource: "logs", Link: historyNamespace, Events: []terminalEvent{}},
		}}
	}
	return r, doc(end.Add(-5 * time.Minute)), doc(end)
}

func carryEvent(id, attempt int, at int64, state string, deadline ...int64) terminalEvent {
	e := terminalEvent{ID: id, Attempt: attempt, At: &at, State: state}
	if len(deadline) != 0 {
		e.Deadline = &deadline[0]
	}
	return e
}

func TestTerminalHistoryCarry(t *testing.T) {
	r, prior, now := terminalHistoryFixture()
	prior.Streams[0].Events = []terminalEvent{
		carryEvent(65001, 1, 0, "sent", 300000001),
		carryEvent(2, 1, 1, "sent"), carryEvent(2, 1, 2, "timeout"),
		carryEvent(3, 2, 1, "sent"),
		carryEvent(4, 1, 10, "sent"), carryEvent(4, 1, 5, "sent"),
		carryEvent(5, 1, 1, "sent"), carryEvent(5, 1, 2, "receipt_success"),
		carryEvent(6, 1, 2, "accepted"),
		carryEvent(7, 1, 2, "sent"), carryEvent(8, 1, 2, "sent"),
		carryEvent(9, 1, 2, "sent", 600000000), carryEvent(10, 1, 2, "sent", 599999999),
	}
	now.Streams[0].Events = []terminalEvent{
		carryEvent(65001, 1, 2, "receipt_success"), carryEvent(65001, 1, 2, "receipt_success"),
		carryEvent(2, 1, 0, "receipt_failure"), carryEvent(3, 1, 0, "receipt_success"),
		carryEvent(5, 1, 0, "receipt_success"), carryEvent(7, 1, 1, "receipt_success"),
		carryEvent(7, 1, 2, "receipt_failure"), carryEvent(8, 1, 2, "receipt_cancelled"),
		carryEvent(11, 1, 1, "sent"),
	}
	path := filepath.Join(t.TempDir(), "history.json")
	raw, err := json.Marshal(terminalPast{Schema: 1, Windows: []terminalDocument{prior}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := r.terminalHistory(path, now)
	want := terminalLifecycle{Attempts: 7, Success: 1, Failure: 1, Pending: 2, Conflict: 1, Cancelled: 1, Overdue: 1, Late: 2, Duplicates: 1, Retries: 1}
	if err != nil || len(got) != 1 || got[0].Service != "sender" || got[0].Scope != "device" || got[0].Lifecycle != want {
		t.Fatalf("got %+v %v want %+v", got, err, want)
	}
	b, err := json.Marshal(got)
	if err != nil || strings.Contains(string(b), historyNamespace) || strings.Contains(string(b), "65001") {
		t.Fatal("alias or link escaped")
	}
	if *now.Streams[0].Events[0].At != 2 {
		t.Fatal("mutated current evidence")
	}
	for _, bad := range []string{strings.Replace(string(raw), `"schema":1`, `"schema":1,"schema":1`, 1), strings.Repeat(" ", fleetMaxBytes+1), `{"schema":1,"windows":[]}`, `{"schema":1,"windows":[null]}`} {
		if err = os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := r.terminalHistory(path, now); err != errTerminalEvidence || got != nil {
			t.Fatal("accepted invalid history")
		}
	}
}

func TestTerminalHistoryAcrossTwoWindows(t *testing.T) {
	r, a, c := terminalHistoryFixture()
	a.Streams[0] = terminalStream{Service: "sender", Source: "logs", Scope: "job", Link: historyNamespace, Events: []terminalEvent{carryEvent(1, 1, 0, "queued", 600000001), carryEvent(2, 1, 2, "queued")}}
	c.Streams[0] = a.Streams[0]
	c.Streams[0].Events = []terminalEvent{carryEvent(1, 1, 1, "succeeded")}
	b := a
	b.Streams = []terminalStream{a.Streams[0]}
	b.Streams[0].Events = []terminalEvent{carryEvent(2, 1, 0, "failed"), carryEvent(1, 1, 1, "running"), carryEvent(3, 1, 2, "started", 300000000)}
	a.End, a.Start = a.Start, a.Start.Add(-5*time.Minute)
	past := []terminalDocument{a, b}
	got, err := r.linkTerminals(past, c)
	if err != nil || len(got) != 1 || got[0].Lifecycle != (terminalLifecycle{Attempts: 2, Success: 1, Overdue: 1}) {
		t.Fatal(got, err)
	}
	c.Streams[0].Events = []terminalEvent{}
	got, err = r.linkTerminals(past, c)
	if err != nil || len(got) != 1 || got[0].Lifecycle != (terminalLifecycle{Attempts: 2, Overdue: 2}) {
		t.Fatal(got, err)
	}
	b.Streams[0].Events = []terminalEvent{carryEvent(3, 1, 2, "queued", math.MaxInt64)}
	if _, err = r.linkTerminals(past, c); err != errTerminalEvidence {
		t.Fatal("overflowed deadline")
	}
}

func TestTerminalHistoryBindings(t *testing.T) {
	for _, name := range []string{"gap", "stale", "missing source", "partner gap", "different partner", "link", "invalid link", "empty history", "repeat", "scope", "missing link", "bad offset", "RPC fields", "too old", "no binding"} {
		t.Run(name, func(t *testing.T) {
			r, a, b := terminalHistoryFixture()
			a.Streams[0].Events = []terminalEvent{carryEvent(1, 1, 0, "sent")}
			past := []terminalDocument{a}
			switch name {
			case "gap":
				r.Services[0].Windows[1] = nil
			case "stale":
				past[0].End = past[0].Start
			case "missing source":
				a.Streams[0].Source = "other"
			case "partner gap":
				r.Services[1].Windows[1].Lines = 0
			case "different partner":
				a.Streams[0].ReceiptService = "sender"
			case "link":
				b.Streams[0].Link = historyNamespace + "a"
			case "invalid link":
				b.Streams[0].Link = "bad"
				a.Streams[0].Link = "bad"
			case "empty history":
				past[0].Streams = nil
			case "repeat":
				past[0].Streams = append(past[0].Streams, a.Streams[0])
			case "scope":
				a.Streams[0].Scope = "job"
			case "missing link":
				a.Streams[0].Link = ""
			case "bad offset":
				a.Streams[0].Events = []terminalEvent{carryEvent(1, 1, 300000000, "sent")}
			case "RPC fields":
				a.Streams[0].Replies = []terminalRPCReply{}
			case "too old":
				r.Services[0].Windows = r.Services[0].Windows[:1]
			case "no binding":
				b.Streams[0].Link = ""
			}
			if got, err := r.linkTerminals(past, b); err != errTerminalEvidence || got != nil {
				t.Fatal(got, err)
			}
		})
	}
}
