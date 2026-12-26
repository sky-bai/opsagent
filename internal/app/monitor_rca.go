package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
)

// Send only allowlisted metric names, numbers, age and duration. No service,
// instance, log lines, credentials, exact timestamps or local file names.
func (e incident) analysis() rcaInput {
	in := rcaInput{Entry: "monitor", Facts: map[string]string{}, Missing: e.Missing}
	for _, s := range e.Samples {
		metrics, _ := json.Marshal(s.Metrics)
		in.Facts[s.Source] = fmt.Sprintf("age_ms=%d span_ms=%d metrics=%s", e.At.Sub(s.End).Milliseconds(), s.End.Sub(s.Start).Milliseconds(), metrics)
	}
	for i, f := range e.Findings {
		in.Candidates = append(in.Candidates, hypothesis{ID: fmt.Sprintf("c%d", i+1), Question: f.Hypothesis, Support: f.Sources, Limit: "时间覆盖可能不同，需核对请求归属与时间。"})
	}
	return in
}

func (m *monitor) rank(ctx context.Context, e *incident) {
	if m.requests >= m.cfg.budget {
		e.AIStatus = "budget"
		return
	}
	m.requests++
	rt := m.transport
	if rt == nil {
		tr := &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10}
		defer tr.CloseIdleConnections()
		rt = tr
	}
	var run cloudRun
	data := e.analysis()
	choice, err := data.ask(ctx, os.Getenv(ollamaCloud.keyEnv), rt, &run, true)
	e.Usage = run.Usage
	e.AIStatus = "fallback"
	if err != nil {
		return
	}
	for i, c := range data.Candidates {
		switch c.ID {
		case choice.Primary:
			e.AI = &e.Findings[i]
		case choice.Alternative:
			e.Alternative = &e.Findings[i]
		}
	}
	e.AIStatus = "selected"
}
