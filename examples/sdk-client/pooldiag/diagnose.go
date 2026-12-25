package main

import "database/sql"

type snapshot struct {
	Limit  int   `json:"limit"`
	InUse  int   `json:"in_use"`
	Idle   int   `json:"idle"`
	Waits  int64 `json:"wait_count_delta"`
	WaitUS int64 `json:"wait_duration_delta_us"`
}

// All samples refer to the same baseline and the same short-lived DB.
func sample(base, now sql.DBStats) snapshot {
	return snapshot{now.MaxOpenConnections, now.InUse, now.Idle,
		now.WaitCount - base.WaitCount, (now.WaitDuration - base.WaitDuration).Microseconds()}
}

type evidence struct {
	Transactions     int64  `json:"active_transactions"`
	ReturnedWithConn int    `json:"finished_handlers_holding_conn"`
	LockWaiters      *int64 `json:"simulated_lock_waiters"`
}

type report struct {
	Case           string   `json:"case"`
	Requests       int      `json:"requests"`
	Pressure       snapshot `json:"pressure"`
	Observed       evidence `json:"observed_at_pressure"`
	Settled        snapshot `json:"after_workers"`
	Canceled       int      `json:"canceled_borrowers"`
	ProbeAcquireUS *int64   `json:"probe_acquire_us"`
	ProbeWorkUS    *int64   `json:"probe_work_us"`
	ElapsedUS      int64    `json:"elapsed_us"`
	AfterCleanup   int      `json:"in_use_after_cleanup"`
	Next           string   `json:"next_check"`
}

// Select an investigation, never a configuration change. The scenario
// label, injected delay and driver internals are unavailable here.
func nextCheck(at, after snapshot, e evidence) string {
	switch {
	case at.Limit != after.Limit || at.Waits < 0 || at.WaitUS < 0 ||
		after.Waits < at.Waits || after.WaitUS < at.WaitUS:
		return "resample_same_pool"
	case e.ReturnedWithConn > 0 && after.InUse > 0:
		return "audit_connection_ownership"
	case e.LockWaiters != nil && *e.LockWaiters > 0:
		return "inspect_blocking_sessions"
	case e.Transactions > 0 && after.Waits > 0:
		return "inspect_transaction_lifetime"
	case after.Waits > 0 && e.LockWaiters == nil:
		return "collect_missing_lock_evidence"
	case after.Waits > 0 && after.InUse == 0:
		return "compare_arrivals_and_hold_times"
	case at.Limit > 0 && at.InUse == at.Limit && after.Waits == 0:
		return "observe_next_window"
	default:
		return "insufficient_evidence"
	}
}
