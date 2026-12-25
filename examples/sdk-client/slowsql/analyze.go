package main

import (
	"cmp"
	"errors"
	"slices"
)

// These records are normalized fictional observations of one single-table
// UPDATE. The plan estimate and statement counter have different meanings.
type execution struct {
	Instance string `json:"instance"`
	Boot     string `json:"boot"`
	Thread   string `json:"thread"`
	Event    string `json:"event"`
}

type plan struct {
	For      execution `json:"for"`
	Access   string    `json:"access_type"`
	Possible []string  `json:"possible_keys"`
	Key      string    `json:"key,omitempty"`
	Estimate int64     `json:"estimated_rows"`
}

// Half-open intervals in milliseconds relative to statement start.
type interval struct {
	Start int64 `json:"start_ms"`
	End   int64 `json:"end_ms"`
}

type waits struct {
	For       execution  `json:"for"`
	Complete  bool       `json:"complete"`
	Intervals []interval `json:"intervals"`
}

type sample struct {
	Target   execution `json:"target"`
	Elapsed  int64     `json:"elapsed_ms"`
	Examined *int64    `json:"rows_examined"`
	Plan     *plan     `json:"plan,omitempty"`
	Waits    *waits    `json:"row_lock_waits,omitempty"`
}

type report struct {
	Elapsed   int64  `json:"elapsed_ms"`
	Examined  *int64 `json:"rows_examined"`
	Access    string `json:"access_type,omitempty"`
	Key       string `json:"key,omitempty"`
	Estimate  *int64 `json:"estimated_rows,omitempty"`
	Coverage  string `json:"wait_coverage"`
	KnownWait *int64 `json:"observed_row_wait_ms,omitempty"`
	Finding   string `json:"finding"`
	Next      string `json:"next_check"`
}

// A teaching threshold for an update expected to target one order.
const manyRows = 10_000

func analyze(s sample) (report, error) {
	k := s.Target
	if k.Instance == "" || k.Boot == "" || k.Thread == "" || k.Event == "" || s.Elapsed <= 0 || (s.Examined != nil && *s.Examined < 0) {
		return report{}, errors.New("invalid statement record")
	}
	r := report{Elapsed: s.Elapsed, Examined: s.Examined, Coverage: "unknown"}
	if (s.Plan != nil && s.Plan.For != k) || (s.Waits != nil && s.Waits.For != k) {
		r.Finding, r.Next = "scope_mismatch", "verify_execution_identity"
		return r, nil
	}
	if p := s.Plan; p != nil {
		if p.Estimate < 0 || p.Access == "" {
			return report{}, errors.New("invalid plan")
		}
		r.Access, r.Key, r.Estimate = p.Access, p.Key, &p.Estimate
	}
	if w := s.Waits; w != nil {
		ms, err := unionMS(w.Intervals, s.Elapsed)
		if err != nil {
			return report{}, err
		}
		if w.Complete {
			r.Coverage = "complete"
		} else {
			r.Coverage = "partial"
		}
		if w.Complete || ms > 0 {
			r.KnownWait = &ms
		}
	}

	// Avoid multiplying a duration by 2. A partial capture can still prove
	// a lower bound, but an absent capture cannot prove zero wait.
	dominant := r.KnownWait != nil && *r.KnownWait >= s.Elapsed-s.Elapsed/2
	large := s.Examined != nil && *s.Examined >= manyRows
	switch {
	case large && r.KnownWait != nil && *r.KnownWait > 0:
		r.Finding, r.Next = "scan_and_wait", "inspect_blocker_and_access_path"
	case dominant:
		r.Finding, r.Next = "wait_dominant", "inspect_blocking_transaction"
	case large && r.Coverage != "complete":
		r.Finding, r.Next = "many_rows_wait_unknown", "collect_row_wait_intervals"
	case large && r.Access == "ALL":
		r.Finding, r.Next = "full_scan_candidate", "check_predicate_and_indexes"
	case large && r.Key != "":
		r.Finding, r.Next = "wide_index_candidate", "check_index_selectivity"
	case large:
		r.Finding, r.Next = "many_rows", "verify_access_path"
	case r.Coverage != "complete":
		r.Finding, r.Next = "wait_unknown", "collect_row_wait_intervals"
	case r.Examined == nil:
		r.Finding, r.Next = "missing_counter", "collect_rows_examined"
	default:
		r.Finding, r.Next = "unexplained", "inspect_other_statement_waits"
	}
	return r, nil
}

// Merge overlapping or repeated observations without mutating the evidence.
func unionMS(input []interval, elapsed int64) (int64, error) {
	spans := slices.Clone(input)
	slices.SortFunc(spans, func(a, b interval) int { return cmp.Compare(a.Start, b.Start) })
	var total, end int64
	for _, span := range spans {
		if span.Start < 0 || span.Start >= span.End || span.End > elapsed {
			return 0, errors.New("invalid row wait interval")
		}
		total += max(int64(0), span.End-max(span.Start, end))
		end = max(end, span.End)
	}
	return total, nil
}
