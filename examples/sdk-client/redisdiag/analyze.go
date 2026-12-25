package main

import "errors"

// Each cut pairs Redis counters with a synchronized application counter.
// Epoch changes if either source restarts or resets its counters.
type cut struct {
	Node     string `json:"node"`
	Epoch    string `json:"epoch"`
	Second   int64  `json:"second"`
	Hits     int64  `json:"hits"`
	Misses   int64  `json:"misses"`
	Evicted  int64  `json:"evicted"`
	Expired  int64  `json:"expired"`
	Fallback *int64 `json:"mysql_fallback_queries,omitempty"`
}

type window struct {
	Hits     int64    `json:"hits"`
	Misses   int64    `json:"misses"`
	HitPct   *float64 `json:"hit_pct"`
	Evicted  int64    `json:"evicted"`
	Expired  int64    `json:"expired"`
	Fallback *int64   `json:"mysql_fallback_queries,omitempty"`
}

// Key traffic uses its own application-side denominator. Only opaque
// fixture aliases are available. Memory is independent of traffic.
type keySample struct {
	Alias string `json:"alias"`
	Reads int64  `json:"reads"`
	Bytes *int64 `json:"memory_bytes,omitempty"`
}

type call struct {
	Elapsed  int64 `json:"elapsed_ms"`
	PoolWait int64 `json:"pool_wait_ms"`
}

type sample struct {
	Cuts  [3]cut      `json:"cuts"`
	Reads int64       `json:"app_key_reads"`
	Keys  []keySample `json:"candidates,omitempty"`
	Call  *call       `json:"one_client_call,omitempty"`
}

type finding struct {
	Signal string `json:"signal"`
	Key    string `json:"key_alias,omitempty"`
	Next   string `json:"next_check"`
}

type report struct {
	Seconds  int64       `json:"window_seconds,omitempty"`
	Before   *window     `json:"before,omitempty"`
	Now      *window     `json:"now,omitempty"`
	Keys     []keySample `json:"candidates,omitempty"`
	Reads    int64       `json:"app_key_reads,omitempty"`
	Call     *call       `json:"one_client_call,omitempty"`
	Findings []finding   `json:"findings"`
}

func delta(a, b cut) (window, bool) {
	if b.Hits < a.Hits || b.Misses < a.Misses || b.Evicted < a.Evicted || b.Expired < a.Expired {
		return window{}, false
	}
	w := window{Hits: b.Hits - a.Hits, Misses: b.Misses - a.Misses, Evicted: b.Evicted - a.Evicted, Expired: b.Expired - a.Expired}
	if a.Fallback != nil && b.Fallback != nil {
		n := *b.Fallback - *a.Fallback
		if n < 0 {
			return window{}, false
		}
		w.Fallback = &n
	}
	if w.Hits > 0 || w.Misses > 0 {
		pct := 100 * float64(w.Hits) / (float64(w.Hits) + float64(w.Misses))
		w.HitPct = &pct
	}
	return w, true
}

func analyze(s sample) (report, error) {
	a, b, c := s.Cuts[0], s.Cuts[1], s.Cuts[2]
	for _, p := range s.Cuts {
		if p.Node == "" || p.Epoch == "" || p.Second < 0 || p.Hits < 0 || p.Misses < 0 || p.Evicted < 0 || p.Expired < 0 || (p.Fallback != nil && *p.Fallback < 0) {
			return report{}, errors.New("invalid counter sample")
		}
	}
	if a.Node != b.Node || b.Node != c.Node || a.Epoch != b.Epoch || b.Epoch != c.Epoch ||
		b.Second <= a.Second || c.Second-b.Second != b.Second-a.Second {
		return stop("scope_mismatch"), nil
	}
	prev, ok1 := delta(a, b)
	now, ok2 := delta(b, c)
	if !ok1 || !ok2 {
		return stop("counter_reset"), nil
	}

	r := report{Seconds: b.Second - a.Second, Before: &prev, Now: &now, Reads: s.Reads, Keys: s.Keys, Call: s.Call}
	add := func(signal, key, next string) { r.Findings = append(r.Findings, finding{signal, key, next}) }
	if prev.HitPct == nil || now.HitPct == nil {
		add("no_lookup_baseline", "", "verify_lookup_volume")
	} else if *prev.HitPct-*now.HitPct >= 10 {
		add("hit_rate_drop", "", "inspect_miss_distribution")
		if now.Evicted > prev.Evicted {
			add("evictions_up", "", "inspect_memory_policy")
		}
		if now.Expired > prev.Expired {
			add("expirations_up", "", "inspect_ttl_distribution")
		}
		if prev.Fallback == nil || now.Fallback == nil {
			add("fallback_unknown", "", "collect_tagged_fallbacks")
		}
	}
	if prev.Fallback != nil && now.Fallback != nil && now.Misses > prev.Misses && *now.Fallback > *prev.Fallback {
		add("misses_and_fallbacks_up", "", "trace_miss_to_mysql")
	}

	// Illustrative thresholds for a single workload. Check both dimensions
	// even when the same key satisfies both conditions.
	remaining := s.Reads
	if remaining < 0 {
		return report{}, errors.New("negative read count")
	}
	seen := map[string]bool{}
	for _, k := range s.Keys {
		if k.Alias == "" || seen[k.Alias] || k.Reads < 0 || k.Reads > remaining || (k.Bytes != nil && *k.Bytes < 0) {
			return report{}, errors.New("invalid candidate key")
		}
		remaining -= k.Reads
		seen[k.Alias] = true
		// For positive totals, ceil(total/5) avoids overflowing reads*5.
		if k.Reads >= 1000 && k.Reads >= (s.Reads-1)/5+1 {
			add("hot_candidate", k.Alias, "verify_key_rate_and_shard_load")
		}
		if k.Bytes != nil && *k.Bytes >= 1<<20 {
			add("large_candidate", k.Alias, "inspect_type_and_reply_bytes")
		}
	}
	if d := s.Call; d != nil {
		if d.Elapsed <= 0 || d.PoolWait < 0 || d.PoolWait > d.Elapsed {
			return report{}, errors.New("invalid client timing")
		}
		if d.PoolWait >= d.Elapsed-d.Elapsed/2 {
			add("client_pool_wait", "", "inspect_client_pool")
		}
	}
	if len(r.Findings) == 0 {
		add("inconclusive", "", "collect_more_evidence")
	}
	return r, nil
}

func stop(reason string) report {
	return report{Findings: []finding{{reason, "", "collect_aligned_counters"}}}
}
