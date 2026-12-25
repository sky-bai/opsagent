package correlation

import (
	"slices"
	"testing"
)

func TestCoverage(t *testing.T) {
	for _, tc := range []struct {
		name     string
		parent   Interval
		children []Interval
		covered  int64
		gaps     []Interval
	}{
		{
			name:     "retry with three gaps",
			parent:   Interval{0, 1100},
			children: []Interval{{880, 1080}, {20, 820}},
			covered:  1000,
			gaps:     []Interval{{0, 20}, {820, 880}, {1080, 1100}},
		},
		{
			name:     "parallel and nested calls",
			parent:   Interval{0, 5000},
			children: []Interval{{2000, 4800}, {700, 900}, {100, 3100}},
			covered:  4700,
			gaps:     []Interval{{0, 100}, {4800, 5000}},
		},
		{
			name:     "adjacent calls with a nonzero parent start",
			parent:   Interval{200, 380},
			children: []Interval{{290, 380}, {200, 290}, {200, 260}},
			covered:  180,
		},
		{
			name:   "no children",
			parent: Interval{30, 100},
			gaps:   []Interval{{30, 100}},
		},
		{
			name:     "empty child does not split a gap",
			parent:   Interval{30, 100},
			children: []Interval{{55, 55}, {80, 95}},
			covered:  15,
			gaps:     []Interval{{30, 80}, {95, 100}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := slices.Clone(tc.children)
			got, gaps := coverage(tc.parent, tc.children)
			if got != tc.covered || !slices.Equal(gaps, tc.gaps) {
				t.Fatalf("coverage = (%d, %v), want (%d, %v)", got, gaps, tc.covered, tc.gaps)
			}
			if !slices.Equal(before, tc.children) {
				t.Fatal("coverage reordered its input")
			}
		})
	}
}
