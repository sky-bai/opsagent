package app

import (
	"slices"
	"strconv"
	"strings"

	"github.com/sky-bai/opsagent/pkg/outcomes"
)

type fleetOutcomeFields struct {
	Outcome      string `json:"outcome,omitempty"`
	HTTPStatus   *int   `json:"http_status,omitempty"`
	BusinessCode *int   `json:"business_code,omitempty"`
}

type fleetOutcomePolicy struct {
	fleetBusinessPolicy
	Service      string `json:"service"`
	SuccessCodes []int  `json:"success_codes"`
}

// Counts apply once per distinct service/request, independently of the number
// of associated events or dependency families. Neither IDs nor codes leave here.
type fleetOutcomeSummary struct {
	Service             string `json:"service"`
	Requests            int    `json:"requests"`
	Successful          int    `json:"successful"`
	Failed              int    `json:"failed"`
	Unknown             int    `json:"unknown"`
	HTTPFailures        int    `json:"http_failures"`
	BusinessFailures2xx int    `json:"business_failures_2xx"`
	MissingCode         int    `json:"missing_code"`
	MissingPolicy       int    `json:"missing_policy"`
	ZeroDuration        int    `json:"zero_duration,omitempty"`
	Manual              int    `json:"manual"`
}

// Resolve only after validating the whole sample. A malformed duplicate must
// not alter the evidence used by downstream request correlation.
func resolveFleetOutcomes(d *fleetRequestExport, r fleetReport) ([]fleetOutcomeSummary, error) {
	active := map[string]*fleetWindow{}
	for _, s := range r.Services {
		w := s.Windows[len(s.Windows)-1]
		if w != nil && w.Lines > 0 {
			active[s.Service] = w
		}
	}
	rules := map[string]outcomes.BusinessRule{}
	for _, p := range d.Policies {
		rule := outcomes.BusinessRule{Field: "business_code", SuccessCodes: p.SuccessCodes}
		if _, duplicate := rules[p.Service]; active[p.Service] == nil || duplicate || rule.Validate() != nil {
			return nil, errFleetRequests
		}
		rules[p.Service] = rule
	}

	type key struct{ service, id string }
	type observation struct {
		start, end, precision, status, code int
		coded                               bool
		outcome                             string
	}
	seen := map[key]observation{}
	totals := map[string]*fleetOutcomeSummary{}
	resolved := make([]string, len(d.Requests))
	for i, v := range d.Requests {
		w := active[v.Service]
		if w == nil || !servicePattern.MatchString(v.ID) || v.Start == nil || v.End == nil ||
			v.PrecisionMS < 0 || v.PrecisionMS > 1000 || *v.Start < 0 || *v.Start > *v.End || (*v.Start == *v.End && (v.HTTPStatus == nil || *v.Start == r.Minutes*60000)) || *v.End > r.Minutes*60000 {
			return nil, errFleetRequests
		}
		o := observation{start: *v.Start, end: *v.End, precision: v.PrecisionMS, outcome: "unknown"}
		rule, configured := rules[v.Service]
		if v.BusinessCode != nil {
			if int(int32(*v.BusinessCode)) != *v.BusinessCode {
				return nil, errFleetRequests
			}
			o.coded, o.code = true, *v.BusinessCode
		}
		if v.HTTPStatus == nil {
			if o.coded || w.Errors == 0 || !slices.Contains([]string{"ok", "failed", "unknown"}, v.Outcome) {
				return nil, errFleetRequests
			}
			o.outcome = v.Outcome
		} else {
			o.status = *v.HTTPStatus
			switch {
			case o.status < 100 || o.status > 599:
				return nil, errFleetRequests
			case o.status >= 400:
				o.outcome = "failed"
			case o.status/100 == 2 && configured && o.coded:
				known, failed := rule.Classify(strconv.Itoa(o.code))
				if !known {
					return nil, errFleetRequests
				}
				o.outcome = "ok"
				if failed {
					o.outcome = "failed"
				}
			}
			// An explicit assertion cannot upgrade an unknown observation.
			if v.Outcome != "" && v.Outcome != o.outcome {
				return nil, errFleetRequests
			}
		}

		resolved[i] = o.outcome
		k := key{v.Service, v.ID}
		if first, ok := seen[k]; ok {
			if first != o {
				return nil, errFleetRequests
			}
			continue
		}
		seen[k] = o
		if totals[v.Service] == nil {
			totals[v.Service] = &fleetOutcomeSummary{Service: v.Service}
		}
		if o.start == o.end {
			totals[v.Service].ZeroDuration++
		}
		totals[v.Service].count(o.outcome, o.status, configured, o.coded)
	}
	for i := range d.Requests {
		d.Requests[i].Outcome = resolved[i]
	}
	out := make([]fleetOutcomeSummary, 0, len(totals))
	for _, v := range totals {
		out = append(out, *v)
	}
	slices.SortFunc(out, func(a, b fleetOutcomeSummary) int { return strings.Compare(a.Service, b.Service) })
	return out, nil
}

func (t *fleetOutcomeSummary) count(outcome string, status int, configured, coded bool) {
	t.Requests++
	switch outcome {
	case "failed":
		t.Failed++
	case "ok":
		t.Successful++
	default:
		t.Unknown++
	}
	switch {
	case status == 0:
		t.Manual++
	case status >= 400:
		t.HTTPFailures++
	case status/100 == 2:
		switch {
		case !configured:
			t.MissingPolicy++
		case !coded:
			t.MissingCode++
		case outcome == "failed":
			t.BusinessFailures2xx++
		}
	}
}
