package app

import (
	"io"
	"time"
)

// A trusted review worker can share a single decision, without passing its
// credentials, prompt, response, or evidence IDs to the notification worker.
type noticeAdvice struct {
	Schema     int          `json:"schema"`
	End        time.Time    `json:"end"`
	Minutes    int          `json:"minutes"`
	Service    string       `json:"service"`
	Source     string       `json:"source"`
	Current    *fleetWindow `json:"current"`
	Trend      string       `json:"trend"`
	Hypothesis string       `json:"hypothesis"`
	Check      string       `json:"check"`
	Refute     string       `json:"refute"`
}

// Reconstruct from a locally eligible fact. A stale, unavailable or malformed
// handoff must never prevent ordinary delivery or affect other reports.
func (r *fleetReport) applyNoticeAdvice(path string) {
	r.noticeAdvice = nil
	v, err := readExport(path, func(rd io.Reader) (noticeAdvice, error) {
		var v noticeAdvice
		b, err := io.ReadAll(io.LimitReader(rd, 4097))
		if err != nil || len(b) > 4096 || decodePolicy(b, &v) != nil {
			return v, errPolicy
		}
		return v, nil
	})
	if err != nil || v.Schema != 1 || !v.End.Equal(r.End) || v.Minutes != r.Minutes || v.Current == nil {
		return
	}
	for _, s := range r.Services {
		if s.Service != v.Service || s.Source != v.Source || len(s.Windows) == 0 {
			continue
		}
		w := s.Windows[len(s.Windows)-1]
		if w == nil || *w != *v.Current {
			return
		}
		for _, f := range proposalFacts(*r, true) {
			if f.service != s.Service || f.Signal != "error_lines" || f.Trend != v.Trend || f.Count != w.Errors {
				continue
			}
			for _, o := range f.Options {
				if o.Hypothesis == v.Hypothesis && o.Check == v.Check && o.Refute == v.Refute {
					p := &fleetProposal{Source: "model", Gate: "replayed"}
					p.apply(f, o)
					r.noticeAdvice = p
					return
				}
			}
		}
		return
	}
}
