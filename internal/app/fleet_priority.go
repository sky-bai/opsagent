package app

import (
	"cmp"
	"slices"
)

// Level orders investigation work. Log counts cannot establish business impact.
type fleetPriority struct {
	Service      string   `json:"service"`
	Level        string   `json:"level"`
	Reasons      []string `json:"reasons"`
	Streak       int      `json:"streak"`
	LatestErrors int      `json:"latest_errors,omitempty"`
}

func prioritizeFleet(r fleetReport) []fleetPriority {
	queue := make([]fleetPriority, 0, len(r.Services))
	for _, s := range r.Services {
		p := fleetPriority{Service: s.Service, LatestErrors: s.latestErrors(), Reasons: []string{s.State}}
		// Positive observations count even with incomplete labels. A missing
		// window or a window without observed errors breaks the streak.
		for i := len(s.Windows) - 1; i >= 0; i-- {
			w := s.Windows[i]
			if w == nil || w.Errors == 0 {
				break
			}
			p.Streak++
		}
		switch {
		case p.Streak >= 2:
			p.Level = "first"
			p.Reasons = append(p.Reasons, "consecutive_errors")
		case s.State == "recurring":
			p.Level = "first"
		case p.Streak > 0:
			p.Level = "next"
		case s.State == "quiet":
			p.Level = "observe"
		default:
			p.Level = "verify"
		}
		last := s.Windows[len(s.Windows)-1]
		if last != nil && last.Labeled < last.Lines && s.State != "unlabeled" {
			p.Reasons = append(p.Reasons, "unlabeled")
		}
		queue = append(queue, p)
	}

	levels := []string{"first", "next", "verify", "observe"}
	slices.SortFunc(queue, func(a, b fleetPriority) int {
		return cmp.Or(
			cmp.Compare(slices.Index(levels, a.Level), slices.Index(levels, b.Level)),
			cmp.Compare(b.Streak, a.Streak),
			cmp.Compare(b.LatestErrors, a.LatestErrors),
			cmp.Compare(slices.Index(fleetOrder, a.Reasons[0]), slices.Index(fleetOrder, b.Reasons[0])),
			cmp.Compare(a.Service, b.Service),
		)
	})
	return queue
}
