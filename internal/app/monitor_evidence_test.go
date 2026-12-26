package app

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMonitorEvidenceBuiltins(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	m := newTestMonitor(t)
	samples, _ := demoSamples(now, 0)
	sample := func(source string, metrics map[string]int) sourceSample {
		return sourceSample{Source: source, Start: now.Add(-time.Minute), End: now, Metrics: metrics}
	}
	samples = append(samples,
		sample("logs", map[string]int{"pool_timeouts": 5, "upstream_errors": 2, "consumer_errors": 3}),
		sample("rabbitmq", map[string]int{"previous_lag": 5, "lag": 8, "in_per_s": 7, "out_per_s": 4}),
		sample("aliyun", map[string]int{"cpu_pct": 97}),
	)
	for _, kind := range []string{"outcomes", "cri"} {
		metrics := outcomeReport{}.metrics()
		if kind == "cri" {
			metrics = criReport{}.metrics()
			metrics["p95_ms"] = 1600
		}
		metrics["matched"], metrics["failure"], metrics["http_200_failures"], metrics["decidable"] = 1, 1, 1, 1
		samples = append(samples, sample(kind, metrics))
	}
	for _, s := range samples {
		e, err := m.summarize(now, []sourceSample{s}, nil)
		if err != nil {
			t.Fatal(err)
		}
		in, err := e.modelEvidence()
		if err != nil || len(in.Candidates) != len(e.Findings) || len(in.Candidates) == 0 {
			t.Fatalf("source %s: %v, %+v", s.Source, err, in)
		}
		encoded, _ := json.Marshal(s.Metrics)
		if !strings.HasSuffix(in.Facts[s.Source], "metrics="+string(encoded)) {
			t.Fatalf("missing built-in metric for %s: %v", s.Source, in.Facts)
		}
		seen := map[string]bool{}
		for i, c := range in.Candidates {
			if c.ID != fmt.Sprintf("c%d", i+1) || !slices.Equal(c.Support, e.Findings[i].Sources) ||
				c.Question == "" || seen[c.Question] {
				t.Fatalf("ambiguous or reordered candidate: %+v", c)
			}
			seen[c.Question] = true
		}
	}
}

func TestMonitorEvidencePrivacy(t *testing.T) {
	now := time.Date(2026, 1, 3, 1, 0, 0, 0, time.UTC)
	e := incident{
		ID: "private-id", Service: "private-service", At: now, Missing: []string{"redis"},
		Sources: []string{"private-service"}, Signals: []string{"private-query"},
		Samples: []sourceSample{{
			Service: "private-instance", Source: "api", End: now.Add(-time.Second), Start: now.Add(-3 * time.Second),
			Metrics: map[string]int{"p95_ms": 3000, "private-counter": 123456, "cpu_pct": 90},
		}},
		Findings: []Finding{{Sources: []string{"api"}, Hypothesis: "read /private/log", Verify: "private-key"}},
	}
	in, err := e.modelEvidence()
	if err != nil {
		t.Fatal(err)
	}
	e.Missing[0], e.Findings[0].Sources[0] = "private", "private"
	b, err := json.Marshal(in)
	if err != nil || strings.Contains(string(b), "private") || strings.Contains(string(b), "2026") ||
		in.Facts["api"] != "age_ms=1000 span_ms=2000 metrics={\"p95_ms\":3000}" ||
		!slices.Equal(in.Missing, []string{"redis"}) || !slices.Equal(in.Candidates[0].Support, []string{"api"}) {
		t.Fatal("unexpected evidence", string(b), err)
	}
}

func TestMonitorEvidenceRejectsUnsafeInputs(t *testing.T) {
	for _, invalidate := range []func(*incident){
		func(e *incident) { e.Findings = nil },
		func(e *incident) { e.Missing = []string{"private"} },
		func(e *incident) { e.Samples[0].Source = "private" },
		func(e *incident) { e.Samples = append(e.Samples, e.Samples[0]) },
		func(e *incident) { e.Samples[0].Metrics = map[string]int{"private": 4} },
		func(e *incident) { e.Findings[0].Sources = nil },
		func(e *incident) { e.Findings[0].Sources = []string{"api", "private"} },
		func(e *incident) { e.Findings[0].Sources = []string{"redis"} },
		func(e *incident) { e.Findings[0].Sources = []string{"private"} },
		func(e *incident) {
			e.Findings[0].Sources = []string{"logs"}
			e.Samples[0] = sourceSample{Source: "logs", Metrics: map[string]int{"pool_timeouts": 2}}
			e.Findings[0].Hypothesis = "存在连接等待压力 private"
		},
	} {
		e := incident{Samples: []sourceSample{{Source: "api", Metrics: map[string]int{"p95_ms": 3000}}},
			Findings: []Finding{{Sources: []string{"api"}}}}
		invalidate(&e)
		in, err := e.modelEvidence()
		if err == nil || strings.Contains(err.Error(), "private") || len(in.Facts)+len(in.Candidates)+len(in.Missing) != 0 {
			t.Fatalf("accepted unsafe input: %+v, %v", in, err)
		}
	}
}
