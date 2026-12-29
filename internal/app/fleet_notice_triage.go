package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// One service in the final window. The adapter supplies only aggregate counts.
// Evidence is deliberately kept out of the model and the ordinary fleet report.
type noticeCounts struct {
	Schema   int       `json:"schema"`
	Service  string    `json:"service"`
	Source   string    `json:"source"`
	End      time.Time `json:"end"`
	Minutes  int       `json:"minutes"`
	Lines    int       `json:"lines"`
	Errors   int       `json:"errors"`
	Canceled int       `json:"canceled"`
	Critical int       `json:"critical"`
	Traces   int       `json:"traces"`
}

type noticeEvidence struct {
	noticeCounts
	Matched    int   `json:"matched"`
	HTTP2xx    int   `json:"http_2xx"`
	Success    int   `json:"business_ok"`
	Nonzero    int   `json:"business_nonzero"`
	Slow       int   `json:"slow"`
	Requests   int   `json:"requests"`
	HTTP5xx    int   `json:"http_5xx"`
	P95        int   `json:"p95_ms"`
	History    int   `json:"baseline_windows"`
	BaseErrors int64 `json:"baseline_errors"`
	BaseLines  int64 `json:"baseline_lines"`
	BaseP95    int   `json:"baseline_p95_ms"`
}

// A log-only export has no verified business outcome. Its schema cannot
// carry HTTP fields, and it can never authorize suppression.
type noticePartial struct {
	noticeCounts
	Timeouts int `json:"timeouts"`
	Traced   int `json:"traced"`
}

func (e noticeCounts) matches(r fleetReport, s fleetFinding, t fleetTrend) bool {
	return e.Service == s.Service && e.Source == s.Source && e.End.Equal(r.End) && e.Minutes == r.Minutes &&
		t.Current != nil && e.Lines == t.Current.Lines && e.Errors > 0 && e.Errors == t.Latest &&
		e.Canceled >= 0 && e.Critical >= 0 && e.Critical <= e.Errors && e.Canceled <= e.Errors-e.Critical &&
		e.Traces >= 0 && e.Traces <= e.Errors
}

type noticeDecision struct {
	critical bool
	Results  *noticeResults `json:"results,omitempty"`
	Service  string         `json:"service"`
	Reason   string         `json:"reason"`
	Summary  string         `json:"summary"`
}

type noticeBatch struct {
	single    bool
	byService map[string]json.RawMessage
}

func readNoticeBatch(r io.Reader) (noticeBatch, error) {
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(raw) > limit {
		return noticeBatch{}, errPolicy
	}
	data := bytes.TrimSpace(raw)
	b := noticeBatch{single: bytes.HasPrefix(data, []byte("{")), byService: make(map[string]json.RawMessage)}
	if !json.Valid(raw) || b.single && len(raw) > 4096 {
		return noticeBatch{}, errPolicy
	}
	if b.single {
		data = append(append([]byte{'['}, data...), ']')
	}
	if !bytes.HasPrefix(data, []byte("[")) {
		return noticeBatch{}, errPolicy
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if _, err := dec.Token(); err != nil || !dec.More() {
		return noticeBatch{}, errPolicy
	}
	for i := 0; dec.More(); i++ {
		var item json.RawMessage
		if i >= 256 || dec.Decode(&item) != nil {
			return noticeBatch{}, errPolicy
		}
		// Resolve identity before checking schema or freshness. A stale or
		// malformed second record must not let the first one silence a service.
		if len(item) == 0 || item[0] != '{' {
			continue
		}
		var fields map[string]json.RawMessage
		if decodeLocalDocument(item, &fields, 4, true) != nil {
			return noticeBatch{}, errPolicy
		}
		var name string
		if json.Unmarshal(fields["service"], &name) != nil || name == "" {
			continue
		}
		if _, dup := b.byService[name]; dup || len(item) > 4096 {
			item = nil
		}
		b.byService[name] = item
	}
	return b, nil
}

func (r *fleetReport) assessNotices(path string) {
	b, err := readExport(path, readNoticeBatch)
	if err != nil || b.single {
		r.noticeCheck = &noticeDecision{Reason: "unavailable"}
	}
	if err != nil {
		return
	}
	for i, t := range analyzeFleetTrends(*r) {
		s := r.Services[i]
		raw := b.byService[s.Service]
		if len(raw) == 0 {
			continue
		}
		d := r.assessEvidence(raw, s, t, !b.single)
		if d == nil {
			continue
		}
		if b.single {
			r.noticeCheck = d
			return
		}
		r.noticeChecks = append(r.noticeChecks, d)
	}
}

func (r fleetReport) checkFor(name string) *noticeDecision {
	if d := r.noticeCheck; d != nil && d.Service == name {
		return d
	}
	for _, d := range r.noticeChecks {
		if d.Service == name {
			return d
		}
	}
	return nil
}

func (r fleetReport) assessEvidence(raw []byte, s fleetFinding, t fleetTrend, batch bool) *noticeDecision {
	// Missing zero-valued guards cannot prove safety.
	counts := noticeCounts{Critical: -1, Canceled: -1, Traces: -1}
	var kind struct {
		Schema int `json:"schema"`
	}
	if json.Unmarshal(raw, &kind) != nil {
		return nil
	}
	if batch && (kind.Schema == 2 || kind.Schema == 3) {
		p := noticePartial{noticeCounts: counts, Timeouts: -1, Traced: -1}
		var result noticeResultEvidence
		if kind.Schema == 3 {
			result.noticePartial = p
			if decodePolicy(raw, &result) != nil {
				return nil
			}
			p = result.noticePartial
		} else if decodePolicy(raw, &p) != nil {
			return nil
		}
		if !p.matches(r, s, t) || p.Timeouts < 0 || p.Timeouts > p.Errors-p.Canceled-p.Critical ||
			p.Traced < p.Traces || p.Traced > p.Errors || (p.Traces == 0) != (p.Traced == 0) {
			return nil
		}
		if kind.Schema == 3 {
			return r.assessResults(result)
		}
		return &noticeDecision{critical: p.Critical > 0, Service: s.Service, Reason: "partial", Summary: fmt.Sprintf(
			"取消 %d 行，超时 %d 行，严重错误 %d 行，其他 %d 行。%d 行有跟踪编号，去重后 %d 个。业务结果未核实。",
			p.Canceled, p.Timeouts, p.Critical, p.Errors-p.Canceled-p.Timeouts-p.Critical, p.Traced, p.Traces)}
	}
	e := noticeEvidence{noticeCounts: counts, Slow: -1, HTTP5xx: -1, P95: -1, HTTP2xx: -1, Nonzero: -1, Success: -1, BaseErrors: -1}
	if decodePolicy(raw, &e) != nil || e.Schema != 1 || !e.matches(r, s, t) ||
		e.Traces < 1 || e.Matched < 1 || e.Matched > e.Traces || e.HTTP2xx < 0 || e.HTTP2xx > e.Matched ||
		e.Success < 0 || e.Nonzero < 0 || e.Success > e.Matched-e.Nonzero || e.Slow < 0 || e.Slow > e.Matched ||
		e.Requests < e.Matched || e.Requests > e.Lines || e.HTTP5xx < 0 || e.HTTP5xx > e.Requests-e.HTTP2xx || e.P95 < 0 || e.P95 > 86400000 ||
		e.History < 1 || e.History > 12 || e.BaseLines < 1 || e.BaseLines > int64(e.History)*1_000_000_000 ||
		e.BaseErrors < 0 || e.BaseErrors > e.BaseLines || e.BaseP95 <= 0 || e.BaseP95 > 86400000 {
		return nil
	}
	d := &noticeDecision{critical: e.Critical > 0, Service: s.Service, Reason: "keep"}
	d.Summary = fmt.Sprintf("上下文取消 %d 行，关联 %d 个跟踪编号，HTTP 2xx %d 条。业务码非零 %d 条，未知 %d 条。", e.Canceled, e.Matched, e.HTTP2xx, e.Nonzero, e.Matched-e.Nonzero-e.Success)
	if e.Nonzero > 0 {
		d.Reason = "business_nonzero"
		d.Summary += "请核对业务返回码与取消来源。"
		return d
	}
	if t.Kind != "spike" || len(s.Windows) < 3 || e.Errors < 5 || e.Errors > 9 || int64(e.Errors)*1_000_000 > 30*int64(e.Lines) ||
		e.History < 6 || e.Canceled != e.Errors || e.Critical != 0 || e.Traces > 5 || e.Matched != e.Traces ||
		e.HTTP2xx != e.Traces || e.Success != e.Traces || e.Slow != 0 || e.Requests < 10000 || e.HTTP5xx != 0 ||
		e.P95 >= 500 || e.P95 > 2*e.BaseP95 {
		return d
	}
	var recentLines, recentErrors int64
	for _, w := range s.Windows[len(s.Windows)-3 : len(s.Windows)-1] {
		if w == nil || w.Lines < 20 || w.Labeled != w.Lines || w.Errors >= 5 {
			return d
		}
		recentLines += int64(w.Lines)
		recentErrors += int64(w.Errors)
	}
	// Check the preceding observations are covered. A zero baseline never qualifies.
	if e.BaseErrors == 0 || e.BaseErrors < recentErrors || e.BaseLines < recentLines || e.BaseLines-e.BaseErrors < recentLines-recentErrors {
		return d
	}
	// Use ceiling division so even a dense 12-window baseline cannot overflow.
	denominator := 4 * int64(e.Lines)
	minHistory := (int64(e.Errors)*e.BaseLines + denominator - 1) / denominator
	if e.BaseErrors < minHistory {
		return d
	}
	d.Reason = "isolated_cancellations"
	return d
}
