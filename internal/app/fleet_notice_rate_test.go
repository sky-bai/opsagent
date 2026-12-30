package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// End advances by five minutes per slot. Delivery limits must instead use
// the independent wall clock supplied by each test, including on replays.
func noticeRateStep(t *testing.T, path string, slot int, name string, prev, current int, now time.Time, want string) string {
	t.Helper()
	window := func(n int) *fleetWindow { return &fleetWindow{Lines: 100, Labeled: 100, Errors: n} }
	r := noticeFlowReport(slot, window(prev), window(current))
	r.Services[0].Service = name
	r.Trends = analyzeFleetTrends(r)
	calls := 0
	var body string
	got, err := r.deliverNoticeAt(context.Background(), path, func(_ context.Context, text string) error {
		calls++
		body = text
		if want == "failed" {
			return errors.New("ambiguous delivery")
		}
		return nil
	}, now)
	expected := 0
	if want == "sent" || want == "failed" {
		expected = 1
	}
	if got.Status != want || calls != expected || (err != nil) != (want == "failed") {
		t.Fatalf("slot %d, %s: got %s, %d sends, error %v; want %s, %d sends", slot, now, got.Status, calls, err, want, expected)
	}
	return body
}

func TestFleetNoticeRateDailySharedBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		status := "sent"
		if i == 2 {
			status = "failed"
		}
		noticeRateStep(t, path, i, fmt.Sprintf("svc%d", i), 25, 25, start.Add(time.Duration(i)*30*time.Minute), status)
	}
	// The fifth attempt is at 22:00 in Beijing. Only urgent traffic may use the last slot.
	noticeRateStep(t, path, 6, "other", 25, 25, start.Add(150*time.Minute-time.Second), "cooldown")
	noticeRateStep(t, path, 7, "other", 25, 25, start.Add(3*time.Hour), "daily_limit")
	noticeRateStep(t, path, 8, "other", 25, 25, start.Add(4*time.Hour-time.Second), "daily_limit")
	noticeRateStep(t, path, 9, "other", 25, 25, start.Add(4*time.Hour), "sent")
}

func TestFleetNoticeRateMidnightFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	start := time.Date(2026, 1, 1, 15, 55, 0, 0, time.UTC)
	noticeRateStep(t, path, 0, "api", 25, 25, start, "failed")
	noticeRateStep(t, path, 0, "api", 25, 25, start.Add(time.Minute), "replayed")
	// Crossing midnight in Beijing cannot shorten the cooldown.
	noticeRateStep(t, path, 1, "cache", 25, 25, start.Add(5*time.Minute), "cooldown")
	noticeRateStep(t, path, 2, "api", 25, 25, start.Add(30*time.Minute-time.Second), "cooldown")
	body := noticeRateStep(t, path, 3, "api", 25, 25, start.Add(30*time.Minute), "sent")
	if strings.Contains(body, "cache") {
		t.Fatal("included an obsolete throttled alert")
	}
}

func TestFleetNoticeRateRecoveryRecheck(t *testing.T) {
	for _, relapse := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "state.json")
		start := time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)
		noticeRateStep(t, path, 0, "api", 25, 25, start, "sent")
		for slot := 1; slot <= 6; slot++ {
			prev, current := 0, 0
			if slot == 1 {
				prev = 25
			}
			status := "quiet"
			if slot >= 3 {
				status = "cooldown"
			}
			if slot == 6 {
				if relapse {
					current, status = 25, "quiet"
				} else {
					status = "sent"
				}
			}
			body := noticeRateStep(t, path, slot, "api", prev, current, start.Add(time.Duration(slot)*5*time.Minute), status)
			if status == "sent" && !strings.Contains(body, "恢复 api") {
				t.Fatal("missing confirmed recovery")
			}
		}
	}
}

func TestFleetNoticeRateNoStaleOpening(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	start := time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)
	noticeRateStep(t, path, 0, "api", 25, 25, start, "sent")
	noticeRateStep(t, path, 1, "other", 25, 25, start.Add(5*time.Minute), "cooldown")
	for i := 2; i <= 6; i++ {
		noticeRateStep(t, path, i, "other", 0, 0, start.Add(time.Duration(i)*5*time.Minute), "quiet")
	}
}
