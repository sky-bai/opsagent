package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/sky-bai/opsagent/pkg/victorialogs"
	"os"
	"slices"
	"time"
)

var errProbe = errors.New("请检查补查范围，仅支持无附加证据的单个事件、已完成的短窗口、固定聚类和可信只读采集器")

type probeRequest struct {
	Source string    `json:"source"`
	Kind   string    `json:"kind"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	Limit  int       `json:"limit"`
	Query  string    `json:"query"`
}

type probeSummary struct {
	Window      time.Time `json:"window_end"`
	Status      string    `json:"status"`
	Reads       int       `json:"reads"`
	Sampled     int       `json:"sampled"`
	Truncated   bool      `json:"truncated"`
	Distinct    int       `json:"distinct_traces"`
	RequestGaps int       `json:"request_gaps"`
	SpanGaps    int       `json:"span_gaps"`
}

type caseProbe struct {
	config    patternSource
	collector string
	spec      victorialogs.Probe
	expected  int
	result    *investigationResult
	summary   *probeSummary
	requests  []blastRequest
	ids       map[string]int
}

func (r *investigationReport) bindProbe(o investigationOptions, d investigationFile) error {
	if o.probeConfig == "" && o.collector == "" {
		return nil
	}
	if o.focus == "" || o.notice != "" || o.probeConfig == "" || r.Minutes > 5 || o.collector != "" && !validFleetCollector(o.collector) {
		return errProbe
	}
	cfg, err := readExport(o.probeConfig, readCollection[collectionConfig])
	if err != nil || cfg.Minutes != r.Minutes || !cfg.End.Equal(r.End) {
		return errProbe
	}
	if _, err := cfg.plan(); err != nil {
		return errProbe
	}
	for i := range r.Cases {
		c := &r.Cases[i]
		if c.ID != o.focus {
			continue
		}
		e := c.Episode
		for _, a := range d.Cases {
			if a.Start.Equal(e.Start) && a.Source == e.Source && a.Service == e.Service && a.Fingerprint == e.Fingerprint {
				return errProbe
			}
		}
		var last episodeStep
		for _, s := range e.Steps {
			if s.Errors > 0 {
				last = s
			}
		}
		interval := time.Duration(r.Minutes) * time.Minute
		if last.Errors <= 0 || !last.End.After(cfg.End.Add(-time.Duration(cfg.Windows)*interval)) {
			return errProbe
		}
		for _, cfgSource := range cfg.Sources {
			if cfgSource.Source != e.Source || !cfgSource.Clusters {
				continue
			}
			if cfgSource.ServiceField == "" {
				cfgSource.ServiceField = "service"
			}
			spec := victorialogs.Probe{Start: last.End.Add(-interval), End: last.End, Service: e.Service, Pattern: e.Fingerprint, Kind: "errors"}
			if _, _, err := cfgSource.Projection(spec); err != nil {
				return errProbe
			}
			if o.collector == "" && o.review != "preview" {
				prefix := "OPSAGENT_VL_" + cfgSource.Profile
				cfgSource.Endpoint = os.Getenv(prefix + "_URL")
				cfgSource.Token = os.Getenv(prefix + "_TOKEN")
				if cfgSource.Validate() != nil {
					return errProbe
				}
			}
			c.Probe = &probeSummary{Window: last.End, Status: "not_selected"}
			c.probe = &caseProbe{config: cfgSource, collector: o.collector, spec: spec, expected: last.Errors, result: c, summary: c.Probe}
			return nil
		}
	}
	return errProbe
}

// The only cross-process input is a locally built fixed query. Raw projected
// IDs are used for one join in memory, never retained in the public report.
func (p *caseProbe) rows(ctx context.Context, kind string, traces []string) ([]map[string]string, error) {
	if ctx.Err() != nil || p.summary.Reads >= 3 {
		return nil, errProbe
	}
	spec := p.spec
	spec.Kind, spec.Traces = kind, traces
	query, n, err := p.config.Projection(spec)
	if err != nil {
		return nil, errProbe
	}
	p.summary.Reads++
	var raw []byte
	if p.collector != "" {
		raw, err = runFleetCollector(ctx, p.collector, probeRequest{p.config.Source, kind, spec.Start, spec.End, n, query})
	} else {
		raw, err = p.config.ReadProjection(ctx, spec)
	}
	if err != nil || ctx.Err() != nil || len(raw) > 0 && raw[len(raw)-1] != '\n' {
		return nil, errProbe
	}
	if len(raw) == 0 {
		return nil, nil
	}
	lines := bytes.Split(bytes.TrimSuffix(raw, []byte{'\n'}), []byte{'\n'})
	if len(lines) > n || kind != "errors" && len(lines) == n {
		return nil, errProbe
	}
	allowed := []string{"_time", "trace_id", "traceid"}
	switch kind {
	case "requests":
		allowed = append(allowed, "entry_route", "entry_outcome")
	case "dependencies":
		allowed = append(allowed, p.config.ServiceField, "span_id", "parent_span_id", "span_status")
	}
	var result []map[string]string
	for _, line := range lines {
		var row map[string]string
		if len(line) > 4096 || decodeLocalDocument(line, &row, 2, false) != nil {
			return nil, errProbe
		}
		for k := range row {
			if !slices.Contains(allowed, k) {
				return nil, errProbe
			}
		}
		t, err := time.Parse(time.RFC3339Nano, row["_time"])
		if err != nil || t.Before(spec.Start) || !t.Before(spec.End) {
			return nil, errProbe
		}
		a, b := row["trace_id"], row["traceid"]
		if a != "" && b != "" && a != b {
			return nil, errProbe
		}
		if a == "" {
			a = b
		}
		if len(a) < 8 || !validRequestTrace(a) {
			a = ""
		}
		if kind != "errors" && !slices.Contains(traces, a) {
			return nil, errProbe
		}
		row["trace_id"] = a
		result = append(result, row)
	}
	return result, nil
}

func (p *caseProbe) lookup(ctx context.Context, kind string) toolObservation {
	s := p.summary
	missing := toolObservation{Status: "missing", Unknown: 1}
	s.Status = "unavailable"
	if kind == "requests" {
		rows, err := p.rows(ctx, "errors", nil)
		if err != nil || len(rows) != min(p.expected, 33) {
			return missing
		}
		s.Truncated = len(rows) > 32
		s.Sampled = min(len(rows), 32)
		var seeds, keys []string
		for _, r := range rows[:s.Sampled] {
			k := r["trace_id"]
			seeds = append(seeds, k)
			if k != "" && !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
		s.Distinct = len(keys)
		if len(keys) == 0 {
			s.Status = "no_trace"
			s.RequestGaps = s.Sampled
			missing.Unknown = s.Sampled
			return missing
		}
		rows, err = p.rows(ctx, "requests", keys)
		if err != nil {
			return missing
		}
		var entries []evidenceRequest
		for _, r := range rows {
			entries = append(entries, evidenceRequest{r["trace_id"], p.spec.Service, r["entry_route"], r["entry_outcome"]})
		}
		p.requests, p.ids, s.RequestGaps = linkRequests(p.spec.Service, seeds, entries)
		if len(p.ids) == 0 {
			s.Status = "no_entry"
			missing.Unknown = max(1, s.RequestGaps)
			return missing
		}
		b, err := analyzeBlast(p.spec.Service, blastEvidence{Requests: p.requests})
		if err != nil {
			p.ids = nil
			return missing
		}
		p.result.Impact = b
		s.Status = "requests"
		return probeObservation(b.Requests, b.Failed, s.RequestGaps, s.Truncated)
	}
	if kind != "dependencies" || len(p.ids) == 0 {
		return missing
	}
	keys := make([]string, 0, len(p.ids))
	for k := range p.ids {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	rows, err := p.rows(ctx, "dependencies", keys)
	if err != nil {
		return missing
	}
	var spans []evidenceSpan
	for _, r := range rows {
		name := r[p.config.ServiceField]
		if !slices.Contains(p.config.Services, name) || r["parent_span_id"] == "" {
			return missing
		}
		if r["parent_span_id"] == "root" {
			if name != p.spec.Service {
				return missing
			}
			r["parent_span_id"] = ""
		}
		status := r["span_status"]
		if status != "ok" && status != "failed" {
			status = "unknown"
		}
		spans = append(spans, evidenceSpan{r["trace_id"], r["span_id"], r["parent_span_id"], name, status})
	}
	calls, gaps := linkSpans(p.ids, spans)
	s.SpanGaps = gaps
	if len(calls) == 0 {
		s.Status = "no_chain"
		missing.Unknown = max(1, gaps)
		return missing
	}
	b, err := analyzeBlast(p.spec.Service, blastEvidence{Requests: p.requests, Calls: calls})
	if err != nil {
		return missing
	}
	p.result.Impact = b
	s.Status = "linked"
	failed := 0
	for _, edge := range b.Edges {
		failed += edge.Failed
	}
	return probeObservation(b.Calls, failed, max(b.Gaps, gaps), s.Truncated || s.RequestGaps > 0)
}

func probeObservation(n, failed, gaps int, partial bool) toolObservation {
	status := "observed"
	if partial || gaps > 0 {
		status = "partial"
	}
	return toolObservation{Status: status, Count: n, Failures: failed, Unknown: gaps}
}

func (p probeSummary) text() string {
	return fmt.Sprintf("补查仅覆盖 %s 结束的错误窗口，状态 %s，读取 %d 次，抽取 %d 行，截断 %t，独立追踪编号 %d 个，请求缺口 %d，链路缺口 %d。", p.Window.UTC().Format(time.RFC3339), p.Status, p.Reads, p.Sampled, p.Truncated, p.Distinct, p.RequestGaps, p.SpanGaps)
}
