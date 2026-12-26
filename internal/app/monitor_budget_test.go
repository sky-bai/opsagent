package app

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestMonitorBudgetAdmission(t *testing.T) {
	var b monitorBudget
	ctx := context.Background()
	for _, tc := range [][2]int{{0, 64}, {101, 64}, {1, 63}, {1, 4097}} {
		if got := b.reserve(ctx, "event", tc[0], tc[1]); got != "invalid" {
			t.Fatal(tc, got)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if got := b.reserve(cancelled, "event", 1, 64); got != "cancelled" {
		t.Fatal(got)
	}
	if got := b.reserve(ctx, "event", 1, 64); got != "" {
		t.Fatal(got)
	}
	pending := b.snapshot(1, 64)
	b.finish(nil)
	if got := b.reserve(ctx, "event", 1, 64); got != "duplicate" {
		t.Fatal(got)
	}
	if got := b.reserve(ctx, "other", 1, 64); got != "budget" {
		t.Fatal(got)
	}
	if pending.InFlight != 1 || pending.UnknownRequests != 0 || pending.Remaining != 0 {
		t.Fatal(pending)
	}
	stats := b.snapshot(1, 64)
	if *stats != (monitorBudgetStats{Limit: 1, MaxOutputTokens: 64, Attempts: 1, UnknownRequests: 1}) {
		t.Fatal(stats)
	}
	encoded, err := json.Marshal(stats)
	if err != nil || strings.Contains(string(encoded), "event") || !strings.Contains(string(encoded), `"unknown_requests":1`) {
		t.Fatal(string(encoded), err)
	}
}

func TestMonitorBudgetKnownUsage(t *testing.T) {
	var b monitorBudget
	for _, u := range []*cloudUsage{
		{Prompt: 5, Completion: 3, Total: 8},
		nil,
		{},
		{Prompt: -1, Completion: 5, Total: 4},
		{Prompt: 6, Completion: -1, Total: 5},
		{Prompt: 2, Total: 1},
		{Prompt: 2, Completion: 2, Total: 3},
		{Prompt: math.MaxInt, Completion: 1, Total: math.MinInt},
		{Prompt: math.MaxInt, Total: math.MaxInt},
		{Prompt: 2, Total: 2},
	} {
		if got := b.reserve(context.Background(), "", 100, 1024); got != "" {
			t.Fatal(got)
		}
		b.finish(u)
	}
	b.finish(nil) // no unpaired request remains
	want := monitorBudgetStats{Limit: 100, MaxOutputTokens: 1024, Attempts: 10, Remaining: 90,
		KnownRequests: 2, UnknownRequests: 8, PromptTokens: 7, CompletionTokens: 3, TotalTokens: 10}
	if got := b.snapshot(100, 1024); *got != want {
		t.Fatalf("got %+v, want %+v", *got, want)
	}
}

func TestMonitorBudgetConcurrent(t *testing.T) {
	const limit = 20
	var b monitorBudget
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 300; i++ {
		wg.Add(1)
		go func(event string) {
			defer wg.Done()
			<-start
			switch reason := b.reserve(context.Background(), event, limit, 128); reason {
			case "":
				s := b.snapshot(limit, 128)
				if s.Attempts+s.Remaining != limit || s.Attempts != s.KnownRequests+s.InFlight || s.InFlight < 1 {
					t.Errorf("inconsistent snapshot %+v", *s)
				}
				b.finish(&cloudUsage{Prompt: 3, Completion: 1, Total: 4})
			case "duplicate", "budget":
			default:
				t.Errorf("unexpected denial %q", reason)
			}
		}(strconv.Itoa(i % 50))
	}
	close(start)
	wg.Wait()
	s := b.snapshot(limit, 128)
	if s.Attempts != limit || s.KnownRequests != limit || s.TotalTokens != 4*limit ||
		s.InFlight != 0 || s.Remaining != 0 || len(b.seen) != limit {
		t.Fatal(s, len(b.seen))
	}
}
