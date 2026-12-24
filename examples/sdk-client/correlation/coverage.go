package main

import (
	"cmp"
	"slices"
)

// An interval is half-open, measured in milliseconds on the trace timeline.
type interval struct {
	Start int64 `json:"start_ms"`
	End   int64 `json:"end_ms"`
}

// coverage assumes each direct child lies within parent. Gaps mean that no
// recorded direct child covers that time. Their cause is unknown.
func coverage(parent interval, children []interval) (covered int64, gaps []interval) {
	ordered := slices.Clone(children)
	slices.SortFunc(ordered, func(a, b interval) int {
		return cmp.Compare(a.Start, b.Start)
	})

	cursor := parent.Start
	for _, child := range ordered {
		if child.End <= cursor || child.Start == child.End {
			continue
		}
		if child.Start > cursor {
			gaps = append(gaps, interval{cursor, child.Start})
			cursor = child.Start
		}
		// Only the part beyond the previous union contributes new time.
		covered += child.End - cursor
		cursor = child.End
	}
	if cursor < parent.End {
		gaps = append(gaps, interval{cursor, parent.End})
	}
	return covered, gaps
}
