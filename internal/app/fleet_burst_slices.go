package app

import (
	"bytes"
	"errors"
	"regexp"
	"strconv"
	"time"
)

const (
	burstStep  = 5 * time.Second
	burstWidth = 6 // six consecutive slices, end exclusive
)

type burstPeak struct {
	WindowRequests int       `json:"window_requests"`
	WindowSlow     int       `json:"window_slow"`
	Start          time.Time `json:"start"`
	End            time.Time `json:"end"`
	Peak           time.Time `json:"peak"`
	Requests       int       `json:"requests"`
	Slow           int       `json:"slow"`
	PeakRequests   int       `json:"peak_requests"`
	PeakSlow       int       `json:"peak_slow"`
	P95            float64   `json:"p95"` // milliseconds, in the peak slice only
}

func burstSliceQuery(service string) string {
	if !servicePattern.MatchString(service) {
		return ""
	}
	return "service:=" + strconv.Quote(service) + " AND latency_ms:range[0,86400000]" +
		" | stats by (_time:5s) count() as requests, count() if (latency_ms:range[1500,86400000]) as slow, quantile(0.95,latency_ms) as p95"
}

var (
	errBurstSlices = errors.New("短窗耗时统计不完整或无效")
	burstDecimal   = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)
)

// detectBurst requires a complete grid. A missing slice can indicate missing
// coverage and must never be filled with zero to depress the comparison rate.
func detectBurst(raw []byte, start, end time.Time) (*burstPeak, error) {
	duration := end.Sub(start)
	if duration < time.Minute || duration > 5*time.Minute || duration%burstStep != 0 || start.IsZero() || !start.Equal(start.Truncate(burstStep)) || len(raw) > fleetMaxBytes {
		return nil, errBurstSlices
	}
	n := int(duration / burstStep)
	if !bytes.HasSuffix(raw, []byte("\n")) || bytes.Count(raw, []byte("\n")) != n {
		return nil, errBurstSlices
	}
	type slice struct {
		requests, slow int
		p95            float64
	}
	grid := make([]slice, n)
	var total, slow int
	for _, line := range bytes.Split(raw[:len(raw)-1], []byte("\n")) {
		var row struct {
			Time     string `json:"_time"`
			Requests string `json:"requests"`
			Slow     string `json:"slow"`
			P95      string `json:"p95"`
		}
		if decodePolicy(line, &row) != nil {
			return nil, errBurstSlices
		}
		at, err := time.Parse(time.RFC3339Nano, row.Time)
		if err != nil || at.Before(start) || !at.Before(end) || at.Sub(start)%burstStep != 0 {
			return nil, errBurstSlices
		}
		i := int(at.Sub(start) / burstStep)
		req, e1 := strconv.ParseUint(row.Requests, 10, 32)
		count, e2 := strconv.ParseUint(row.Slow, 10, 32)
		p95, e3 := strconv.ParseFloat(row.P95, 64)
		if grid[i].requests != 0 || e1 != nil || e2 != nil || e3 != nil || req == 0 || count > req || req > uint64(1_000_000_000-total) ||
			strconv.FormatUint(req, 10) != row.Requests || strconv.FormatUint(count, 10) != row.Slow ||
			!burstDecimal.MatchString(row.P95) || p95 > 86_400_000 {
			return nil, errBurstSlices
		}
		grid[i] = slice{int(req), int(count), p95}
		total += int(req)
		slow += int(count)
	}

	// Rank by slow counts, not the percentile of percentiles. Ties retain
	// the earliest interval and earliest peak, independent of row order.
	var best burstPeak
	for i := 0; i+burstWidth <= n; i++ {
		begin := start.UTC().Add(time.Duration(i) * burstStep)
		p := burstPeak{Start: begin, End: begin.Add(burstWidth * burstStep)}
		for j, s := range grid[i : i+burstWidth] {
			p.Requests += s.requests
			p.Slow += s.slow
			if s.slow > p.PeakSlow {
				p.Peak, p.PeakRequests, p.PeakSlow, p.P95 = begin.Add(time.Duration(j)*burstStep), s.requests, s.slow, s.p95
			}
		}
		if p.Slow > best.Slow {
			best = p
		}
	}
	// Require enough traffic on both sides, >=20 slow requests, >=5%
	// inside and at least a 3x lift against the remainder of this window.
	// Counts are bounded by 1e9, so these cross-products fit in int64.
	rest := total - best.Requests
	if best.Requests < 100 || rest < 100 || best.Slow < 20 || int64(best.Slow)*20 < int64(best.Requests) ||
		int64(best.Slow)*int64(rest) < 3*int64(slow-best.Slow)*int64(best.Requests) {
		return nil, nil
	}
	best.WindowRequests, best.WindowSlow = total, slow
	return &best, nil
}
