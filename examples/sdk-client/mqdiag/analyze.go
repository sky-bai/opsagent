package main

import "errors"

// One work item stays outstanding across deliveries until it succeeds or
// exits to a dead-letter queue. Retry attempts are not new business items.
type window struct {
	Group    string    `json:"group"`
	Start    int64     `json:"start_s"`
	End      int64     `json:"end_s"`
	Opening  int64     `json:"opening"`
	Closing  int64     `json:"closing"`
	Arrivals int64     `json:"new_items"`
	Success  int64     `json:"unique_successes"`
	Dead     int64     `json:"dead_lettered"`
	Workers  int64     `json:"active_workers"`
	Attempts *attempts `json:"finished_attempts,omitempty"`
}

type attempts struct {
	Failed  int64 `json:"failed"`
	Retries int64 `json:"retried_attempts"`
}

// A single current handler trace, not a subtraction of separate percentiles.
type trace struct {
	Dependency string `json:"dependency"`
	HandlerMS  int64  `json:"handler_ms"`
	WaitMS     int64  `json:"dependency_ms"`
}

type partition struct {
	ID      string `json:"id"`
	Opening int64  `json:"opening"`
	Closing int64  `json:"closing"`
}

type sample struct {
	Before     window      `json:"before"`
	Now        window      `json:"now"`
	Trace      *trace      `json:"handler_sample,omitempty"`
	Partitions []partition `json:"current_partitions,omitempty"`
}

type finding struct {
	Signal string `json:"signal"`
	Next   string `json:"next_check"`
}

type metrics struct {
	Seconds     int64     `json:"seconds"`
	PreviousIn  float64   `json:"previous_new_per_s"`
	PreviousOut float64   `json:"previous_success_per_s"`
	Workers     int64     `json:"active_workers"`
	Dead        int64     `json:"dead_lettered"`
	Attempts    *attempts `json:"finished_attempts,omitempty"`
	Trace       *trace    `json:"handler_sample,omitempty"`
	Opening     int64     `json:"opening"`
	Closing     int64     `json:"closing"`
	In          float64   `json:"new_per_s"`
	Out         float64   `json:"success_per_s"`
	AttemptRate *float64  `json:"attempts_per_s,omitempty"`
	Delta       int64     `json:"backlog_delta"`
	ETA         *int64    `json:"drain_seconds,omitempty"`
	Growing     []string  `json:"growing_partitions,omitempty"`
}

type report struct {
	State string `json:"state"`
	*metrics
	Findings []finding `json:"findings"`
}

// Bound these teaching inputs so even (closing * seconds) fits in int64.
func valid(w window) bool {
	if w.Group == "" || w.Start < 0 || w.End <= w.Start || w.End-w.Start > 86400 {
		return false
	}
	for _, n := range []int64{w.Opening, w.Closing, w.Arrivals, w.Success, w.Dead, w.Workers} {
		if n < 0 || n > 1_000_000_000_000 {
			return false
		}
	}
	a := w.Attempts
	return a == nil || (a.Failed >= 0 && a.Failed <= 1_000_000_000_000 && a.Retries >= 0 && a.Retries <= w.Success+a.Failed && w.Dead <= a.Failed)
}

func stop(signal, next string) report {
	return report{State: "unverified", Findings: []finding{{signal, next}}}
}

func analyze(s sample) (report, error) {
	b, n := s.Before, s.Now
	if !valid(b) || !valid(n) {
		return report{}, errors.New("invalid window or attempt counts")
	}
	sec := n.End - n.Start
	if b.Group != n.Group || b.End != n.Start || b.End-b.Start != sec || b.Closing != n.Opening {
		return stop("scope_mismatch", "align_group_and_windows"), nil
	}
	for _, w := range []window{b, n} {
		if w.Opening+w.Arrivals-w.Success-w.Dead != w.Closing {
			return stop("balance_mismatch", "reconcile_backlog_boundary"), nil
		}
	}
	rate := func(count int64) float64 { return float64(count) / float64(sec) }
	r := report{metrics: &metrics{
		Seconds: sec, PreviousIn: rate(b.Arrivals), PreviousOut: rate(b.Success),
		Workers: n.Workers, Dead: n.Dead, Attempts: n.Attempts, Trace: s.Trace,
		Opening: n.Opening, Closing: n.Closing, In: rate(n.Arrivals), Out: rate(n.Success), Delta: n.Closing - n.Opening,
	}}
	add := func(signal, next string) { r.Findings = append(r.Findings, finding{signal, next}) }
	if len(s.Partitions) > 0 {
		open, closeCount := n.Opening, n.Closing
		seen := map[string]bool{}
		for _, p := range s.Partitions {
			if p.ID == "" || seen[p.ID] || p.Opening < 0 || p.Closing < 0 || p.Opening > open || p.Closing > closeCount {
				return stop("partition_mismatch", "verify_partition_coverage"), nil
			}
			seen[p.ID] = true
			open -= p.Opening
			closeCount -= p.Closing
			if p.Closing > p.Opening {
				r.Growing = append(r.Growing, p.ID)
			}
		}
		if open != 0 || closeCount != 0 {
			return stop("partition_mismatch", "verify_partition_coverage"), nil
		}
		if len(r.Growing) > 0 {
			add("partition_growth", "inspect_partition_assignment")
		}
	}
	switch {
	case n.Closing == 0:
		r.State = "empty"
	case r.Delta > 0:
		r.State = "growing"
	case r.Delta == 0:
		r.State = "flat"
	default:
		r.State = "shrinking"
	}
	if n.Dead > 0 {
		add("dead_letters", "inspect_failed_items")
	}
	if n.Closing > 0 && n.Workers == 0 {
		add("no_active_workers", "verify_consumer_membership")
	}
	if n.Arrivals > b.Arrivals {
		add("arrivals_up", "compare_producer_traffic")
	}
	if n.Success < b.Success && n.Closing > 0 {
		add("successes_down", "inspect_handler_latency")
	}
	if a := n.Attempts; a != nil {
		attemptRate := rate(n.Success + a.Failed)
		r.AttemptRate = &attemptRate
		if a.Retries > 0 && a.Failed > 0 {
			add("retries_and_failures", "group_errors_by_message_alias")
		}
	} else if n.Closing > 0 {
		add("attempts_unknown", "collect_retry_outcomes")
	}
	if t := s.Trace; t != nil {
		next := map[string]string{"mysql": "inspect_database_timing", "redis": "inspect_redis_client", "http": "inspect_upstream_latency"}[t.Dependency]
		if next == "" || t.HandlerMS <= 0 || t.WaitMS < 0 || t.WaitMS > t.HandlerMS {
			return report{}, errors.New("invalid handler sample")
		}
		if t.WaitMS >= t.HandlerMS-t.HandlerMS/2 {
			add("dependency_heavy_sample", next)
		}
	}
	if r.State == "shrinking" && n.Dead == 0 && len(r.Growing) == 0 && n.Workers > 0 {
		// Round up once using exact counts. Incoming work continues.
		net := n.Success - n.Arrivals
		eta := 1 + (n.Closing*sec-1)/net
		r.ETA = &eta
	}
	if len(r.Findings) == 0 {
		add("observe_trend", "compare_next_window")
	}
	return r, nil
}
