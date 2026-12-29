package app

import (
	"context"
	"errors"
	"time"

	"github.com/sky-bai/opsagent/pkg/outcomes"
	"github.com/sky-bai/opsagent/pkg/victorialogs"
)

// Coverage counts distinct request keys across the window, independently
// of which route samples made it into the report. Absent on query failure.
type eventCoverage struct {
	Requests      int `json:"requests"`
	Unique        int `json:"unique_request_keys"`
	Shared        int `json:"shared_keys"`
	Aligned       int `json:"time_aligned_keys"`
	UnkeyedEvents int `json:"unkeyed_events"`
}

type requestInterval struct {
	start, end time.Time
	reused     bool
}

func (r requestInterval) contains(t time.Time) bool {
	return !t.Before(r.start) && !t.After(r.end)
}

// Only these bounded summaries enter a report or a persisted slot. The
// position matches rca.samples, even for samples with no usable join key.
type eventLink struct {
	Dependencies *requestDependencies `json:"dependencies,omitempty"`

	State      string `json:"state"`
	Events     int    `json:"events"`
	Errors     int    `json:"errors"`
	Warnings   int    `json:"warnings"`
	Outside    int    `json:"outside,omitempty"`
	Duplicates int    `json:"duplicates,omitempty"`
}

type projection struct {
	route  string
	sample requestEvidence
}

type linkedRequest struct {
	key  string
	tied bool
}

// A window never crosses service, namespace or source boundaries. Only
// ephemeral memory holds identifiers, including those of unselected rows
// needed to reject a key reused by another request.
type traceWindow struct {
	requests  map[projection]linkedRequest
	intervals map[string]requestInterval
	total     int
}

func newTraceWindow() *traceWindow {
	return &traceWindow{requests: make(map[projection]linkedRequest), intervals: make(map[string]requestInterval)}
}

func (w *traceWindow) add(r outcomes.CRIRequestSample, key string) {
	p := projection{r.ID, projectRequest(r)}
	_, tied := w.requests[p]
	w.requests[p] = linkedRequest{key, tied}
	w.total++
	if key != "" {
		_, reused := w.intervals[key]
		// The request log marks completion. Allow 1s clock skew at
		// either edge without querying outside the closed window.
		w.intervals[key] = requestInterval{
			start: r.At.Add(-time.Duration(r.DurationMS)*time.Millisecond - time.Second),
			end:   r.At.Add(time.Second), reused: reused,
		}
	}
}

func (w *traceWindow) selectSample(p projection, dst *eventLink, targets map[string]*eventLink) {
	if w == nil {
		dst.State = "unavailable"
		return
	}
	r := w.requests[p]
	switch {
	case r.tied:
		dst.State = "ambiguous_sample"
	case r.key == "":
		dst.State = "missing_key"
	case w.intervals[r.key].reused:
		dst.State = "duplicate_key"
	default:
		dst.State = "no_match"
		targets[r.key] = dst
	}
}

type eventIdentity struct {
	at         time.Time
	key, level string
}

func (v victoriaInput) correlate(ctx context.Context, w *traceWindow, d *discoveryReport) map[string][]eventLink {
	links := make(map[string][]eventLink)
	targets := make(map[string]*eventLink)
	for _, row := range d.Routes {
		if row.RCA == nil {
			continue
		}
		items := make([]eventLink, len(row.RCA.Samples))
		for i, sample := range row.RCA.Samples {
			w.selectSample(projection{row.ID, sample}, &items[i], targets)
		}
		links[row.ID] = items
	}
	if v.dependencies && len(links) > 0 {
		d.Dependencies = &dependencyWindow{State: "unavailable"}
	}
	if v.investigate {
		d.Investigation = v.investigateWindow(ctx, d, w, targets, links)
	} else if len(targets) > 0 || (v.dependencies && w != nil && len(links) > 0) {
		v.matchEvents(ctx, d, w, targets)
	}
	for _, row := range d.Routes {
		if row.RCA != nil {
			row.RCA.withEvents(links[row.ID])
		}
	}
	return links
}

func (v victoriaInput) matchEvents(ctx context.Context, d *discoveryReport, w *traceWindow, targets map[string]*eventLink) {
	seen := make(map[eventIdentity]bool)
	started := time.Now()
	coverage := &eventCoverage{Requests: w.total}
	for _, interval := range w.intervals {
		if !interval.reused {
			coverage.Unique++
		}
	}
	shared := make(map[string]bool)
	visit := func(at time.Time, key, level string) error {
		if key == "" {
			coverage.UnkeyedEvents++
			return nil
		}
		interval, ok := w.intervals[key]
		if !ok || interval.reused {
			return nil
		}
		aligned := interval.contains(at)
		shared[key] = shared[key] || aligned
		link := targets[key]
		if link == nil {
			return nil
		}
		if !aligned {
			link.Outside++
			return nil
		}
		id := eventIdentity{at.UTC(), key, level}
		if seen[id] {
			link.Duplicates++
			return nil
		}
		seen[id] = true
		link.Events++
		switch level {
		case "error":
			link.Errors++
		case "warn":
			link.Warnings++
		}
		return nil
	}
	var usage victorialogs.Stats
	var err error
	if v.dependencies {
		evidence := newDependencyBatch()
		usage, err = v.client.ReadDependencyEvents(ctx, d.Start, d.End, v.traceField, func(at time.Time, key, level string, dep victorialogs.Dependency) error {
			evidence.observe(at, targets[key], w.intervals[key], dep)
			return visit(at, key, level)
		})
		if err == nil {
			d.Dependencies = evidence.finish(targets)
		}
	} else {
		usage, err = v.client.ReadEvents(ctx, d.Start, d.End, v.traceField, visit)
	}
	d.QueryStats.add(started, usage, err)
	if err == nil {
		coverage.Shared = len(shared)
		for _, aligned := range shared {
			if aligned {
				coverage.Aligned++
			}
		}
		d.EventCoverage = coverage
	}
	for _, link := range targets {
		switch {
		case errors.Is(err, victorialogs.ErrScope):
			*link = eventLink{State: "scope_mismatch"}
		case errors.Is(err, victorialogs.ErrLimit):
			*link = eventLink{State: "capacity"}
		case err != nil:
			*link = eventLink{State: "unavailable"}
		case link.Events > 0:
			link.State = "matched"
		case link.Outside > 0:
			link.State = "time_mismatch"
		case coverage.UnkeyedEvents > 0:
			link.State = "incomplete_keys"
		}
	}
}

func (r *discoveryRCA) withEvents(links []eventLink) {
	if len(links) == 0 {
		return
	}
	r.Application = links
	for _, link := range links {
		if link.Dependencies != nil && link.Dependencies.CoveredMS != nil {
			r.Missing = []string{"已取得部分依赖耗时，仍需核对完整调用链和未覆盖区间，无法确认根因。"}
			return
		}
	}
	for _, link := range links {
		if link.State == "matched" {
			r.Missing = []string{"已关联应用事件，仍缺少调用链和分段耗时，无法确认根因。"}
			break
		}
	}
}
