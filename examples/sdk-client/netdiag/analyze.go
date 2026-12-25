package main

import (
	"errors"
	"time"
)

// A fixed public egress link and a window of cumulative byte counters.
// Epoch must change on reset. Limit is the effective cap during this window.
type scope struct {
	Link    string `json:"link"`
	Epoch   string `json:"epoch"`
	Start   int64  `json:"start_s"`
	Seconds int64  `json:"seconds"`
}

type observation struct {
	Scope         scope  `json:"scope"`
	Before        int64  `json:"tx_bytes_start"`
	After         int64  `json:"tx_bytes_end"`
	Limit         int64  `json:"limit_mbps,omitempty"`
	DropPPS       *int64 `json:"egress_limit_drops_pps,omitempty"`
	DownloadBytes *int64 `json:"download_wire_bytes,omitempty"`
}

type path struct {
	For       scope `json:"for"`
	RTTBefore int64 `json:"previous_rtt_ms"`
	RTT       int64 `json:"rtt_ms"`
	Lost      int64 `json:"lost_probes"`
	Probes    int64 `json:"probes"`
	Errors    int64 `json:"failed_dials"`
	Dials     int64 `json:"dial_attempts"`
}

// Microseconds since the start of one completed HTTP GET, through body EOF.
// Acquisition includes any queueing and connection setup.
type timeline struct {
	GotConn int64 `json:"got_conn_us"`
	Wrote   int64 `json:"wrote_request_us"`
	First   int64 `json:"first_response_byte_us"`
	EOF     int64 `json:"eof_us"`
	Reused  bool  `json:"reused"`
}

type sample struct {
	Link *observation `json:"egress,omitempty"`
	Path *path        `json:"path,omitempty"`
	Call *timeline    `json:"one_http_get,omitempty"`
}

type finding struct {
	Signal string `json:"signal"`
	Next   string `json:"next_check"`
}

type phases struct {
	Acquire int64 `json:"acquire_us"`
	Write   int64 `json:"write_us"`
	Wait    int64 `json:"wait_first_byte_us"`
	Read    int64 `json:"first_byte_to_eof_us"`
	Reused  bool  `json:"reused"`
}

type report struct {
	Mbps          *float64  `json:"egress_mbps,omitempty"`
	Util          *float64  `json:"utilization_pct,omitempty"`
	DownloadShare *float64  `json:"download_share_pct,omitempty"`
	DropPPS       *int64    `json:"egress_limit_drops_pps,omitempty"`
	Loss          *float64  `json:"probe_loss_pct,omitempty"`
	DialFailure   *float64  `json:"dial_failure_pct,omitempty"`
	Phases        *phases   `json:"http,omitempty"`
	Findings      []finding `json:"findings"`
}

func percent(n, total int64) *float64 {
	if total == 0 {
		return nil
	}
	p := 100 * float64(n) / float64(total)
	return &p
}

func stop(reason string) report {
	return report{Findings: []finding{{reason, "align_link_and_window"}}}
}

func analyze(s sample) (report, error) {
	var r report
	add := func(signal, next string) { r.Findings = append(r.Findings, finding{signal, next}) }
	o := s.Link
	if s.Path != nil && (o == nil || s.Path.For != o.Scope) {
		return stop("scope_mismatch"), nil
	}
	if o != nil {
		if o.Scope.Link == "" || o.Scope.Epoch == "" || o.Scope.Start < 0 || o.Scope.Seconds <= 0 || o.Before < 0 || o.After < 0 || o.Limit < 0 || (o.DropPPS != nil && *o.DropPPS < 0) {
			return report{}, errors.New("invalid egress sample")
		}
		if o.After < o.Before {
			return stop("counter_reset"), nil
		}
		bytes := o.After - o.Before
		mbps := float64(bytes) * 8 / float64(o.Scope.Seconds) / 1e6
		r.Mbps = &mbps
		if o.Limit == 0 {
			add("limit_unknown", "identify_effective_egress_cap")
		} else {
			pct := 100 * mbps / float64(o.Limit)
			r.Util = &pct
			if pct >= 90 {
				add("near_cap", "inspect_shorter_egress_windows")
			}
		}
		r.DropPPS = o.DropPPS
		if o.DropPPS != nil && *o.DropPPS > 0 {
			add("limit_drops_observed", "align_drops_with_slow_requests")
		}
		if d := o.DownloadBytes; d != nil {
			if *d < 0 || *d > bytes {
				return report{}, errors.New("download bytes outside egress total")
			}
			r.DownloadShare = percent(*d, bytes)
			if r.DownloadShare != nil && *r.DownloadShare >= 50 {
				add("download_heavy", "inspect_download_concurrency")
			}
		}
	}
	if p := s.Path; p != nil {
		if p.RTTBefore < 0 || p.RTT < 0 || p.Lost < 0 || p.Lost > p.Probes || p.Errors < 0 || p.Errors > p.Dials {
			return report{}, errors.New("invalid path sample")
		}
		r.Loss = percent(p.Lost, p.Probes)
		r.DialFailure = percent(p.Errors, p.Dials)
		if p.RTTBefore > 0 && p.RTT/2 >= p.RTTBefore {
			add("rtt_up", "compare_peer_path_rtt")
		}
		if p.Lost > 0 {
			add("probe_loss", "compare_retransmits_and_peer_loss")
		}
		if p.Errors > 0 {
			add("dial_errors", "group_dial_failures_by_stage")
		}
	}
	if t := s.Call; t != nil {
		if t.GotConn < 0 || t.Wrote < t.GotConn || t.First < t.Wrote || t.EOF < t.First || t.EOF <= 0 {
			return report{}, errors.New("missing or unordered HTTP events")
		}
		r.Phases = &phases{t.GotConn, t.Wrote - t.GotConn, t.First - t.Wrote, t.EOF - t.First, t.Reused}
		half := t.EOF - t.EOF/2
		if t.EOF >= int64(20*time.Millisecond/time.Microsecond) {
			if r.Phases.Acquire >= half {
				if t.Reused {
					add("acquire_heavy", "inspect_client_pool_and_scheduling")
				} else {
					add("acquire_heavy", "split_pool_dns_tcp_tls")
				}
			}
			if r.Phases.Write >= half {
				add("write_heavy", "inspect_request_write")
			}
			if r.Phases.Wait >= half {
				add("first_byte_wait", "compare_upstream_trace")
			}
			if r.Phases.Read >= half {
				add("response_read", "inspect_response_bytes_and_streaming")
			}
		}
	}
	if len(r.Findings) == 0 {
		add("inconclusive", "collect_peer_and_request_samples")
	}
	return r, nil
}
