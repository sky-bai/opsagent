package app

import (
	"errors"
	"io"
	"slices"
	"strings"
	"time"
)

// Status "ready" allows a local Git comparison. Timing "aligned" means
// error lines were observed in the first post-rollout window but not in
// the immediately preceding one. Other timings never boost a candidate.
type fleetRollout struct {
	Service    string       `json:"service"`
	Source     string       `json:"source"`
	Base       string       `json:"base"`
	Head       string       `json:"head,omitempty"`
	DeployedAt time.Time    `json:"deployed_at"`
	Status     string       `json:"status"`
	Timing     string       `json:"timing"`
	Before     *fleetWindow `json:"before,omitempty"`
	After      *fleetWindow `json:"after,omitempty"`
}

type fleetRolloutInput struct {
	Service    string    `json:"service"`
	Source     string    `json:"source"`
	Base       string    `json:"base"`
	DeployedAt time.Time `json:"deployed_at"`
}

var errFleetRollout = errors.New("请核对变更清单的末窗、服务和来源、部署前提交及上线时间，每个服务最多一条，共 1–16 条")

func loadFleetRollouts(r fleetReport, path string) ([]fleetRollout, error) {
	return readExport(path, func(rd io.Reader) ([]fleetRollout, error) {
		var doc struct {
			Schema   int                 `json:"schema"`
			Start    time.Time           `json:"start"`
			End      time.Time           `json:"end"`
			Rollouts []fleetRolloutInput `json:"rollouts"`
		}
		raw, err := io.ReadAll(io.LimitReader(rd, fleetMaxBytes+1))
		span := time.Duration(r.Minutes) * time.Minute
		if err != nil || len(raw) > fleetMaxBytes || decodePolicy(raw, &doc) != nil || doc.Schema != 1 ||
			!doc.Start.Equal(r.End.Add(-span)) || !doc.End.Equal(r.End) || len(doc.Rollouts) < 1 || len(doc.Rollouts) > 16 {
			return nil, errFleetRollout
		}
		services := map[string]fleetSeries{}
		for _, s := range r.Services {
			services[s.Service] = s.fleetSeries
		}
		versions := map[string]fleetVersion{}
		for _, v := range r.Versions {
			if _, ok := versions[v.Service]; ok {
				return nil, errFleetRollout
			}
			versions[v.Service] = v
		}
		slices.SortFunc(doc.Rollouts, func(a, b fleetRolloutInput) int { return strings.Compare(a.Service, b.Service) })
		out := make([]fleetRollout, 0, len(doc.Rollouts))
		for i, item := range doc.Rollouts {
			s, ok := services[item.Service]
			at := item.DeployedAt.UTC()
			if !ok || s.Source != item.Source || !fleetRevision.MatchString(item.Base) || item.Base == strings.Repeat("0", 40) ||
				at.IsZero() || at.Year() < 1 || !at.Before(r.End) || (i > 0 && doc.Rollouts[i-1].Service == item.Service) {
				return nil, errFleetRollout
			}
			row := fleetRollout{Service: item.Service, Source: item.Source, Base: item.Base, DeployedAt: at}
			row.compare(r.Start, span, s.Windows)
			v := versions[item.Service]
			switch {
			case v.Status != "digest_matched" || !fleetRevision.MatchString(v.Revision) || v.Revision == strings.Repeat("0", 40):
				row.Status = "unverified_version"
			case at.After(doc.Start):
				// A stack frame without a timestamp could belong to either build.
				row.Status = "mixed_version"
			case item.Base == v.Revision:
				row.Status = "same_revision"
				row.Head = v.Revision
			default:
				row.Status = "ready"
				row.Head = v.Revision
			}
			out = append(out, row)
		}
		return out, nil
	})
}

// Never split an aggregate, substitute a missing window with zero or jump
// over a gap. A timing comparison alone cannot identify a regression.
func (v *fleetRollout) compare(start time.Time, span time.Duration, ws []*fleetWindow) {
	delta := v.DeployedAt.Sub(start)
	if delta <= 0 {
		v.Timing = "no_baseline"
		return
	}
	if delta%span != 0 {
		v.Timing = "mixed_window"
		return
	}
	i := int(delta / span)
	if i >= len(ws) {
		v.Timing = "missing"
		return
	}
	v.Before, v.After = ws[i-1], ws[i]
	a, b := v.Before, v.After
	switch {
	case a == nil || b == nil:
		v.Timing = "missing"
	case a.Labeled != a.Lines || b.Labeled != b.Lines:
		v.Timing = "partial"
	case a.Lines < 20 || b.Lines < 20:
		v.Timing = "low_sample"
	case int64(b.Lines)*5 < int64(a.Lines)*4 || int64(b.Lines)*5 > int64(a.Lines)*6:
		v.Timing = "volume_shift"
	case a.Errors > 0:
		v.Timing = "preexisting"
	case b.Errors == 0:
		v.Timing = "no_onset"
	default:
		v.Timing = "aligned"
	}
}
