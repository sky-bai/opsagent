package app

import (
	"math"
	"slices"
)

type discoverySample struct {
	Requests  int `json:"requests"`
	P95MS     int `json:"p95_ms"`
	Errors5xx int `json:"errors_5xx"`
}

type discoveryRow struct {
	httpOverlap *httpJoint
	Overlap     *discoveryOverlap `json:"overlap,omitempty"`
	RCA         *discoveryRCA     `json:"rca,omitempty"`

	Confidence        string       `json:"confidence,omitempty"`
	MaxMS             int          `json:"max_ms"`
	SlowRequests      int          `json:"slow_requests"`
	BusinessKnown     int          `json:"business_known"`
	BusinessFailures  int          `json:"business_failures"`
	BusinessFailed200 int          `json:"business_failed_200"`
	Policy            *routePolicy `json:"policy,omitempty"`
	ID                string       `json:"id"`
	Method            string       `json:"method"`
	Template          string       `json:"template,omitempty"`
	Requests          int          `json:"requests"`
	P95MS             int          `json:"p95_ms"`
	Errors5xx         int          `json:"errors_5xx"`
	BaselineMS        *int         `json:"baseline_ms,omitempty"`
	BaselineSource    string       `json:"baseline_source"`
	BaselineWindows   int          `json:"baseline_windows"`
	Status            string       `json:"status"`
	Reasons           []string     `json:"reasons"`
	Ratio             *float64     `json:"ratio,omitempty"`
}

// Windows are already time-aligned by the caller. Never mix seasonal and
// recent samples, or include the current window in its own baseline.
func classifyDiscovery(current discoverySample, sameTime, recent []discoverySample, minimum, absolute int) discoveryRow {
	minimum = max(1, minimum)
	row := discoveryRow{BaselineSource: "learning"}
	if ms, n := discoveryMedian(sameTime, minimum); n >= 3 {
		row.BaselineMS, row.BaselineSource, row.BaselineWindows = &ms, "same_time", n
	} else if ms, n := discoveryMedian(recent, minimum); n >= 3 {
		row.BaselineMS, row.BaselineSource, row.BaselineWindows = &ms, "recent", n
	}

	return classifyAgainst(current, minimum, absolute, row.BaselineMS, row.BaselineSource, row.BaselineWindows)
}

func classifyAgainst(current discoverySample, minimum, absolute int, base *int, source string, windows int) discoveryRow {
	row := discoveryRow{Requests: current.Requests, P95MS: current.P95MS, Errors5xx: current.Errors5xx, BaselineMS: base, BaselineSource: source, BaselineWindows: windows, Status: "learning", Reasons: []string{}}
	if current.Requests < minimum {
		row.Status = "low_volume"
		return row
	}
	if row.BaselineMS != nil {
		row.Status = "ok"
		// A measured zero is valid latency, but has no defined multiplier.
		if base := *row.BaselineMS; base > 0 {
			ratio := math.Round(float64(current.P95MS)*100/float64(base)) / 100
			row.Ratio = &ratio
			// Compare unrounded values without doubling a potentially large int.
			if current.P95MS/2 >= base && current.P95MS-base >= 100 {
				row.Reasons = append(row.Reasons, "relative_p95")
			}
		}
	}
	if absolute > 0 && current.P95MS >= absolute {
		row.Reasons = append(row.Reasons, "absolute_p95")
	}
	// Equivalent to errors * 100 >= requests for positive request counts.
	if current.Errors5xx > (current.Requests-1)/100 {
		row.Reasons = append(row.Reasons, "http_5xx")
	}
	if len(row.Reasons) != 0 {
		row.Status = "alert"
	}
	return row
}

func discoveryMedian(windows []discoverySample, minimum int) (int, int) {
	values := make([]int, 0, len(windows))
	for _, w := range windows {
		if w.Requests >= minimum && w.P95MS >= 0 {
			values = append(values, w.P95MS)
		}
	}
	n := len(values)
	if n < 3 {
		return 0, n
	}
	slices.Sort(values)
	lo, hi := values[(n-1)/2], values[n/2]
	// Round down to whole milliseconds without overflowing lo + hi.
	return lo + (hi-lo)/2, n
}

// Confidence describes sample volume only. The known failure count divided
// by all requests is a lower bound, even if some codes cannot be parsed.
func (row *discoveryRow) addEvidence(h *discoveryHistogram, p routePolicy) {
	row.Policy = &p
	if h.HTTPJoint != nil && h.HTTPJoint.ThresholdMS == p.overlapThreshold() {
		row.httpOverlap = h.HTTPJoint
	}
	row.Overlap = h.overlap(p)
	row.BusinessKnown, row.BusinessFailures, row.BusinessFailed200 = h.Known, h.Failures, h.Failed200
	for ms, n := range h.Counts {
		row.MaxMS = max(ms, row.MaxMS)
		if row.Overlap != nil && ms >= row.Overlap.ThresholdMS {
			row.Overlap.Slow += n
		}
		if ms >= p.SlowMS {
			row.SlowRequests += n
		}
	}
	row.Confidence = "high"
	if h.Requests < 5 {
		row.Confidence = "low"
	} else if h.Requests < 20 {
		row.Confidence = "medium"
	}
	sparse := h.Requests < p.MinRequests
	enough := func(n, pct int) bool { return n > 0 && int64(n)*100 >= int64(h.Requests)*int64(pct) }
	flag := func(reason string, alert bool) {
		row.Reasons = append(row.Reasons, reason)
		if alert {
			row.Status = "alert"
		} else if row.Status != "alert" {
			row.Status = "watch"
		}
	}
	if row.MaxMS >= p.ExtremeMS {
		flag("extreme_latency", false)
	}
	if sparse && h.Requests >= 5 && row.SlowRequests >= 2 && enough(row.SlowRequests, p.SlowPercent) {
		flag("slow_fraction", true)
	}
	if p.BusinessEnabled {
		if enough(h.Failures, p.BusinessPercent) {
			flag("business_failure", !sparse || h.Requests >= 5 && h.Failures >= 2)
		}
		if h.Known < h.Requests && row.Status != "alert" && row.Status != "watch" {
			row.Status = "unknown"
		}
	}
}

func (row discoveryRow) priority() int {
	switch row.Status {
	case "alert":
		return 0
	case "watch":
		return 1
	}
	return 2
}
