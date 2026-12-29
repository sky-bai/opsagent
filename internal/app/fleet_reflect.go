package app

import (
	"errors"
	"fmt"
	"io"
	"time"
)

// Only the prediction has been tested. Alternative explanations are proposals
// for further checks. Neither their selection nor an observation proves cause.
type verifyInvestigation struct {
	Reflected  bool         `json:"reflected"`
	Original   string       `json:"original,omitempty"`
	Hypothesis string       `json:"hypothesis,omitempty"`
	Check      string       `json:"check,omitempty"`
	Refute     string       `json:"refute,omitempty"`
	Steps      []verifyStep `json:"steps,omitempty"`
	Stop       string       `json:"stop"`
}

type verifyStep struct {
	Tool        string `json:"tool"`
	Observation string `json:"observation"`
	Detail      string `json:"detail"`
}

type checkWindow struct {
	Service string    `json:"service"`
	Source  string    `json:"source"`
	Start   time.Time `json:"start"`
	Minutes int       `json:"minutes"`
}

type checkRow struct {
	checkWindow
	Lines    *int `json:"error_lines"`
	Requests *int `json:"requests"`
	Affected *int `json:"affected_requests"`
	Retried  *int `json:"retried_affected,omitempty"`
}

type verifyChecks struct {
	rows map[checkWindow]checkRow
}

var errVerifyChecks = errors.New("补查文件应为 schema 1、至多 1024 个不重复的服务来源时间窗与有效的请求计数，文件上限 256 KiB")

func loadVerifyChecks(path string) (*verifyChecks, error) {
	if path == "" {
		return nil, nil
	}
	return readExport(path, func(r io.Reader) (*verifyChecks, error) {
		var doc struct {
			Schema int        `json:"schema"`
			Rows   []checkRow `json:"rows"`
		}
		raw, err := io.ReadAll(io.LimitReader(r, fleetMaxBytes+1))
		if err != nil || len(raw) > fleetMaxBytes || decodePolicy(raw, &doc) != nil || doc.Schema != 1 || doc.Rows == nil || len(doc.Rows) > 1024 {
			return nil, errVerifyChecks
		}
		c := &verifyChecks{rows: make(map[checkWindow]checkRow, len(doc.Rows))}
		for _, r := range doc.Rows {
			r.Start = r.Start.UTC()
			if _, exists := c.rows[r.checkWindow]; exists || !r.valid() {
				return nil, errVerifyChecks
			}
			c.rows[r.checkWindow] = r
		}
		return c, nil
	})
}

func (r checkRow) valid() bool {
	if !servicePattern.MatchString(r.Service) || !servicePattern.MatchString(r.Source) || r.Minutes < 1 || r.Minutes > 60 ||
		r.Start.IsZero() || r.Start.Year() < 1 || r.Start.Add(time.Duration(r.Minutes)*time.Minute).Year() > 9999 || !r.Start.Equal(r.Start.Truncate(time.Minute)) {
		return false
	}
	// Every error line in the window must have been joined to one request.
	// Affected requests need not be failed requests.
	return r.Lines != nil && r.Requests != nil && r.Affected != nil &&
		*r.Lines <= 1_000_000_000 && *r.Requests <= 1_000_000_000 && *r.Affected >= 0 &&
		*r.Affected <= *r.Lines && *r.Affected <= *r.Requests && (*r.Lines == 0) == (*r.Affected == 0) &&
		(r.Retried == nil || (*r.Retried >= 0 && *r.Retried <= *r.Affected))
}

func (c *verifyChecks) lookup(p verifyPoint) (checkRow, bool) {
	if c == nil || p.Window == nil {
		return checkRow{}, false
	}
	r, ok := c.rows[checkWindow{p.Service, p.Source, p.Start.UTC(), p.Minutes}]
	return r, ok && *r.Lines == p.Window.Errors
}

// Select a different branch of the same signal's allowlist, never text or
// executable instructions from the model. A failed forecast alone cannot
// establish that the original explanation is false.
func (c *verifyChecks) investigate(before, after verifyPoint, p fleetProposal, verdict string, limit int) verifyInvestigation {
	x := verifyInvestigation{Original: p.Hypothesis}
	if verdict == "supported" {
		x.Stop = "prediction_supported"
		return x
	}
	if verdict != "contradicted" || p.Service != before.Service || before.Window == nil {
		x.Stop = "insufficient_evidence"
		return x
	}
	options := proposalOptions(p.Signal)
	if len(options) != 2 || p.Signal == "job_anomaly" || (p.Hypothesis != options[0].Hypothesis && p.Hypothesis != options[1].Hypothesis) {
		// Job hypotheses need separate started, missed and failed counts.
		x.Stop = "manual_review"
		return x
	}
	alternate := options[0]
	if alternate.Hypothesis == p.Hypothesis {
		alternate = options[1]
	}
	x.Reflected = true
	x.Hypothesis, x.Check, x.Refute = alternate.Hypothesis, alternate.Check, alternate.Refute
	// The input file covers request aggregates only. No attempt to infer spans
	// or schema conformance from request totals.
	if p.Signal != "error_lines" && p.Signal != "burst" {
		x.Stop = "manual_review"
		return x
	}
	if limit <= 0 {
		x.Stop = "step_limit"
		return x
	}
	if before.Service != after.Service || before.Source != after.Source ||
		!after.Start.Equal(before.Start.Add(time.Duration(before.Minutes)*time.Minute)) || !incidentComparable(before, after) {
		x.Stop = "incomparable_windows"
		return x
	}
	a, okA := c.lookup(before)
	b, okB := c.lookup(after)
	if !okA || !okB {
		x.Stop = "missing_or_mismatched_counts"
		return x
	}
	if *a.Requests < 20 || *b.Requests < 20 {
		x.Stop = "low_request_sample"
		return x
	}
	x.probe(a, b, min(limit, 3))
	return x
}

func (x *verifyInvestigation) probe(a, b checkRow, limit int) {
	tool := x.Check
	seen := map[string]bool{}
	for tool != "" && !seen[tool] {
		if len(x.Steps) >= limit {
			x.Stop = "step_limit"
			return
		}
		seen[tool] = true
		step := verifyStep{Tool: tool}
		switch tool {
		case "compare_traffic":
			step.Detail = fmt.Sprintf("requests %d -> %d", *a.Requests, *b.Requests)
			if int64(*b.Requests)*5 < int64(*a.Requests)*4 || int64(*b.Requests)*5 > int64(*a.Requests)*6 {
				step.Observation = "volume_shift"
			} else {
				step.Observation = "comparable_volume"
			}
			tool = "compare_request_counts"
		case "compare_request_counts":
			step.Detail = fmt.Sprintf("affected requests / error lines %d/%d -> %d/%d", *a.Affected, *a.Lines, *b.Affected, *b.Lines)
			if *a.Affected < *a.Lines || *b.Affected < *b.Lines {
				step.Observation = "multiple_lines_per_request"
				tool = "inspect_attempts"
			} else {
				step.Observation = "one_line_per_request"
				tool = "compare_traffic"
			}
		case "inspect_attempts":
			if a.Retried == nil || b.Retried == nil {
				x.Stop = "missing_retry_counts"
				return
			}
			step.Detail = fmt.Sprintf("retried affected requests %d -> %d", *a.Retried, *b.Retried)
			if *a.Retried > 0 || *b.Retried > 0 {
				step.Observation = "retries_observed"
			} else {
				step.Observation = "no_retries_observed"
			}
			tool = "compare_traffic"
		default:
			x.Stop = "manual_review"
			return
		}
		x.Steps = append(x.Steps, step)
	}
	x.Stop = "checks_complete"
}
