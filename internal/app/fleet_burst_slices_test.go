package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBurstSliceQuery(t *testing.T) {
	const want = `service:="api-v2" AND latency_ms:range[0,86400000] | stats by (_time:5s) count() as requests, count() if (latency_ms:range[1500,86400000]) as slow, quantile(0.95,latency_ms) as p95`
	if got := burstSliceQuery("api-v2"); got != want {
		t.Fatalf("query %q", got)
	}
	for _, bad := range []string{"", "*", "api|stats", `foo" OR *`} {
		if burstSliceQuery(bad) != "" {
			t.Fatal("accepted unscoped service")
		}
	}
}

func burstTestRows(start time.Time, requests, background int, spike []int) []string {
	rows := make([]string, 60)
	for i := range rows {
		slow, p95 := background, "34"
		if j := i - 26; j >= 0 && j < len(spike) {
			slow, p95 = spike[j], "2345.67"
		}
		rows[i] = fmt.Sprintf(`{"_time":"%s","requests":"%d","slow":"%d","p95":"%s"}`,
			start.Add(time.Duration(i)*5*time.Second).Format(time.RFC3339), requests, slow, p95)
	}
	return rows
}

func TestBurstSlicesPeak(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 5, 0, 0, time.UTC)
	rows := burstTestRows(start, 400, 0, []int{5, 10, 20, 30, 40, 60})
	slices.Reverse(rows) // VL stats output is not guaranteed to be ordered.
	peak, err := detectBurst([]byte(strings.Join(rows, "\n")+"\n"), start, start.Add(5*time.Minute))
	if err != nil || peak == nil || !peak.Start.Equal(start.Add(130*time.Second)) ||
		!peak.End.Equal(start.Add(160*time.Second)) || !peak.Peak.Equal(start.Add(155*time.Second)) ||
		peak.Requests != 2400 || peak.Slow != 165 || peak.PeakRequests != 400 || peak.PeakSlow != 60 || peak.P95 != 2345.67 {
		t.Fatalf("peak %+v, err %v", peak, err)
	}
}

func TestBurstSliceThresholds(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 5, 0, 0, time.UTC)
	for _, tc := range []struct {
		name                         string
		requests, background, inside int
		want                         bool
	}{
		{"steady high", 400, 60, 60, false},
		{"insufficient sample", 15, 0, 10, false},
		{"few slow", 40, 0, 3, false},
		{"low ratio", 400, 0, 19, false},
		{"low relative lift", 400, 7, 20, false},
		{"threshold ratio", 400, 0, 20, true},
		{"threshold lift", 400, 8, 24, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := tc.inside
			rows := burstTestRows(start, tc.requests, tc.background, []int{n, n, n, n, n, n})
			peak, err := detectBurst([]byte(strings.Join(rows, "\n")+"\n"), start, start.Add(5*time.Minute))
			if err != nil || (peak != nil) != tc.want {
				t.Fatalf("peak %+v, err %v", peak, err)
			}
		})
	}
}

func TestBurstSlicesRejectPartialOrInvalid(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 5, 0, 0, time.UTC)
	rows := burstTestRows(start, 400, 0, []int{5, 10, 20, 30, 40, 60})
	body := strings.Join(rows, "\n") + "\n"
	bad := []string{"", body[:len(body)-1], strings.Join(rows[1:], "\n") + "\n", body + rows[0] + "\n", strings.Replace(body, rows[0], rows[1], 1)}
	for _, pair := range [][2]string{
		{"00:05:00", "00:05:01"}, {"00:05:00", "00:10:00"},
		{`"400"`, `"0400"`}, {`"400"`, `"0"`}, {`"400"`, `"1000000001"`}, {`"400"`, `400`},
		{`"slow":"0"`, `"slow":"401"`}, {`"slow":"0"`, `"slow":"-1"`},
		{`"34"`, `"NaN"`}, {`"34"`, `"+Inf"`}, {`"34"`, `"-1"`}, {`"34"`, `"86400001"`},
		{`"p95":"34"`, `"p95":"24","p95":"34"`}, {`"p95":"34"`, `"raw":"x","p95":"34"`},
	} {
		bad = append(bad, strings.Replace(body, pair[0], pair[1], 1))
	}
	for i, raw := range bad {
		if peak, err := detectBurst([]byte(raw), start, start.Add(5*time.Minute)); err == nil || peak != nil {
			t.Errorf("invalid evidence %d accepted", i)
		}
	}
	for _, d := range []time.Duration{0, 30 * time.Second, 5*time.Minute + time.Second, 6 * time.Minute} {
		if _, err := detectBurst([]byte(body), start, start.Add(d)); err == nil {
			t.Errorf("accepted %v", d)
		}
	}
}

func TestBurstSliceTrafficAndFinalBoundary(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 5, 0, 0, time.UTC)
	rows := burstTestRows(start, 200, 20, nil)[:12]
	// Counts grow tenfold in the last half-minute at an unchanged rate.
	more := burstTestRows(start, 2000, 200, nil)
	copy(rows[6:], more[6:12])
	detect := func() (*burstPeak, error) {
		return detectBurst([]byte(strings.Join(rows, "\n")+"\n"), start, start.Add(time.Minute))
	}
	if peak, err := detect(); peak != nil || err != nil {
		t.Fatalf("same rate but higher throughput, got %+v %v", peak, err)
	}
	// A higher rate at the end is detectable. Equal peaks use the first slice.
	copy(rows[:6], burstTestRows(start, 200, 1, nil)[:6])
	peak, err := detect()
	if err != nil || peak == nil || !peak.Start.Equal(start.Add(30*time.Second)) || !peak.End.Equal(start.Add(time.Minute)) || !peak.Peak.Equal(peak.Start) {
		t.Fatalf("last possible interval, got %+v %v", peak, err)
	}
}
