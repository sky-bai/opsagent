package app

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"time"
)

const maxVerifyReport = 2 << 20

var errVerifyInput = errors.New("请使用单个环境、固定周期和稳定服务别名的窗口与复核报告，检查重复、冲突及预测证据")
var errObservation = errors.New("请核对补充观测的服务、时间、信号与独立操作交集")

type verifyKey struct {
	service, source string
	start           time.Time
}

type verifyTimeline struct {
	minutes int
	data    map[verifyKey]*fleetWindow
	pairs   map[dailyPair]bool
}

func (t *verifyTimeline) add(f fleetExport) error {
	if t.minutes == 0 {
		t.minutes = f.Minutes
		t.data = map[verifyKey]*fleetWindow{}
		t.pairs = map[dailyPair]bool{}
	}
	if t.minutes != f.Minutes {
		return errVerifyInput
	}
	for _, s := range f.Services {
		t.pairs[dailyPair{s.Service, s.Source}] = true
		if len(t.pairs) > fleetDailySources {
			return errVerifyInput
		}
		for i, w := range s.Windows {
			k := verifyKey{s.Service, s.Source, f.Start.UTC().Add(time.Duration(i*f.Minutes) * time.Minute)}
			// An absent observation can be filled by an overlapping export.
			if old := t.data[k]; old != nil {
				if w != nil && *old != *w {
					return errDailyOverlap
				}
				continue
			}
			t.data[k] = w
			if len(t.data) > 100000 {
				return errVerifyInput
			}
		}
	}
	return nil
}

func (t verifyTimeline) points() ([]verifyPoint, error) {
	points := make([]verifyPoint, 0, len(t.data))
	for k, w := range t.data {
		points = append(points, verifyPoint{k.service, k.source, k.start, t.minutes, w})
	}
	slices.SortFunc(points, func(a, b verifyPoint) int {
		return cmp.Or(cmp.Compare(a.Service, b.Service), cmp.Compare(a.Source, b.Source), a.Start.Compare(b.Start))
	})
	for i := 1; i < len(points); i++ {
		a, b := points[i-1], points[i]
		if a.Service == b.Service && a.Source == b.Source && b.Start.Before(a.Start.Add(time.Duration(t.minutes)*time.Minute)) {
			return nil, errDailyOverlap
		}
	}
	return points, nil
}

type verifyReview struct {
	windowHash [sha256.Size]byte
	end        time.Time
	before     verifyPoint
	proposal   fleetProposal
	related    string
}

func readVerifyReview(src io.Reader) (verifyReview, error) {

	var r fleetReport
	var v verifyReview
	raw, err := io.ReadAll(io.LimitReader(src, maxVerifyReport+1))
	if err != nil || len(raw) > maxVerifyReport || decodeLocalDocument(raw, &r, 16, true) != nil || r.Proposal == nil || r.RootCause != "unknown" {
		return v, errVerifyInput
	}
	f := fleetExport{Schema: 1, Start: r.Start, Minutes: r.Minutes}
	for _, s := range r.Services {
		f.Services = append(f.Services, s.fleetSeries)
	}
	// Reuse the fleet input bounds, including alignment and unique aliases.
	b, err := json.Marshal(f)
	if err != nil {
		return v, errVerifyInput
	}
	if _, err = readFleet(bytes.NewReader(b)); err != nil || !r.End.Equal(f.end()) {
		return v, errVerifyInput
	}
	if len(r.Patterns) > len(f.Services)*len(f.Services[0].Windows)*7 {
		return v, errVerifyInput
	}
	p := *r.Proposal
	v.end = r.End.UTC()
	v.windowHash = sha256.Sum256(b)
	p.Note = ""
	p.Preview = nil
	v.proposal = p
	if !validReviewOutcome(p) {
		return v, errVerifyInput
	}
	if p.Source != "model" || p.Hypothesis == "stop" {
		return v, nil
	}
	// Rebuild candidate order from the archived telemetry, never from a
	// later snapshot or a free-form explanation in a report.
	r.Trends = analyzeFleetTrends(r)
	facts := proposalFacts(r, p.Gate == "reserved")
	if p.Evidence < 1 || p.Evidence > len(facts) {
		return v, errVerifyInput
	}
	fact := facts[p.Evidence-1]
	if fact.service != p.Service || fact.Signal != p.Signal || fact.Count != p.Count ||
		!slices.ContainsFunc(fact.Options, func(o proposalOption) bool {
			return p.Hypothesis == o.Hypothesis && p.Check == o.Check && p.Refute == o.Refute
		}) {
		return v, errVerifyInput
	}
	if p.Related == 0 {
		if p.Prediction != "persists" && p.Prediction != "transient" {
			return v, errVerifyInput
		}
	} else {
		if !slices.Contains(fact.Related, p.Related) || (p.Prediction != "coincident" && p.Prediction != "independent") {
			return v, errVerifyInput
		}
		v.related = facts[p.Related-1].Signal
		if v.related == p.Signal {
			return v, errVerifyInput
		}
	}
	for _, s := range f.Services {
		if s.Service == p.Service {
			v.before = verifyPoint{s.Service, s.Source, v.end.Add(-time.Duration(f.Minutes) * time.Minute), f.Minutes, s.Windows[len(s.Windows)-1]}
			if v.before.Window == nil || p.Count <= 0 || p.Count > 1e9 {
				return v, errVerifyInput
			}
			return v, nil
		}
	}
	return v, errVerifyInput
}

func validReviewOutcome(p fleetProposal) bool {
	if p.Source != "rules" && p.Source != "model" {
		return false
	}
	if u := p.Usage; u != nil {
		if u.Prompt <= 0 || u.Completion < 0 || u.Prompt > 1e9 || u.Completion > 1e9 || u.Total != u.Prompt+u.Completion {
			return false
		}
	}
	switch p.Gate {
	case "manual", "reserved":
		if p.Model == "" {
			return false
		}
		if p.Source == "model" {
			return p.Fallback == "" && (p.Hypothesis != "stop" || (p.Prediction == "" && p.Evidence == 0 && p.Related == 0))
		}
		return p.Prediction == "" && servicePattern.MatchString(p.Fallback)
	case "busy", "cooldown", "daily_limit", "replayed_window", "unchanged_evidence", "below_threshold", "offline", "no_signal", "preview":
		return p.Source == "rules" && p.Prediction == "" && p.Model == "" && p.Fallback == "" && p.Usage == nil
	default:
		return false
	}
}

// A directory represents one stream and one final decision per window.
// Ambiguous duplicate decisions cannot support reliable cost accounting.
func verifyInputs(ctx context.Context, dir, reviews string) (verifyTimeline, []verifyReview, int, error) {
	var t verifyTimeline
	err := walkFleetExports(ctx, dir, fleetMaxBytes, func(path string) error {
		f, e := readExport(path, readFleet)
		if e != nil {
			return e
		}
		return t.add(f)
	})
	if err != nil {
		return t, nil, 0, err
	}
	if len(t.data) == 0 {
		return t, nil, 0, errVerifyInput
	}
	var items []verifyReview
	var duplicates int
	seen := map[time.Time]verifyReview{}
	if reviews != "" {
		err = walkFleetExports(ctx, reviews, maxVerifyReport, func(path string) error {
			v, e := readExport(path, readVerifyReview)
			if e != nil {
				return e
			}
			if prev, ok := seen[v.end]; ok {
				if !reflect.DeepEqual(prev, v) {
					return errVerifyInput
				}
				duplicates++
				return nil
			}
			seen[v.end] = v
			items = append(items, v)
			return nil
		})
	}
	slices.SortFunc(items, func(a, b verifyReview) int { return a.end.Compare(b.end) })
	return t, items, duplicates, err
}
