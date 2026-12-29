package app

import (
	"fmt"
	"io"
	"time"
)

// One service in the final window. The adapter supplies only aggregate counts.
// Evidence is deliberately kept out of the model and the ordinary fleet report.
type noticeEvidence struct {
	Schema     int       `json:"schema"`
	Service    string    `json:"service"`
	Source     string    `json:"source"`
	End        time.Time `json:"end"`
	Minutes    int       `json:"minutes"`
	Lines      int       `json:"lines"`
	Errors     int       `json:"errors"`
	Canceled   int       `json:"canceled"`
	Critical   int       `json:"critical"`
	Traces     int       `json:"traces"`
	Matched    int       `json:"matched"`
	HTTP2xx    int       `json:"http_2xx"`
	Success    int       `json:"business_ok"`
	Nonzero    int       `json:"business_nonzero"`
	Slow       int       `json:"slow"`
	Requests   int       `json:"requests"`
	HTTP5xx    int       `json:"http_5xx"`
	P95        int       `json:"p95_ms"`
	History    int       `json:"baseline_windows"`
	BaseErrors int64     `json:"baseline_errors"`
	BaseLines  int64     `json:"baseline_lines"`
	BaseP95    int       `json:"baseline_p95_ms"`
}

func parseNoticeEvidence(r io.Reader) (noticeEvidence, error) {
	// Missing counters, especially zero-valued guards, cannot prove safety.
	e := noticeEvidence{Critical: -1, Slow: -1, HTTP5xx: -1, P95: -1, HTTP2xx: -1, Nonzero: -1, Success: -1, Canceled: -1, BaseErrors: -1}
	raw, err := io.ReadAll(io.LimitReader(r, 4097))
	if err != nil || len(raw) > 4096 || decodePolicy(raw, &e) != nil || e.Schema != 1 ||
		e.Errors < 1 || e.Errors > e.Lines || e.Lines > 1_000_000_000 || e.Canceled < 0 || e.Critical < 0 || e.Critical > e.Errors || e.Canceled > e.Errors-e.Critical ||
		e.Traces < 1 || e.Traces > e.Errors || e.Matched < 1 || e.Matched > e.Traces || e.HTTP2xx < 0 || e.HTTP2xx > e.Matched ||
		e.Success < 0 || e.Nonzero < 0 || e.Success > e.Matched-e.Nonzero || e.Slow < 0 || e.Slow > e.Matched ||
		e.Requests < e.Matched || e.Requests > e.Lines || e.HTTP5xx < 0 || e.HTTP5xx > e.Requests-e.HTTP2xx || e.P95 < 0 || e.P95 > 86400000 ||
		e.History < 1 || e.History > 12 || e.BaseLines < 1 || e.BaseLines > int64(e.History)*1_000_000_000 ||
		e.BaseErrors < 0 || e.BaseErrors > e.BaseLines || e.BaseP95 <= 0 || e.BaseP95 > 86400000 {
		return noticeEvidence{}, errPolicy
	}
	return e, nil
}

type noticeDecision struct {
	Service string `json:"service"`
	Reason  string `json:"reason"`
	Summary string `json:"summary"`
}

func (r fleetReport) assessNotice(path string) *noticeDecision {
	e, err := readExport(path, parseNoticeEvidence)
	if err != nil || !e.End.Equal(r.End) || e.Minutes != r.Minutes {
		return &noticeDecision{Reason: "unavailable"}
	}
	for i, t := range analyzeFleetTrends(r) {
		s := r.Services[i]
		if e.Service != s.Service || e.Source != s.Source || t.Current == nil || e.Lines != t.Current.Lines || e.Errors != t.Latest {
			continue
		}
		d := &noticeDecision{Service: s.Service, Reason: "keep"}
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
	return &noticeDecision{Reason: "unavailable"}
}
