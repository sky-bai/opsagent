package app

import (
	"context"
	"math"
	"sync"
)

// Each monitor retains at most 100 admitted event IDs, including failed
// requests. Restarting creates a fresh budget.
type monitorBudget struct {
	mu    sync.Mutex
	seen  map[string]struct{}
	stats monitorBudgetStats
}

type monitorBudgetStats struct {
	Limit            int `json:"limit"`
	Attempts         int `json:"attempts"`
	Remaining        int `json:"remaining"`
	MaxOutputTokens  int `json:"max_output_tokens"`
	KnownRequests    int `json:"known_requests"`
	UnknownRequests  int `json:"unknown_requests"`
	InFlight         int `json:"in_flight"`
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

func validRankLimits(limit, maxOutput int) bool {
	return limit >= 1 && limit <= 100 && maxOutput >= 64 && maxOutput <= 1024
}

// Reserve before sending. A successful reservation must be finished once,
// even on cancellation or transport failure. There are no refunds.
func (b *monitorBudget) reserve(ctx context.Context, eventID string, limit, maxOutput int) string {
	b.mu.Lock()
	defer b.mu.Unlock()

	if ctx.Err() != nil {
		return "cancelled"
	}
	if !validRankLimits(limit, maxOutput) {
		return "invalid"
	}
	if _, ok := b.seen[eventID]; ok {
		return "duplicate"
	}
	if b.stats.Attempts >= limit {
		return "budget"
	}
	if eventID != "" {
		if b.seen == nil {
			b.seen = make(map[string]struct{})
		}
		b.seen[eventID] = struct{}{}
	}
	b.stats.Attempts++
	b.stats.InFlight++
	return ""
}

func (b *monitorBudget) finish(usage *cloudUsage) {
	b.mu.Lock()
	defer b.mu.Unlock()

	s := &b.stats
	if s.InFlight == 0 {
		return
	}
	s.InFlight--
	// Compare via subtraction. Once total fits, both subtotals also fit.
	if usage == nil || usage.Prompt <= 0 || usage.Completion < 0 ||
		usage.Total < usage.Prompt || usage.Total-usage.Prompt != usage.Completion ||
		usage.Total > math.MaxInt-s.TotalTokens {
		s.UnknownRequests++
		return
	}
	s.KnownRequests++
	s.PromptTokens += usage.Prompt
	s.CompletionTokens += usage.Completion
	s.TotalTokens += usage.Total
}

// Copy under the same lock so later calls never mutate old incident reports.
func (b *monitorBudget) snapshot(limit, maxOutput int) *monitorBudgetStats {
	b.mu.Lock()
	defer b.mu.Unlock()

	s := b.stats
	s.Limit = limit
	s.MaxOutputTokens = maxOutput
	if limit > s.Attempts {
		s.Remaining = limit - s.Attempts
	}
	return &s
}
