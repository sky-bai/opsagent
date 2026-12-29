package correlation

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// ErrorEvent and TerminalResult are transient observations. Pass a single
// verified source and window per side. Never export the original trace keys.
type ErrorEvent struct {
	Trace string    `json:"-"`
	At    time.Time `json:"-"`
}

// TerminalResult describes one candidate from one result producer. The
// adapter must map its own protocol to transport and business states.
type TerminalResult struct {
	Trace              string    `json:"-"`
	Start, End         time.Time `json:"-"`
	Transport, Outcome string    `json:"-"`
}

// ResultGroup is an anonymous schema 3 notice group. The four optional
// measurements are present for exactly one candidate, including zero gaps.
type ResultGroup struct {
	Lines      int     `json:"lines"`
	Candidates *int    `json:"candidates"`
	Before     *int64  `json:"before_us,omitempty"`
	After      *int64  `json:"after_us,omitempty"`
	Transport  *string `json:"transport,omitempty"`
	Outcome    *string `json:"outcome,omitempty"`
}

var errResultGroup = errors.New("correlation: invalid time window, trace coverage or terminal record")

// GroupResults joins one service's errors to one producer's result stream
// within [start,end). Invoke it separately for each scope and service pair.
// Empty error keys count as untraced. A result without a key invalidates the
// join. Repeated results remain ambiguous even if they have identical values.
func GroupResults(start, end time.Time, events []ErrorEvent, results []TerminalResult) ([]ResultGroup, int, error) {
	if start.IsZero() || !end.After(start) || end.Sub(start) > time.Hour || len(events) > 4096 || len(results) > 4096 {
		return nil, 0, errResultGroup
	}
	type span struct {
		first, last    time.Time
		lines, matches int
		result         TerminalResult
	}
	index := make(map[string]*span)
	var ordered []*span
	untraced := 0
	for _, e := range events {
		if e.At.Before(start) || !e.At.Before(end) || (e.Trace != "" && !validTraceKey(e.Trace)) {
			return nil, 0, errResultGroup
		}
		if e.Trace == "" {
			untraced++
			continue
		}
		s := index[e.Trace]
		if s == nil {
			if len(ordered) >= 32 {
				return nil, 0, errResultGroup
			}
			s = &span{first: e.At, last: e.At}
			ordered = append(ordered, s)
			index[e.Trace] = s
		}
		s.lines++
		if e.At.Before(s.first) {
			s.first = e.At
		}
		if e.At.After(s.last) {
			s.last = e.At
		}
	}
	for _, r := range results {
		if !validTraceKey(r.Trace) || r.Start.Before(start) || r.End.Before(r.Start) || !r.End.Before(end) ||
			!slices.Contains([]string{"ok", "failed", "unknown"}, r.Transport) ||
			!slices.Contains([]string{"success", "failure", "cancelled", "unknown"}, r.Outcome) {
			return nil, 0, errResultGroup
		}
		if s := index[r.Trace]; s != nil {
			s.matches++
			s.result = r
		}
	}
	groups := make([]ResultGroup, 0, len(ordered))
	for _, s := range ordered {
		count := s.matches
		g := ResultGroup{Lines: s.lines, Candidates: &count}
		if count == 1 {
			r := s.result
			before, after := floorMicros(s.first.Sub(r.Start)), floorMicros(r.End.Sub(s.last))
			g.Before, g.After = &before, &after
			transport, outcome := r.Transport, r.Outcome
			g.Transport, g.Outcome = &transport, &outcome
		}
		groups = append(groups, g)
	}
	return groups, untraced, nil
}

// Truncation toward zero would turn a sub-microsecond miss into a match.
func floorMicros(d time.Duration) int64 {
	n := d.Microseconds()
	if d < 0 && d%time.Microsecond != 0 {
		n--
	}
	return n
}

func validTraceKey(key string) bool {
	return len(key) <= 256 && strings.Trim(key, "0") != "" && !strings.ContainsAny(key, " \t\r\n")
}
