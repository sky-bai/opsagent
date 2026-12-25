package correlation

import (
	"cmp"
	"errors"
	"slices"
)

// Report summarizes one selected trace. Steps are in parent-first order.
type Report struct {
	Duplicates int    `json:"duplicates_removed"`
	Attempts   int    `json:"attempts"`
	Failed5xx  int    `json:"attempts_5xx"`
	Steps      []Step `json:"steps"`
}

// Step describes one span. Number and Parent are local to the report, with
// Parent zero for the root. Covered is the union of direct child intervals.
// Uncovered and Gaps describe time without a recorded direct child in milliseconds.
type Step struct {
	Number  int    `json:"number"`
	Parent  int    `json:"parent,omitempty"`
	Service string `json:"service"`
	Attempt int    `json:"attempt,omitempty"`
	Status  int    `json:"status,omitempty"`
	Interval
	Duration  int64      `json:"duration_ms"`
	Covered   int64      `json:"direct_children_ms"`
	Uncovered int64      `json:"uncovered_ms"`
	Gaps      []Interval `json:"gaps,omitempty"`
}

func correlate(byID map[string]span, duplicates int) (Report, error) {
	var root span
	children := map[string][]span{}
	for _, s := range byID {
		if s.Parent == "" {
			if root.ID != "" {
				return Report{}, errors.New("multiple gateways in selected trace")
			}
			root = s
			continue
		}
		p, ok := byID[s.Parent]
		if !ok || s.Request != p.Request || p.Start > s.Start || s.End > p.End {
			return Report{}, errors.New("missing parent, request mismatch or inconsistent timestamps")
		}
		if (s.Service == "orders") != (p.Service == "gateway") {
			return Report{}, errors.New("expected orders attempts directly under gateway")
		}
		children[p.ID] = append(children[p.ID], s)
	}
	if root.ID == "" {
		return Report{}, errors.New("gateway not found")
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
		return Report{}, errors.New("attempt count mismatch")
	}
	r := Report{Attempts: len(attempts), Duplicates: duplicates}
	for i, s := range attempts {
		if s.Attempt != i+1 || (i > 0 && attempts[i-1].End > s.Start) {
			return Report{}, errors.New("attempt sequence missing, overlapping or out of order")
		}
		if s.Status >= 500 {
			r.Failed5xx++
		}
	}

	var visit func(span, int)
	visit = func(s span, parent int) {
		number := len(r.Steps) + 1
		var ranges []Interval
		for _, c := range children[s.ID] {
			ranges = append(ranges, c.Interval)
		}
		covered, gaps := coverage(s.Interval, ranges)
		duration := s.End - s.Start
		r.Steps = append(r.Steps, Step{
			Number: number, Parent: parent, Service: s.Service, Attempt: s.Attempt, Status: s.Status,
			Interval: s.Interval, Duration: duration, Covered: covered, Uncovered: duration - covered, Gaps: gaps,
		})
		for _, c := range children[s.ID] {
			visit(c, number)
		}
	}
	visit(root, 0)
	// Each unique span has at most one parent, so cycles cannot be reached
	// from the root. Reject disconnected components instead of hiding them.
	if len(r.Steps) != len(byID) {
		return Report{}, errors.New("disconnected spans or cycle")
	}
	return r, nil
}
