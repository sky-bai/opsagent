package app

import (
	"cmp"
	"context"
	"slices"
	"time"
)

const terminalBatchLimit = 11

type terminalTarget struct {
	Service string `json:"service"`
	Source  string `json:"source"`
	Lines   int    `json:"lines"`
	Errors  int    `json:"errors"`
}

type terminalRequest struct {
	Schema   int              `json:"schema"`
	Start    time.Time        `json:"start"`
	End      time.Time        `json:"end"`
	Services []terminalTarget `json:"services"`
}

type terminalCoverage struct {
	Service string `json:"service"`
	Status  string `json:"status"`
}

type terminalCollection struct {
	Status    string             `json:"status"`
	Calls     int                `json:"calls"`
	Requested int                `json:"requested"`
	Returned  int                `json:"returned"`
	Skipped   int                `json:"skipped"`
	Coverage  []terminalCoverage `json:"coverage,omitempty"`
}

// Only observed errors trigger a lookup. Never let an incomplete label count
// consume the budget or compete with an eligible service. Priority is local
// to this batch, independent of model recommendations and fleet display order.
func (r fleetReport) terminalBatch() (terminalRequest, terminalCollection) {
	req := terminalRequest{Schema: 1, Start: r.End.UTC().Add(-time.Duration(r.Minutes) * time.Minute), End: r.End.UTC()}
	info := terminalCollection{Status: "idle"}
	for _, s := range r.Services {
		if len(s.Windows) == 0 {
			continue
		}
		w := s.Windows[len(s.Windows)-1]
		if w == nil || w.Errors == 0 {
			continue
		}
		if w.Labeled != w.Lines {
			info.Coverage = append(info.Coverage, terminalCoverage{Service: s.Service, Status: "skipped"})
			continue
		}
		req.Services = append(req.Services, terminalTarget{Service: s.Service, Source: s.Source, Lines: w.Lines, Errors: w.Errors})
	}
	slices.SortFunc(req.Services, func(a, b terminalTarget) int {
		return cmp.Or(cmp.Compare(b.Errors, a.Errors), cmp.Compare(a.Service, b.Service))
	})
	info.Requested = min(len(req.Services), terminalBatchLimit)
	for i, t := range req.Services {
		status := "missing"
		if i >= info.Requested {
			status = "skipped"
		}
		info.Coverage = append(info.Coverage, terminalCoverage{Service: t.Service, Status: status})
	}
	req.Services = req.Services[:info.Requested]
	info.Skipped = len(info.Coverage) - info.Requested
	return req, info
}

// All selected services share one process. A failed lookup must not suppress
// existing alerts, surface child diagnostics or count as negative evidence.
func (r fleetReport) collectTerminals(ctx context.Context, path string) (terminalDocument, terminalCollection) {
	req, info := r.terminalBatch()
	if info.Requested == 0 {
		return terminalDocument{}, info
	}
	info.Status = "unavailable"
	if ctx.Err() != nil || !validFleetCollector(path) {
		return terminalDocument{}, info
	}
	info.Calls = 1
	raw, err := runFleetCollector(ctx, path, req)
	if err != nil || ctx.Err() != nil {
		return terminalDocument{}, info
	}
	info.Status = "invalid"
	doc, err := r.parseTerminalDocument(raw)
	if err != nil || doc.Schema != req.Schema || !doc.Start.Equal(req.Start) || !doc.End.Equal(req.End) || len(doc.Streams) == 0 {
		return terminalDocument{}, info
	}
	want := make(map[string]string, len(req.Services))
	for _, t := range req.Services {
		want[t.Service] = t.Source
	}
	got := make(map[string]bool, len(want))
	for _, s := range doc.Streams {
		if source, ok := want[s.Service]; !ok || source != s.Source {
			return terminalDocument{}, info
		}
		got[s.Service] = true
	}
	// A service may legitimately report more than one scope. Count it once.
	info.Returned = len(got)
	info.Status = "complete"
	if info.Returned != info.Requested || info.Skipped != 0 {
		info.Status = "partial"
	}
	for i, c := range info.Coverage {
		if got[c.Service] {
			info.Coverage[i].Status = "returned"
		}
	}
	return doc, info
}
