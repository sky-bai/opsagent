// Package sdk runs read-only OpsAgent diagnostics in process. Only Collect
// calls an explicitly registered metric source. Diagnosis stays offline.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/sky-bai/opsagent/internal/app"
)

// ErrInvalidSnapshot indicates malformed or unsupported input, including snapshots
// larger than 64 KiB. Use errors.Is to check it.
var ErrInvalidSnapshot = errors.New("opsagent: invalid snapshot")

// Snapshot describes one service over a window starting at Start.
// Omit unavailable groups from Signals. Present groups must be complete.
// Baseline metrics refer to the immediately preceding window of equal length.
type Snapshot struct {
	Service string                    `json:"service"`
	Start   time.Time                 `json:"start"`
	Minutes int                       `json:"minutes"`
	Entry   string                    `json:"entry"`
	Signals map[string]map[string]int `json:"signals"`
}

// Report belongs to the caller. Status and Window are display text.
// Use Missing and Findings for programmatic decisions.
type Report struct {
	Service  string        `json:"service"`
	Window   string        `json:"window"`
	Status   string        `json:"status"`
	Evidence []Observation `json:"evidence"`
	Missing  []string      `json:"missing,omitempty"`
	Findings []Finding     `json:"findings,omitempty"`
}

// Observation is one step in execution order. Missing distinguishes absent data from zero.
type Observation struct {
	Tool    string         `json:"tool"`
	Values  map[string]int `json:"values,omitempty"`
	Missing bool           `json:"missing,omitempty"`
	Signals []string       `json:"signals,omitempty"`
}

// Finding is a hypothesis with supporting tools and a suggested verification step.
type Finding struct {
	Hypothesis string   `json:"hypothesis"`
	Sources    []string `json:"sources"`
	Verify     string   `json:"verify"`
}

// Client has immutable configuration. Its zero value supports offline diagnosis.
// Concurrent collection requires a concurrency-safe provider.
type Client struct {
	sources  *sourceSet
	apiP95MS int
}

// WithAPIP95ThresholdMS returns a new client that also flags API P95 at or
// above ms (1..1,000,000,000). It distinguishes one high window from two.
// The receiver, snapshot format and relative latency rule are unchanged.
func (c *Client) WithAPIP95ThresholdMS(ms int) (*Client, error) {
	if err := app.ValidateAPIP95Threshold(ms); err != nil {
		return nil, err
	}
	configured := *c
	configured.apiP95MS = ms
	return &configured, nil
}

// New creates an offline client. It opens no connections.
func New() *Client { return &Client{} }

// Diagnose runs the rules on a Go snapshot. Do not mutate input maps during the call.
// The encoded snapshot must fit in 64 KiB. Use DiagnoseJSON for untrusted JSON.
func (c *Client) Diagnose(ctx context.Context, snapshot Snapshot) (Report, error) {
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return Report{}, ErrInvalidSnapshot
	}
	return c.DiagnoseJSON(ctx, raw)
}

// DiagnoseJSON validates the original JSON, including duplicate keys and nulls.
// Both methods return a zero Report on error and preserve context cancellation.
// Missing evidence in a valid snapshot is reported in Report.Missing.
func (c *Client) DiagnoseJSON(ctx context.Context, raw []byte) (Report, error) {
	r, err := app.DiagnoseSnapshot(ctx, raw, c.apiP95MS)
	if errors.Is(err, app.ErrInvalidSnapshot) {
		return Report{}, ErrInvalidSnapshot
	}
	if err != nil {
		return Report{}, err
	}
	// Each diagnosis produces a fresh report. Transfer its data to the caller
	// without exposing internal types, planner decisions or transport metadata.
	out := Report{Service: r.Service, Window: r.Window, Status: r.Status, Missing: r.Missing}
	for _, o := range r.Evidence {
		out.Evidence = append(out.Evidence, Observation{Tool: o.Tool, Values: o.Values, Missing: o.Missing, Signals: o.Signals})
	}
	for _, f := range r.Findings {
		out.Findings = append(out.Findings, Finding{Hypothesis: f.Hypothesis, Sources: f.Sources, Verify: f.Verify})
	}
	return out, nil
}
