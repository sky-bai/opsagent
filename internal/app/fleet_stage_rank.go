package app

import (
	"bytes"
	"strconv"
)

type stageMetric struct {
	ID      string  `json:"id"`
	Samples int     `json:"samples,omitempty"`
	Median  float64 `json:"median_ms,omitempty"`
	P95     float64 `json:"p95_ms,omitempty"`
	Wins    int     `json:"wins,omitempty"`
}

// Keep every configured stage in source order. A missing row means there is
// no timing evidence for that stage. Marginal quantiles can cover different
// requests, so only unique per-request maxima in the complete cohort vote.
func parseStageMetrics(raw []byte, specs []stageSpec, cohort int) (metrics []stageMetric, complete int, winner string, ok bool) {
	if cohort < 0 || len(specs) == 0 || len(raw) > fleetMaxBytes || bytes.Count(raw, []byte("\n")) > len(specs) {
		return nil, 0, "", false
	}
	metrics = make([]stageMetric, len(specs))
	index := make(map[string]int, len(specs))
	for i, spec := range specs {
		if _, dup := index[spec.ID]; dup || !servicePattern.MatchString(spec.ID) {
			return nil, 0, "", false
		}
		index[spec.ID] = i
		metrics[i].ID = spec.ID
	}

	rows, votes := 0, 0
	for len(raw) > 0 {
		line, rest, terminated := bytes.Cut(raw, []byte("\n"))
		var row struct {
			ID       string `json:"id"`
			Samples  string `json:"samples"`
			Median   string `json:"median"`
			P95      string `json:"p95"`
			Wins     string `json:"wins"`
			Complete string `json:"complete"`
		}
		if !terminated || len(line) > 1024 || decodePolicy(line, &row) != nil {
			return nil, 0, "", false
		}
		raw = rest
		i, known := index[row.ID]
		if !known || metrics[i].Samples > 0 {
			return nil, 0, "", false
		}
		n, validN := callerCount(row.Samples, cohort)
		common, validCommon := callerCount(row.Complete, n)
		wins, validWins := callerCount(row.Wins, common-votes)
		if !validN || n == 0 || !validCommon || !validWins || rows > 0 && common != complete {
			return nil, 0, "", false
		}
		median, errMedian := strconv.ParseFloat(row.Median, 64)
		p95, errP95 := strconv.ParseFloat(row.P95, 64)
		if errMedian != nil || errP95 != nil || !burstDecimal.MatchString(row.Median) || !burstDecimal.MatchString(row.P95) ||
			median > p95 || p95 > 86_400_000 {
			return nil, 0, "", false
		}
		metrics[i] = stageMetric{ID: row.ID, Samples: n, Median: median, P95: p95, Wins: wins}
		complete = common
		votes += wins
		rows++
		if complete >= 5 && wins > complete/2 {
			winner = row.ID
		}
	}
	if complete > 0 && rows != len(specs) {
		return nil, 0, "", false
	}
	return metrics, complete, winner, true
}
