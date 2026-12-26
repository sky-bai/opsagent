package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func signals(r report) string {
	var names []string
	for _, f := range r.Findings {
		names = append(names, f.Signal)
	}
	return strings.Join(names, ",")
}

func TestCases(t *testing.T) {
	for name, want := range map[string]string{
		"hot":      "hot_candidate",
		"big":      "large_candidate",
		"both":     "hot_candidate,large_candidate",
		"eviction": "hit_rate_drop,evictions_up,misses_and_fallbacks_up",
		"expiry":   "hit_rate_drop,expirations_up",
		"ratio":    "hit_rate_drop",
		"missing":  "hit_rate_drop,fallback_unknown",
		"client":   "client_pool_wait",
		"idle":     "no_lookup_baseline",
		"reset":    "counter_reset",
		"other":    "scope_mismatch",
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			if err := run(name, false, &out); err != nil {
				t.Fatal(err)
			}
			var r report
			if err := json.Unmarshal(out.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
			if signals(r) != want {
				t.Fatal(out.String())
			}
			for _, f := range r.Findings {
				if f.Next == "" {
					t.Fatal("missing next check")
				}
			}
			if name == "other" || name == "reset" {
				if r.Now != nil || r.Before != nil {
					t.Fatal("used incompatible cuts")
				}
				return
			}
			if r.Seconds != 900 || r.Before == nil || r.Now == nil || r.Before.HitPct == nil || *r.Before.HitPct != 98 {
				t.Fatal(out.String())
			}
			if name == "idle" && r.Now.HitPct != nil {
				t.Fatal("no lookups is unknown")
			}
			if name == "missing" && r.Now.Fallback != nil {
				t.Fatal("unknown fallback became zero")
			}
			if name == "ratio" || name == "eviction" {
				wantQueries := map[string]int64{"ratio": 80, "eviction": 3200}
				if r.Now.HitPct == nil || *r.Now.HitPct != 60 || r.Now.Fallback == nil || *r.Now.Fallback != wantQueries[name] {
					t.Fatal(out.String())
				}
			}
		})
	}
	var out bytes.Buffer
	if err := run("hot", true, &out); err != nil || !bytes.Contains(out.Bytes(), []byte("cuts")) {
		t.Fatal(err, out.String())
	}
	if err := run("unknown", false, &out); err == nil {
		t.Fatal("accepted unknown case")
	}
}

func TestHitRateDropBoundary(t *testing.T) {
	for _, tc := range []struct {
		name         string
		hits, misses int64
		wantPct      float64
		want         finding
	}{
		{"9 points", 8900, 1100, 89, finding{Signal: "inconclusive", Next: "collect_more_evidence"}},
		{"10 points", 8800, 1200, 88, finding{Signal: "hit_rate_drop", Next: "inspect_miss_distribution"}},
		{"11 points", 8700, 1300, 87, finding{Signal: "hit_rate_drop", Next: "inspect_miss_distribution"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mid := cut{"node-a", "epoch-1", 900, 9800, 200, 2, 30, count(160)}
			s := sample{Cuts: [3]cut{
				{"node-a", "epoch-1", 0, 0, 0, 0, 0, count(0)},
				mid,
				{"node-a", "epoch-1", 1800, mid.Hits + tc.hits, mid.Misses + tc.misses, 4, 60, count(320)},
			}}
			r, err := analyze(s)
			if err != nil {
				t.Fatal(err)
			}
			if r.Before == nil || r.Now == nil || r.Before.HitPct == nil || r.Now.HitPct == nil {
				t.Fatalf("missing hit rate: %+v", r)
			}
			if *r.Before.HitPct != 98 || *r.Now.HitPct != tc.wantPct {
				t.Errorf("hit rates = %g%% -> %g%%, want 98%% -> %g%%", *r.Before.HitPct, *r.Now.HitPct, tc.wantPct)
			}
			if !slices.Equal(r.Findings, []finding{tc.want}) {
				t.Errorf("findings = %+v, want only %+v", r.Findings, tc.want)
			}
		})
	}
}

func TestBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		change     func(*sample)
	}{
		{"restart", "scope_mismatch", func(s *sample) { s.Cuts[1].Epoch = "new" }},
		{"duration", "scope_mismatch", func(s *sample) { s.Cuts[2].Second++ }},
		{"app reset", "counter_reset", func(s *sample) { s.Cuts[2].Fallback = count(5) }},
		{"exact", "hot_candidate,large_candidate", func(s *sample) { s.Keys = []keySample{{"K1", 2000, count(1 << 20)}} }},
		{"fraction", "inconclusive", func(s *sample) { s.Reads++; s.Keys = []keySample{{"K1", 2000, count((1 << 20) - 1)}} }},
		{"tiny sample", "inconclusive", func(s *sample) { s.Reads = 20; s.Keys = []keySample{{"K1", 20, nil}} }},
		{"more traffic", "misses_and_fallbacks_up", func(s *sample) { s.Cuts[2].Hits += 9800; s.Cuts[2].Misses += 200; s.Cuts[2].Fallback = count(50480) }},
		{"duplicate", "", func(s *sample) { s.Keys = []keySample{{Alias: "K1"}, {Alias: "K1"}} }},
		{"excess", "", func(s *sample) { s.Reads = 10; s.Keys = []keySample{{"K1", 9, nil}, {"K2", 2, nil}} }},
		{"bad clock", "", func(s *sample) { s.Call = &call{10, 11} }},
		{"negative", "", func(s *sample) { s.Cuts[0].Misses = -1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := example("hot")
			s.Keys = nil
			tc.change(&s)
			r, err := analyze(s)
			if (err != nil) != (tc.want == "") || signals(r) != tc.want {
				t.Fatalf("%+v %v", r, err)
			}
		})
	}
}

func TestIndependentKeys(t *testing.T) {
	s, _ := example("hot")
	s.Keys = append(s.Keys, keySample{"K2", 12, count(8 << 20)})
	r, err := analyze(s)
	if err != nil || !slices.Equal(r.Findings, []finding{
		{"hot_candidate", "K1", "verify_key_rate_and_shard_load"},
		{"large_candidate", "K2", "inspect_type_and_reply_bytes"},
	}) {
		t.Fatal(r, err)
	}
}
