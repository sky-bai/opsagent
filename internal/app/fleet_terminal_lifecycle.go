package app

// Device: sent -> accepted (optional) -> receipt_success | receipt_failure | receipt_cancelled.
// Job: queued or started -> running (optional) -> succeeded | failed | cancelled.
// Both accept explicit timeout. Only sent/queued/started may carry deadline_us.
// All times are offsets from the same window start, in microseconds.
type terminalEvent struct {
	ID       int    `json:"id"`
	Attempt  int    `json:"attempt"`
	At       *int64 `json:"at_us"`
	State    string `json:"state"`
	Deadline *int64 `json:"deadline_us,omitempty"`
}

// Attempts = Success + Failure + Cancelled + TimedOut + Pending + Overdue + Orphan + Conflict.
// Late counts confirmed results after the deadline or after an explicit timeout.
// Retries counts attempts numbered > 1. Duplicates counts identical repeated rows.
type terminalLifecycle struct {
	Attempts   int `json:"attempts"`
	Success    int `json:"success"`
	Failure    int `json:"failure"`
	Cancelled  int `json:"cancelled"`
	TimedOut   int `json:"timed_out"`
	Pending    int `json:"pending"`
	Overdue    int `json:"overdue"`
	Orphan     int `json:"orphan"`
	Conflict   int `json:"conflict"`
	Late       int `json:"late"`
	Retries    int `json:"retries"`
	Duplicates int `json:"duplicates"`
}

// One in-memory attempt accumulates bounds instead of trusting input order.
// A negative time means the corresponding observation is absent.
type terminalAttempt struct {
	start, deadline        int64
	earliest, lastProgress int64
	timeout, result        int64
	outcome                string
	conflict               bool
}

func analyzeTerminalEvents(scope string, events []terminalEvent, windowUS int64) (terminalLifecycle, error) {
	if windowUS <= 0 || windowUS > 3_600_000_000 || len(events) > 2048 || (scope != "device" && scope != "job") {
		return terminalLifecycle{}, errTerminalEvidence
	}
	return summarizeTerminalEvents(scope, events, windowUS)
}

// Input has already been bounded per upload. For a joined cohort the caller
// translates each valid single-window offset onto a common time axis.
func summarizeTerminalEvents(scope string, events []terminalEvent, windowUS int64) (terminalLifecycle, error) {
	start, progress, success, failure, cancel := "sent", "accepted", "receipt_success", "receipt_failure", "receipt_cancelled"
	if scope == "job" {
		start, progress, success, failure, cancel = "queued", "running", "succeeded", "failed", "cancelled"
	}
	type key struct{ id, attempt int }
	type row struct {
		key
		at, deadline int64
		state        string
	}
	seen := make(map[row]bool)
	buckets := make(map[key]*terminalAttempt)
	var summary terminalLifecycle
	for _, e := range events {
		if e.ID < 1 || e.ID > 65535 || e.Attempt < 1 || e.Attempt > 65535 || e.At == nil || *e.At < 0 || *e.At >= windowUS {
			return terminalLifecycle{}, errTerminalEvidence
		}
		// A collector may observe an explicit step start without observing a
		// queue. Treat that as the anchor only for the step being measured.
		if scope == "job" && e.State == "started" {
			e.State = start
		}
		at, deadline := *e.At, int64(-1)
		if e.Deadline != nil {
			if e.State != start || *e.Deadline < at {
				return terminalLifecycle{}, errTerminalEvidence
			}
			deadline = *e.Deadline
		}
		k := key{e.ID, e.Attempt}
		r := row{k, at, deadline, e.State}
		if seen[r] {
			summary.Duplicates++
			continue
		}
		seen[r] = true
		a := buckets[k]
		if a == nil {
			a = &terminalAttempt{start: -1, deadline: -1, earliest: at, lastProgress: -1, timeout: -1, result: -1}
			buckets[k] = a
			if e.Attempt > 1 {
				summary.Retries++
			}
		}
		a.earliest = min(a.earliest, at)
		switch e.State {
		case start:
			if a.start >= 0 {
				a.conflict = true
			}
			a.start, a.deadline = at, deadline
		case progress:
			a.lastProgress = max(a.lastProgress, at)
		case "timeout":
			a.timeout = max(a.timeout, at)
		case success, failure, cancel:
			if a.result >= 0 && a.outcome != e.State {
				a.conflict = true
			}
			if a.result < 0 || at < a.result {
				a.result, a.outcome = at, e.State
			}
		default:
			return terminalLifecycle{}, errTerminalEvidence
		}
	}

	summary.Attempts = len(buckets)
	for _, a := range buckets {
		switch {
		case a.conflict || a.start > a.earliest || a.result >= 0 && (a.lastProgress > a.result || a.timeout >= a.result):
			summary.Conflict++
		case a.start < 0:
			summary.Orphan++
		case a.result >= 0:
			switch a.outcome {
			case success:
				summary.Success++
			case failure:
				summary.Failure++
			case cancel:
				summary.Cancelled++
			}
			if a.timeout >= 0 || a.deadline >= 0 && a.result > a.deadline {
				summary.Late++
			}
		case a.timeout >= 0:
			summary.TimedOut++
		case a.deadline >= 0 && a.deadline < windowUS:
			summary.Overdue++
		default:
			summary.Pending++
		}
	}
	return summary, nil
}
