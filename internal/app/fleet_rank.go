package app

import (
	"cmp"
	"math"
	"slices"
)

// A queue for investigation, not a severity label or a root-cause probability.
// The numerator excludes policy-confirmed rejections. The denominator includes
// unknown observations to keep missing outcomes from inflating the score.
type fleetRank struct {
	Service        string `json:"service"`
	Score          int    `json:"score"`
	Sampled        int    `json:"sampled"`
	Actionable     int    `json:"actionable"`
	Rejected       int    `json:"rejected"`
	Unknown        int    `json:"unknown"`
	Related        int    `json:"related_services"`
	StreakMinutes  int    `json:"error_window_minutes"`
	RatePoints     int    `json:"rate_points"`
	ReachPoints    int    `json:"reach_points"`
	EvidencePoints int    `json:"evidence_points"`
	DurationPoints int    `json:"duration_points"`
}

// Wilson lower bound with z=1.96, used for small-sample shrinkage only.
// The sample may be biased, so this isn't a population estimate.
func fleetRatePoints(failed, n int) int {
	if failed <= 0 || n <= 0 {
		return 0
	}
	const z = 1.96
	m := float64(n)
	p := float64(failed) / m
	low := (p + z*z/(2*m) - z*math.Sqrt((p*(1-p)+z*z/(4*m))/m)) / (1 + z*z/m)
	return int(math.Round(40 * low))
}

func (r *fleetReport) rankInvestigations() {
	// Keep the original state-only ordering for a bare window export.
	if len(r.Outcomes) == 0 && r.Inventory == nil && len(r.Traces) == 0 {
		return
	}
	ranks := make(map[string]*fleetRank)
	for _, p := range r.Priorities {
		ranks[p.Service] = &fleetRank{Service: p.Service, StreakMinutes: p.Streak * r.Minutes}
	}
	for _, v := range r.Outcomes {
		q := ranks[v.Service]
		q.Sampled, q.Unknown, q.Actionable = v.Requests, v.Unknown, v.Failed
		if v.HTTPFailures > 0 {
			q.EvidencePoints = 8
		}
	}
	for _, v := range r.Business {
		q := ranks[v.Service]
		q.Rejected = v.Rejected
		q.Actionable -= v.Rejected
		if v.Faults > 0 {
			q.EvidencePoints = max(q.EvidencePoints, 10)
		}
	}
	peers := map[string]map[string]bool{}
	for _, t := range r.Traces {
		if t.Status != "linked" {
			continue
		}
		if peers[t.Service] == nil {
			peers[t.Service] = map[string]bool{}
		}
		for _, name := range t.RelatedServices {
			if name != t.Service {
				peers[t.Service][name] = true
			}
		}
	}
	for _, c := range r.RequestChecks {
		if c.Kind != "application" && c.Errors > 0 && c.FailedMatched > 0 {
			ranks[c.Service].EvidencePoints = 15
		}
	}
	for i := range r.Priorities {
		p := &r.Priorities[i]
		q := ranks[p.Service]
		if q.Actionable > 0 {
			q.RatePoints = fleetRatePoints(q.Actionable, q.Sampled)
			// Without per-request outcome labels on aggregated evidence,
			// do not attribute an expected rejection to a different failed request.
			if q.Rejected == 0 {
				q.Related = len(peers[p.Service])
			} else if q.EvidencePoints == 15 {
				q.EvidencePoints = 3
			}
			q.ReachPoints = min(15, q.Actionable*3) + min(10, 5*q.Related)
			q.EvidencePoints = max(3, q.EvidencePoints)
			p.Reasons = append(p.Reasons, "failed_sample")
		} else {
			q.EvidencePoints = 0
		}
		// A single long bucket never establishes persistence.
		if p.Streak > 0 {
			q.DurationPoints = 4 + min(16, (p.Streak-1)*r.Minutes)
		}
		q.Score = q.RatePoints + q.ReachPoints + q.EvidencePoints + q.DurationPoints
		switch {
		case q.Score >= 15:
			p.Level = "first"
		case q.Score > 0:
			p.Level = "next"
		}
	}
	// Stable ties retain the existing order, including gap handling.
	slices.SortStableFunc(r.Priorities, func(a, b fleetPriority) int { return cmp.Compare(ranks[b.Service].Score, ranks[a.Service].Score) })
	for _, p := range r.Priorities {
		r.Ranking = append(r.Ranking, *ranks[p.Service])
	}
}
