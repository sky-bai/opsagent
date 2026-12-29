package app

import (
	"errors"
	"io"
	"slices"
	"time"
)

var errFleetRequests = errors.New("请检查末窗请求、业务规则与事件，要求相同时间范围、有效服务别名、唯一请求及有效区间，文件上限 256 KiB")

// Counts apply only to the supplied sample. Each family has the same
// per-service denominators. Never add the rows as distinct requests.
type fleetRequestCheck struct {
	Service                string `json:"service"`
	Kind                   string `json:"kind"`
	Failed                 int    `json:"failed"`
	Successful             int    `json:"successful"`
	Unknown                int    `json:"unknown"`
	FailedMatched          int    `json:"failed_matched"`
	SuccessfulMatched      int    `json:"successful_matched"`
	Errors                 int    `json:"errors"` // error events in failed requests
	Slow                   int    `json:"slow"`   // slow spans in failed requests
	Keywords               int    `json:"keywords"`
	InRequest              int    `json:"in_request"` // distinct events inside the matching request, including unknown outcomes
	Unlinked               int    `json:"unlinked"`
	TimeMismatch           int    `json:"time_mismatch"`
	AtRequestEnd           int    `json:"at_request_end"`                     // point events at the exclusive upper bound, included in TimeMismatch
	PrecisionLimited       int    `json:"precision_limited,omitempty"`        // overlaps TimeMismatch and InRequest
	PrecisionLimitedInside int    `json:"precision_limited_inside,omitempty"` // subset of InRequest excluded from attribution
	UnknownEvents          int    `json:"unknown_events"`
	DuplicateRequests      int    `json:"duplicate_requests"`
	DuplicateEvents        int    `json:"duplicate_events"`
	Status                 string `json:"status"`
}

type fleetRequestSpan struct {
	Service     string `json:"service"`
	ID          string `json:"id"`
	Start       *int   `json:"start_ms"`
	End         *int   `json:"end_ms"`
	PrecisionMS int    `json:"precision_ms,omitempty"`
}

type fleetRequestExport struct {
	Policies []fleetOutcomePolicy `json:"policies,omitempty"`
	Schema   int                  `json:"schema"`
	Start    time.Time            `json:"start"`
	End      time.Time            `json:"end"`
	Requests []struct {
		fleetRequestSpan
		fleetOutcomeFields
	} `json:"requests"`
	Events []struct {
		fleetRequestSpan
		Kind   string `json:"kind"`
		Signal string `json:"signal"`
	} `json:"events"`
}

func verifyFleetRequests(r fleetReport, path string) ([]fleetRequestCheck, error) {
	return readFleetSamples(r, path, nil)
}

func readFleetSamples(r fleetReport, path string, summary *[]fleetOutcomeSummary) ([]fleetRequestCheck, error) {
	return loadFleetSamples(r, path, summary, nil)
}

func loadFleetSamples(r fleetReport, path string, summary *[]fleetOutcomeSummary, export *fleetRequestExport) ([]fleetRequestCheck, error) {
	return readExport(path, func(src io.Reader) ([]fleetRequestCheck, error) {
		var d fleetRequestExport
		raw, err := io.ReadAll(io.LimitReader(src, fleetMaxBytes+1))
		if err != nil || len(raw) > fleetMaxBytes || decodeLocalDocument(raw, &d, 5, false) != nil || d.Schema != 1 ||
			!d.End.Equal(r.End) || !d.Start.Equal(r.End.Add(-time.Duration(r.Minutes)*time.Minute)) ||
			d.Requests == nil || d.Events == nil || len(d.Requests) > 1024 || len(d.Events) > 2048 {
			return nil, errFleetRequests
		}
		outcomes, err := resolveFleetOutcomes(&d, r)
		if err != nil {
			return nil, err
		}
		checks, err := d.check(r)
		if err == nil && summary != nil {
			*summary = outcomes
		}
		if err == nil && export != nil {
			*export = d
		}
		return checks, err
	})
}

func (d fleetRequestExport) check(r fleetReport) ([]fleetRequestCheck, error) {
	// Keep an explicit gap for each erroring service even if neither array
	// includes it. Durations are half-open. Point events at the end are outside.
	var names []string
	for _, s := range r.Services {
		if s.latestErrors() > 0 {
			names = append(names, s.Service)
		}
	}
	slices.Sort(names)
	withApplication := map[string]bool{}
	for _, v := range d.Events {
		if v.Kind == "application" {
			if v.Signal != "error" {
				return nil, errFleetRequests
			}
			withApplication[v.Service] = true
		}
	}
	kinds := []string{"mysql", "redis", "mq", "application"}
	checks := make([]fleetRequestCheck, 0, len(names)*len(kinds))
	groups := map[string]map[string]*fleetRequestCheck{}
	for _, s := range names {
		groups[s] = map[string]*fleetRequestCheck{}
		for _, kind := range kinds {
			if kind == "application" && !withApplication[s] {
				continue
			}
			checks = append(checks, fleetRequestCheck{Service: s, Kind: kind})
			groups[s][kind] = &checks[len(checks)-1]
		}
	}
	valid := func(v fleetRequestSpan) bool {
		return groups[v.Service] != nil && servicePattern.MatchString(v.ID) && v.Start != nil && v.End != nil &&
			v.PrecisionMS >= 0 && v.PrecisionMS <= 1000 &&
			*v.Start >= 0 && *v.Start < r.Minutes*60000 && *v.End >= *v.Start && *v.End <= r.Minutes*60000
	}
	type key struct{ service, id string }
	type sample struct {
		start, end, precision int
		outcome               string
	}
	requests := map[key]sample{}
	for _, v := range d.Requests {
		// Zero-duration HTTP samples and samples from quiet sources count in the outcome summary only.
		// resolveFleetOutcomes already validated their identity and interval.
		if v.HTTPStatus != nil && (groups[v.Service] == nil || *v.Start == *v.End) {
			continue
		}
		if !valid(v.fleetRequestSpan) || *v.Start == *v.End || !slices.Contains([]string{"failed", "ok", "unknown"}, v.Outcome) {
			return nil, errFleetRequests
		}
		k := key{v.Service, v.ID}
		s := sample{*v.Start, *v.End, v.PrecisionMS, v.Outcome}
		prev, dup := requests[k]
		if dup && prev != s {
			return nil, errFleetRequests
		}
		requests[k] = s
		for _, c := range groups[v.Service] {
			switch {
			case dup:
				c.DuplicateRequests++
			case v.Outcome == "failed":
				c.Failed++
			case v.Outcome == "ok":
				c.Successful++
			default:
				c.Unknown++
			}
		}
	}

	type match struct {
		k    key
		kind string
	}
	type event struct {
		m          match
		start, end int
		signal     string
	}
	// Precision describes the observation. Conflicting duplicates cannot
	// safely be resolved by input order or counted as separate calls.
	seen := map[event]int{}
	matched := map[match]bool{}
	for _, v := range d.Events {
		c := groups[v.Service][v.Kind]
		if c == nil || !valid(v.fleetRequestSpan) || !slices.Contains([]string{"error", "slow", "keyword"}, v.Signal) {
			return nil, errFleetRequests
		}
		k := key{v.Service, v.ID}
		m := match{k, v.Kind}
		e := event{m, *v.Start, *v.End, v.Signal}
		if precision, dup := seen[e]; dup {
			if precision != v.PrecisionMS {
				return nil, errFleetRequests
			}
			c.DuplicateEvents++
			continue
		}
		seen[e] = v.PrecisionMS
		req, ok := requests[k]
		if !ok {
			c.Unlinked++
			continue
		}
		limited := fleetPrecisionLimited(req.start, req.end, req.precision, e.start, e.end, v.PrecisionMS)
		if limited {
			c.PrecisionLimited++
		}
		if e.start < req.start || e.start >= req.end || e.end > req.end {
			c.TimeMismatch++
			if e.start == req.end && e.end == req.end {
				c.AtRequestEnd++
			}
			continue
		}
		c.InRequest++
		if limited {
			c.PrecisionLimitedInside++
			continue
		}
		switch {
		case v.Signal == "keyword":
			c.Keywords++
			continue
		case req.outcome == "unknown":
			c.UnknownEvents++
			continue
		case req.outcome == "failed":
			if v.Signal == "error" {
				c.Errors++
			} else {
				c.Slow++
			}
			if !matched[m] {
				c.FailedMatched++
			}
		case !matched[m]:
			c.SuccessfulMatched++
		}
		matched[m] = true
	}
	for i := range checks {
		c := &checks[i]
		switch {
		case c.Failed+c.Successful+c.Unknown == 0:
			c.Status = "no_requests"
		case c.Failed == 0:
			c.Status = "no_failures"
		case c.FailedMatched == 0 && c.SuccessfulMatched == 0:
			c.Status = "no_linked_signal"
		case c.FailedMatched == 0:
			c.Status = "controls_only"
		case c.Successful == 0:
			c.Status = "no_controls"
		default:
			c.Status = "compared"
		}
	}
	return checks, nil
}

// fleetPrecisionLimited tests whether timestamp quantization alone could
// change containment. The expanded interval is diagnostic only. It never
// admits an event, and the contracted interval protects both boundaries.
func fleetPrecisionLimited(start, end, precision, eventStart, eventEnd, eventPrecision int) bool {
	margin := max(precision-1, 0) + max(eventPrecision-1, 0)
	if margin == 0 {
		return false
	}
	possible := eventStart >= start-margin && eventStart < end+margin && eventEnd <= end+margin
	certain := eventStart >= start+margin && eventStart < end-margin && eventEnd <= end-margin
	return possible && !certain
}
