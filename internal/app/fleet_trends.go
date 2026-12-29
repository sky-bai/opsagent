package app

import (
	"fmt"
	"strings"
)

// Kind is spike, sustained, declining, recovering, steady, low_sample,
// missing, partial, empty or volume_drop. Only spike and sustained indicate
// elevated error activity. Latest is meaningful only when Current != nil.
type fleetTrend struct {
	Service     string       `json:"service"`
	Kind        string       `json:"kind"`
	Latest      int          `json:"latest,omitempty"`
	Previous    *fleetWindow `json:"previous"`
	Current     *fleetWindow `json:"current"`
	HighWindows int          `json:"high_windows"`
	Note        string       `json:"note"`
}

func analyzeFleetTrends(r fleetReport) []fleetTrend {
	trends := make([]fleetTrend, 0, len(r.Services))
	for _, s := range r.Services {
		n := len(s.Windows)
		t := fleetTrend{Service: s.Service}
		if n > 0 {
			t.Current = s.Windows[n-1]
			if t.Current != nil {
				t.Latest = t.Current.Errors
			}
		}
		if n > 1 {
			t.Previous = s.Windows[n-2]
		}
		for i := n - 1; i >= 0; i-- {
			w := s.Windows[i]
			if w == nil || w.Lines < 20 || w.Labeled != w.Lines || w.Errors < 5 || int64(w.Errors)*100 < int64(w.Lines) {
				break
			}
			t.HighWindows++
		}
		t.Kind, t.Note = t.classify()
		trends = append(trends, t)
	}
	return trends
}

// Cross-products fit int64. readFleet caps each window at 10^9 lines.
func (t fleetTrend) classify() (string, string) {
	p, c := t.Previous, t.Current
	switch {
	case p == nil || c == nil:
		return "missing", "缺相邻窗口，不能跨过缺口比较。"
	case p.Lines == 0 || c.Lines == 0:
		return "empty", "存在零行窗口，先核对请求量和采集状态。"
	case p.Labeled != p.Lines || c.Labeled != c.Lines:
		return "partial", "级别标注不全，缺少可靠的占比分母。"
	case c.Lines <= p.Lines/5:
		return "volume_drop", "日志量下降至少 80%，先核对采集和流量。"
	case p.Lines < 20 || c.Lines < 20:
		return "low_sample", "至少一窗不足 20 行，暂不判断变化。"
	}
	prev := int64(p.Errors) * int64(c.Lines)
	cur := int64(c.Errors) * int64(p.Lines)
	switch {
	case c.Errors-p.Errors >= 5 && cur >= 2*prev:
		return "spike", "错误行数增加至少 5 行，错误行占比从零升高或达到前窗两倍。"
	case p.Errors >= 5 && c.Errors == 0:
		return "recovering", "前窗至少 5 行错误，末窗未见错误，仍需核对业务结果。"
	case p.Errors >= 5 && c.Errors < p.Errors && 2*cur <= prev:
		return "declining", "错误行数减少，占比至少减半，仍有错误。"
	case t.HighWindows >= 2:
		return "sustained", "连续至少两窗各有 5 行以上错误，且每窗错误行占比不低于 1%。"
	case p.Errors+c.Errors > 0 && p.Errors < 5 && c.Errors < 5:
		return "low_sample", "两窗错误均不足 5 行，避免放大低基数变化。"
	default:
		return "steady", "未达到趋势判据，继续观察请求和业务结果。"
	}
}

func (t fleetTrend) writeText(b *strings.Builder) {
	display := func(w *fleetWindow) string {
		if w == nil {
			return "缺窗"
		}
		return fmt.Sprintf("%d/%d/%d", w.Errors, w.Labeled, w.Lines)
	}
	fmt.Fprintf(b, "趋势 %s [%s]  错误/标注/总行 %s → %s  连续高位 %d 窗  %s\n", t.Service, t.Kind, display(t.Previous), display(t.Current), t.HighWindows, t.Note)
}
