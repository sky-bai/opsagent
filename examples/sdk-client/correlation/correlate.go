package main

import (
	"cmp"
	"errors"
	"slices"
)

type report struct {
	Duplicates int    `json:"duplicates_removed"`
	Attempts   int    `json:"attempts"`
	Failed5xx  int    `json:"attempts_5xx"`
	Steps      []step `json:"steps"`
}

// Use report-local sequence numbers for relationships. Input identifiers stay local.
type step struct {
	Number  int    `json:"number"`
	Parent  int    `json:"parent,omitempty"`
	Service string `json:"service"`
	Attempt int    `json:"attempt,omitempty"`
	Status  int    `json:"status,omitempty"`
	interval
	Duration  int64      `json:"duration_ms"`
	Covered   int64      `json:"direct_children_ms"`
	Uncovered int64      `json:"uncovered_ms"`
	Gaps      []interval `json:"gaps,omitempty"`
}

func correlate(byID map[string]span, duplicates int) (report, error) {
	var root span
	children := map[string][]span{}
	for _, s := range byID {
		if s.Parent == "" {
			if root.ID != "" {
				return report{}, errors.New("multiple gateways in selected trace")
			}
			root = s
			continue
		}
		p, ok := byID[s.Parent]
		if !ok || s.Request != p.Request || p.Start > s.Start || s.End > p.End {
			return report{}, errors.New("missing parent, request mismatch or inconsistent timestamps")
		}
		if (s.Service == "orders") != (p.Service == "gateway") {
			return report{}, errors.New("expected orders attempts directly under gateway")
		}
		children[p.ID] = append(children[p.ID], s)
	}
	if root.ID == "" {
		return report{}, errors.New("gateway not found")
	}
	for _, group := range children {
		slices.SortFunc(group, func(a, b span) int {
			if n := cmp.Compare(a.Start, b.Start); n != 0 {
				return n
			}
			return cmp.Compare(a.ID, b.ID)
		})
	}

	// Only the gateway declares how many sequential orders attempts it made.
	attempts := children[root.ID]
	if len(attempts) != root.Attempts {
		return report{}, errors.New("attempt count mismatch")
	}
	r := report{Attempts: len(attempts), Duplicates: duplicates}
	for i, s := range attempts {
		if s.Attempt != i+1 || (i > 0 && attempts[i-1].End > s.Start) {
			return report{}, errors.New("attempt sequence missing, overlapping or out of order")
		}
		if s.Status >= 500 {
			r.Failed5xx++
		}
	}

	var visit func(span, int)
	visit = func(s span, parent int) {
		number := len(r.Steps) + 1
		var ranges []interval
		for _, c := range children[s.ID] {
			ranges = append(ranges, c.interval)
		}
		covered, gaps := coverage(s.interval, ranges)
		duration := s.End - s.Start
		r.Steps = append(r.Steps, step{
			Number: number, Parent: parent, Service: s.Service, Attempt: s.Attempt, Status: s.Status,
			interval: s.interval, Duration: duration, Covered: covered, Uncovered: duration - covered, Gaps: gaps,
		})
		for _, c := range children[s.ID] {
			visit(c, number)
		}
	}
	visit(root, 0)
	// Each unique span has at most one parent, so cycles cannot be reached
	// from the root. Reject disconnected components instead of hiding them.
	if len(r.Steps) != len(byID) {
		return report{}, errors.New("disconnected spans or cycle")
	}
	return r, nil
}
