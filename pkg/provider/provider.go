// Package provider defines the read-only, single-window contract for OpsAgent
// metric sources. Implementations translate native field names and units.
package provider

import (
	"context"
	"time"
)

// Query requests one service and a half-open interval [Start, End).
type Query struct {
	Service string    `json:"service"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
}

// Window must identify the actual service and interval returned by the source.
// Do not relabel stale data with the requested Query. Supply native window
// aggregates in OpsAgent units without previous_* fields. Omit absent groups.
// The SDK requests a separate window when baseline values are needed.
type Window struct {
	Query
	Metrics map[string]map[string]int `json:"metrics"`
}

// Provider reads a single window. Fetch must respect ctx, support concurrent
// calls when shared, and not mutate returned maps after returning.
// Return an error if the read fails, not a fabricated window of zeros.
type Provider interface {
	Fetch(ctx context.Context, q Query) (Window, error)
}
