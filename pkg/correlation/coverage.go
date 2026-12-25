package correlation

import (
	"cmp"
	"slices"
)

// Interval is a half-open range in milliseconds from the gateway start.
type Interval struct {
	Start int64 `json:"start_ms"`
	End   int64 `json:"end_ms"`
}

// coverage assumes each direct child lies within parent. Gaps mean that no
// recorded direct child covers that time. Their cause is unknown.
func coverage(parent Interval, children []Interval) (covered int64, gaps []Interval) {
	ordered := slices.Clone(children)
	slices.SortFunc(ordered, func(a, b Interval) int {
		return cmp.Compare(a.Start, b.Start)
	})

	cursor := parent.Start
	for _, child := range ordered {
		if child.End <= cursor || child.Start == child.End {
			continue
		}
		if child.Start > cursor {
			gaps = append(gaps, Interval{cursor, child.Start})
			cursor = child.Start
		}
		// Only the part beyond the previous union contributes new time.
		covered += child.End - cursor
		cursor = child.End
	}
	if cursor < parent.End {
		gaps = append(gaps, Interval{cursor, parent.End})
	}
	return covered, gaps
}
