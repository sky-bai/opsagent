package app

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"strings"
	"time"
)

var errEpisodeSeries = errors.New("请检查匿名指纹、窗口边界、计数及同一指纹的重复窗口是否一致")

// Each point is the end of one service/source window. Lines and Labeled are
// the exposure for the service; Errors and optional Failed are scoped to the
// fingerprint. Failed counts confirmed failed requests among the error lines.
type episodePoint struct {
	End     time.Time `json:"end"`
	Lines   int       `json:"lines"`
	Labeled int       `json:"labeled"`
	Errors  int       `json:"errors"`
	Failed  *int      `json:"failed,omitempty"`
}

// Fingerprint is a stable anonymous pattern alias supplied by the adapter.
// Repeated exports for the same composite identity are reconciled by End.
type episodeSeries struct {
	Service     string         `json:"service"`
	Source      string         `json:"source"`
	Fingerprint string         `json:"fingerprint"`
	Windows     []episodePoint `json:"windows"`
}

type caseEpisode struct {
	Service     string        `json:"service"`
	Source      string        `json:"source"`
	Fingerprint string        `json:"fingerprint"`
	Start       time.Time     `json:"start"`
	End         time.Time     `json:"end"`
	Errors      int           `json:"errors"`
	Recovered   bool          `json:"recovered"`
	Steps       []episodeStep `json:"steps"`
}

// State is opened, sustained, resumed, interrupted, clearing, recovered or
// recurred. Gap marks discontinuity before this observation. A missing window
// is never converted to a zero-count row. Escalation implies Eligible.
type episodeStep struct {
	End       time.Time `json:"end"`
	State     string    `json:"state"`
	Errors    int       `json:"errors"`
	Failed    *int      `json:"failed,omitempty"`
	Gap       bool      `json:"gap,omitempty"`
	Eligible  bool      `json:"eligible"`
	Escalated bool      `json:"escalated"`
}

// A missing errors field is not evidence of a clean window.
func (p *episodePoint) UnmarshalJSON(raw []byte) error {
	type point episodePoint
	v := point{Lines: -1, Labeled: -1, Errors: -1}
	if decodePolicy(raw, &v) != nil || !episodePoint(v).valid() {
		return errEpisodeSeries
	}
	*p = episodePoint(v)
	return nil
}

func (p episodePoint) valid() bool {
	t := p.End.UTC()
	return !t.IsZero() && t.Year() >= 1 && t.Year() <= 9999 && t.Equal(t.Truncate(time.Minute)) &&
		0 <= p.Errors && p.Errors <= p.Labeled && p.Labeled <= p.Lines && p.Lines <= 1_000_000_000 &&
		(p.Failed == nil || *p.Failed >= 0 && *p.Failed <= p.Errors)
}

func (p episodePoint) sameCounts(q episodePoint) bool {
	return p.Lines == q.Lines && p.Labeled == q.Labeled && p.Errors == q.Errors &&
		(p.Failed == q.Failed || p.Failed != nil && q.Failed != nil && *p.Failed == *q.Failed)
}

func (p episodePoint) complete() bool { return p.Lines >= 20 && p.Lines == p.Labeled }

// Windows may overlap across exports. Sort by the full identity before
// reconciling repeated windows. No index or external identifier is a group key.
func trackEpisodes(in []episodeSeries, minutes int) ([]caseEpisode, error) {
	if minutes < 1 || minutes > 60 || len(in) == 0 || len(in) > 1024 {
		return nil, errEpisodeSeries
	}
	type identity struct{ service, source, fingerprint string }
	byKey := make(map[identity][]episodePoint)
	keys := []identity{}
	total := 0
	for _, s := range in {
		if !servicePattern.MatchString(s.Service) || !servicePattern.MatchString(s.Source) ||
			!fleetFingerprint.MatchString(s.Fingerprint) || len(s.Windows) == 0 || len(s.Windows) > 100_000-total {
			return nil, errEpisodeSeries
		}
		id := identity{s.Service, s.Source, s.Fingerprint}
		if _, ok := byKey[id]; !ok {
			keys = append(keys, id)
		}
		for _, p := range s.Windows {
			if !p.valid() {
				return nil, errEpisodeSeries
			}
			p.End = p.End.UTC()
			byKey[id] = append(byKey[id], p)
		}
		total += len(s.Windows)
	}
	slices.SortFunc(keys, func(a, b identity) int {
		return cmp.Or(strings.Compare(a.service, b.service), strings.Compare(a.source, b.source), strings.Compare(a.fingerprint, b.fingerprint))
	})
	out := []caseEpisode{}
	for _, k := range keys {
		rows := byKey[k]
		slices.SortFunc(rows, func(a, b episodePoint) int { return a.End.Compare(b.End) })
		template := caseEpisode{Service: k.service, Source: k.source, Fingerprint: k.fingerprint}
		episodes, err := template.trace(rows, time.Duration(minutes)*time.Minute)
		if err != nil {
			return nil, err
		}
		out = append(out, episodes...)
	}
	return out, nil
}

func (key caseEpisode) trace(rows []episodePoint, interval time.Duration) ([]caseEpisode, error) {
	var out []caseEpisode
	var active *caseEpisode
	var prev, older episodePoint
	var clean, anchor int
	var interrupted bool
	for _, p := range rows {
		if p.End.Equal(prev.End) {
			if !p.sameCounts(prev) {
				return nil, errEpisodeSeries
			}
			continue
		}
		gap := !prev.End.IsZero() && !prev.End.Add(interval).Equal(p.End)
		if gap {
			if (p.End.Unix()-prev.End.Unix())%int64(interval/time.Second) != 0 {
				return nil, errEpisodeSeries
			}
			clean, prev, older = 0, episodePoint{}, episodePoint{}
			interrupted = true
		}
		step := episodeStep{End: p.End, Errors: p.Errors, Failed: p.Failed, Gap: gap}
		switch {
		case p.Errors > 0:
			step.Eligible = episodeEligible(prev, p)
			if active == nil {
				out = append(out, key)
				active = &out[len(out)-1]
				active.Start = p.End
				step.State = "opened"
				if len(out) > 1 && !interrupted {
					step.State = "recurred"
				}
			} else {
				step.State = "sustained"
				if interrupted {
					step.State = "resumed"
				}
				step.Escalated = step.Eligible && episodeWorse(older, prev, p)
			}
			clean, anchor = 0, max(anchor, p.Lines)
			interrupted = !p.complete()
		case active != nil:
			// Anchor volume to observed load during this incident. Three tiny
			// windows after a traffic collapse cannot substitute for recovery.
			if !p.complete() || p.Lines <= anchor/5 || p.Lines <= prev.Lines/5 {
				clean = 0
				interrupted = true
				step.State = "interrupted"
			} else {
				clean++
				step.State = "clearing"
				if clean == 3 {
					step.State = "recovered"
					active.Recovered = true
					interrupted = false
					anchor, clean = 0, 0
				}
			}
		case !p.complete():
			interrupted = true
		}
		if active != nil {
			if p.Errors > math.MaxInt-active.Errors {
				return nil, errEpisodeSeries
			}
			active.Errors += p.Errors
			active.End = p.End
			active.Steps = append(active.Steps, step)
			if active.Recovered {
				active = nil
			}
		}
		older, prev = prev, p
	}
	return out, nil
}

// Keep the existing notification thresholds. Only the last two high
// windows are needed for classify, which tests HighWindows >= 2.
func episodeEligible(prev, p episodePoint) bool {
	if p.Errors >= 20 {
		return true
	}
	if prev.End.IsZero() {
		return false
	}
	t := fleetTrend{
		Previous: &fleetWindow{Lines: prev.Lines, Labeled: prev.Labeled, Errors: prev.Errors},
		Current:  &fleetWindow{Lines: p.Lines, Labeled: p.Labeled, Errors: p.Errors},
	}
	if prev.Errors >= 5 && p.Errors >= 5 && int64(prev.Errors)*100 >= int64(prev.Lines) && int64(p.Errors)*100 >= int64(p.Lines) {
		t.HighWindows = 2
	}
	kind, _ := t.classify()
	return kind == "spike" || kind == "sustained"
}

// Compare the error share with both the previous window and the weighted
// two-window baseline. If outcomes were measured, require corroboration.
// Products below are bounded by 4*10^18, even at the input limits.
func episodeWorse(older, prev, p episodePoint) bool {
	if !older.complete() || !prev.complete() || !p.complete() || prev.Errors == 0 || p.Errors-prev.Errors < 5 ||
		p.Lines <= prev.Lines/5 || p.Lines <= older.Lines/5 {
		return false
	}
	if p.Failed != nil && *p.Failed == 0 {
		return false
	}
	if prev.Failed != nil && (p.Failed == nil || *p.Failed <= *prev.Failed) {
		return false
	}
	return int64(p.Errors)*int64(prev.Lines) >= 2*int64(prev.Errors)*int64(p.Lines) &&
		int64(p.Errors)*(int64(older.Lines)+int64(prev.Lines)) >= 2*(int64(older.Errors)+int64(prev.Errors))*int64(p.Lines)
}
