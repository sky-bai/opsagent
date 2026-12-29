package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func noticeFlowReport(slot int, before, latest *fleetWindow) fleetReport {
	data := fleetExport{
		Schema:  1,
		Start:   time.Date(2026, 1, 1, 0, 5*slot, 0, 0, time.UTC),
		Minutes: 5,
		Services: []fleetSeries{{
			Service: "api", Source: "private-source", Windows: []*fleetWindow{before, latest},
		}},
	}
	r := data.analyze()
	r.Trends = analyzeFleetTrends(r)
	return r
}

func TestFleetNoticeFlowLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	ok := &fleetWindow{Lines: 100, Labeled: 100}
	few := &fleetWindow{Lines: 100, Labeled: 100, Errors: 2}
	bad := &fleetWindow{Lines: 100, Labeled: 100, Errors: 20}
	drop := &fleetWindow{Lines: 20, Labeled: 20}
	partial := &fleetWindow{Lines: 100, Labeled: 99}
	for _, step := range []struct {
		slot           int
		before, latest *fleetWindow
		want           string
	}{
		{0, ok, few, "quiet"},
		{1, few, bad, "sent"},
		{1, few, bad, "replayed"},
		{0, ok, few, "replayed"},
		{2, bad, bad, "quiet"},
		{3, bad, ok, "quiet"},
		{4, ok, ok, "quiet"},
		{5, ok, nil, "quiet"},
		{6, nil, ok, "quiet"},
		{7, ok, ok, "quiet"},
		{8, ok, partial, "quiet"},
		{9, partial, ok, "quiet"},
		{10, ok, ok, "quiet"},
		{11, ok, drop, "quiet"},
		{12, drop, ok, "quiet"},
		{13, ok, ok, "quiet"},
		// A skipped export cannot complete a recovery streak.
		{15, ok, ok, "quiet"},
		{16, ok, ok, "quiet"},
		{17, ok, ok, "sent"},
		{18, ok, ok, "quiet"},
		{19, ok, bad, "sent"},
	} {
		n := 0
		send := func(_ context.Context, text string) error {
			n++
			if !strings.Contains(text, "api") || strings.Contains(text, "private-source") {
				t.Fatalf("unexpected alias or source at slot %d: %q", step.slot, text)
			}
			return nil
		}
		r := noticeFlowReport(step.slot, step.before, step.latest)
		got, err := r.deliverNoticeAt(context.Background(), path, send, r.End.Add(time.Duration(step.slot)*time.Hour))
		if got.Status == "sent" && (got.Opened+got.Recovered != 1 || (got.Recovered == 1) != (step.slot == 17)) {
			t.Fatalf("slot %d: opened %d, recovered %d", step.slot, got.Opened, got.Recovered)
		}
		if err != nil || got.Status != step.want || n > 1 || (step.want == "sent") != (n == 1) {
			t.Fatalf("slot %d: status %q, calls %d, err %v, want %q", step.slot, got.Status, n, err, step.want)
		}
	}
}

func TestFleetNoticeFlowTriggers(t *testing.T) {
	for _, tc := range []struct{ prev, current int }{
		{19, 20}, // Absolute count, with a low proportion.
		{0, 5},   // Spike.
		{5, 5},   // Sustained high proportion.
	} {
		lines := 100
		if tc.current == 20 {
			lines = 10000
		}
		window := func(n int) *fleetWindow {
			return &fleetWindow{Lines: lines, Labeled: lines, Errors: n}
		}
		r := noticeFlowReport(0, window(tc.prev), window(tc.current))
		n := 0
		got, err := r.deliverNotice(context.Background(), filepath.Join(t.TempDir(), "state.json"), func(context.Context, string) error {
			n++
			return nil
		})
		if err != nil || got.Status != "sent" || n != 1 {
			t.Fatalf("%+v: status %q, calls %d, err %v", tc, got.Status, n, err)
		}
	}
}

func TestFleetNoticeFlowBatchBound(t *testing.T) {
	r := noticeFlowReport(0, nil, &fleetWindow{Lines: 100, Labeled: 100, Errors: 30})
	for i := 1; i < 256; i++ {
		s := r.Services[0]
		s.Service = fmt.Sprintf("svc%03d%s", i, strings.Repeat("x", 57))
		r.Services = append(r.Services, s)
	}
	r.Trends = analyzeFleetTrends(r)
	path := filepath.Join(t.TempDir(), "state.json")
	n := 0
	got, err := r.deliverNotice(context.Background(), path, func(_ context.Context, text string) error {
		n++
		if len(text) > 2048 || !utf8.ValidString(text) || !strings.Contains(text, "256") || strings.Contains(text, "private-source") {
			t.Errorf("invalid batch, %d bytes", len(text))
		}
		return nil
	})
	if err != nil || got.Status != "sent" || got.Opened != 256 || n != 1 {
		t.Fatalf("status %q, calls %d, err %v", got.Status, n, err)
	}
}

func TestFleetNoticeFlowDeliveryFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	bad := &fleetWindow{Lines: 100, Labeled: 100, Errors: 25}
	const marker = "fake-sensitive-token"
	n := 0
	send := func(context.Context, string) error {
		n++
		if n == 1 {
			return errors.New("request failed: access_token=" + marker)
		}
		return nil
	}
	ctx := context.Background()
	r := noticeFlowReport(0, bad, bad)
	got, err := r.deliverNoticeAt(ctx, path, send, r.End)
	if got.Status != "failed" || err == nil || n != 1 {
		t.Fatalf("status %q, calls %d, missing error %v", got.Status, n, err == nil)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil || strings.Contains(fmt.Sprint(got, err, string(data)), marker) {
		t.Fatal("delivery failure leaked credentials or lost replay state")
	}
	if again, err := r.deliverNotice(ctx, path, send); err != nil || again.Status != "replayed" || n != 1 {
		t.Fatalf("same window retried: status %q, calls %d, err %v", again.Status, n, err)
	}
	next := noticeFlowReport(1, bad, bad)
	if got, err := next.deliverNoticeAt(ctx, path, send, r.End.Add(30*time.Minute)); err != nil || got.Status != "sent" || n != 2 {
		t.Fatalf("new window lost: status %q, calls %d, err %v", got.Status, n, err)
	}
}
