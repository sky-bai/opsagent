package correlation

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestGroupResults(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	first, last := start.Add(time.Second), start.Add(2*time.Second)
	const key = "private-marker"
	events := []ErrorEvent{{key, last}, {"duplicate", first}, {"", last}, {"missing", start}, {key, first}}
	one := TerminalResult{key, first.Add(time.Nanosecond), last.Add(12 * time.Microsecond), "ok", "failure"}
	two := TerminalResult{"duplicate", start, last, "ok", "success"}
	got, untraced, err := GroupResults(start, end, events, []TerminalResult{two, one, two})
	if err != nil || untraced != 1 || len(got) != 3 {
		t.Fatal(err, untraced, len(got))
	}
	if g := got[0]; g.Lines != 2 || *g.Candidates != 1 || *g.Before != -1 || *g.After != 12 || *g.Transport != "ok" || *g.Outcome != "failure" {
		t.Fatal(g)
	}
	if g := got[1]; *g.Candidates != 2 || g.Before != nil || g.Outcome != nil {
		t.Fatal(g)
	}
	if g := got[2]; *g.Candidates != 0 || g.After != nil || g.Outcome != nil {
		t.Fatal(g)
	}
	for _, v := range []any{events, []TerminalResult{one}, got} {
		raw, err := json.Marshal(v)
		if err != nil || strings.Contains(string(raw), key) || strings.Contains(string(raw), "2026-") {
			t.Fatal("identifying fields exposed")
		}
	}
}
func TestGroupResultsRejectsIncompleteJoins(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	check := func(a, b time.Time, e []ErrorEvent, r []TerminalResult) {
		t.Helper()
		if g, n, err := GroupResults(a, b, e, r); err == nil || g != nil || n != 0 {
			t.Fatal("invalid join accepted")
		}
	}
	check(end, start, nil, nil)
	check(start, end, []ErrorEvent{{"x", end}}, nil)
	check(start, end, []ErrorEvent{{"000000", start}}, nil)
	check(start, end, []ErrorEvent{{"trace\n", start}}, nil)
	var many []ErrorEvent
	for i := 0; i < 33; i++ {
		many = append(many, ErrorEvent{string(rune('A' + i)), start})
	}
	check(start, end, many, nil)
	for _, r := range []TerminalResult{
		{"", start, start, "ok", "success"},
		{"x", start, end, "ok", "success"},
		{"x", start.Add(1), start, "ok", "success"},
		{"x", start, start, "ok", "unrecognized"},
		{"x", start, start, "invalid", "success"},
	} {
		check(start, end, []ErrorEvent{{"x", start}}, []TerminalResult{r})
	}
}
