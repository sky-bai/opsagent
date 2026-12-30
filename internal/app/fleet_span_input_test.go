package app

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestLinkSpansIsolatedOrderedAndPrivate(t *testing.T) {
	traces := map[string]int{"private-a": 2, "private-b": 1}
	rows := []evidenceSpan{
		{"private-a", "secret-root", "", "api", "failed"},
		{"private-a", "secret-work", "secret-root", "worker", "failed"},
		{"private-a", "secret-inner", "secret-work", "worker", "ok"},
		{"private-a", "secret-leaf", "secret-inner", "store", "failed"},
		{"private-a", "secret-leaf", "secret-inner", "store", "failed"},
		{"private-a", "secret-root", "", "api", "failed"},
		{"private-b", "secret-root", "", "api", "ok"},
		{"private-b", "secret-work", "secret-root", "cache", "ok"},
		{"unrelated", "secret-root", "", "other", "failed"},
		{"unrelated", "secret-root", "secret-work", "api", "ok"},
	}
	want := []blastCall{{1, 1, "api", "cache", "ok"}, {2, 1, "api", "worker", "failed"}, {2, 2, "worker", "store", "failed"}}
	for i := 0; i < 2; i++ {
		calls, gaps := linkSpans(traces, rows)
		if gaps != 0 || !slices.Equal(calls, want) {
			t.Fatal(calls, gaps)
		}
		r, err := analyzeBlast("api", blastEvidence{Requests: []blastRequest{{1, "api", "read", "success"}, {2, "api", "submit", "failure"}}, Calls: calls})
		if err != nil || !slices.Equal(r.Candidates, []string{"store"}) || r.Gaps != 0 || r.Calls != 3 {
			t.Fatal(err, r)
		}
		body, err := json.Marshal([]any{rows, calls, r})
		if err != nil || strings.Contains(string(body), "private-") || strings.Contains(string(body), "secret-") {
			t.Fatal("raw keys serialized")
		}
		slices.Reverse(rows)
	}
}

func TestLinkSpansInvalidTraceNeverProducesAPrefix(t *testing.T) {
	selected := map[string]int{"trace": 1, "clean": 2}
	prefix := []evidenceSpan{
		{"clean", "root", "", "api", "ok"}, {"clean", "child", "root", "peer", "ok"},
		{"trace", "root", "", "api", "failed"}, {"trace", "child", "root", "worker", "failed"},
	}
	for _, tc := range []struct {
		name  string
		extra []evidenceSpan
	}{
		{"missing parent", []evidenceSpan{{"trace", "leaf", "absent", "db", "failed"}}},
		{"parent from another request", []evidenceSpan{{"clean", "foreign", "child", "storage", "ok"}, {"trace", "leaf", "foreign", "db", "failed"}}},
		{"conflicting status", []evidenceSpan{{"trace", "child", "root", "worker", "ok"}}},
		{"conflicting service", []evidenceSpan{{"trace", "child", "root", "db", "failed"}}},
		{"conflicting parent", []evidenceSpan{{"trace", "child", "leaf", "worker", "failed"}}},
		{"two roots", []evidenceSpan{{"trace", "leaf", "", "db", "failed"}}},
		{"span cycle", []evidenceSpan{{"trace", "u", "v", "store", "failed"}, {"trace", "v", "u", "db", "failed"}}},
		{"self loop", []evidenceSpan{{"trace", "leaf", "leaf", "db", "failed"}}},
		{"service cycle", []evidenceSpan{{"trace", "leaf", "child", "api", "ok"}}},
		{"successful retry", []evidenceSpan{{"trace", "new", "root", "worker", "ok"}}},
		{"converging service", []evidenceSpan{{"trace", "u", "root", "cache", "failed"}, {"trace", "v", "u", "worker", "failed"}}},
		{"trace alias", []evidenceSpan{{"trace", "leaf", "child", "clean", "failed"}}},
		{"span alias", []evidenceSpan{{"trace", "leaf", "child", "root", "failed"}}},
		{"invalid service", []evidenceSpan{{"trace", "leaf", "child", "db/json", "ok"}}},
		{"invalid status", []evidenceSpan{{"trace", "leaf", "child", "db", "200"}}},
		{"sentinel span", []evidenceSpan{{"trace", "000000", "child", "db", "failed"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := append(slices.Clone(prefix), tc.extra...)
			for i := 0; i < 2; i++ {
				got, gaps := linkSpans(selected, rows)
				if gaps != 1 || len(got) == 0 {
					t.Fatal(got, gaps)
				}
				for _, c := range got {
					if c.Request != 2 {
						t.Fatal("failed trace leaked through", got)
					}
				}
				slices.Reverse(rows)
			}
		})
	}
}

func TestLinkSpansMissingAndAmbiguousEntry(t *testing.T) {
	rows := []evidenceSpan{{"t", "root", "", "api", "ok"}, {"t", "child", "root", "db", "failed"}}
	for _, m := range []map[string]int{{"other": 1}, {"t": 0}, {"t": 1_000_000_001}, {"t": 2, "other": 2}} {
		if got, gaps := linkSpans(m, rows); len(got) != 0 || gaps != 1 {
			t.Fatal(got, gaps)
		}
	}
	for _, trace := range []string{"", "unknown", "NULL", "n.a.", "unset", "na", "-", "00000000", "bad id", "too/long", strings.Repeat("a", 129)} {
		for i := range rows {
			rows[i].Trace = trace
		}
		if got, gaps := linkSpans(map[string]int{trace: 1}, rows); len(got) != 0 || gaps != 1 {
			t.Fatal(got, gaps)
		}
	}
	if got, gaps := linkSpans(nil, rows); len(got) != 0 || gaps != 0 {
		t.Fatal(got, gaps)
	}
	if got, gaps := linkSpans(map[string]int{"a": 1, "b": 2, "c": 3}, []evidenceSpan{
		{"a", "child", "root", "db", "failed"},
		{"b", "root", "", "api", "ok"}, {"b", "child", "root", "api", "ok"},
	}); len(got) != 0 || gaps != 3 {
		t.Fatal(got, gaps)
	}
}

func TestLinkSpansUnknownAndParallelBranches(t *testing.T) {
	for _, status := range []string{"failed", "unknown", "ok"} {
		rows := []evidenceSpan{
			{"t", "root", "", "api", "failed"}, {"t", "child", "root", "worker", "failed"},
			{"t", "second", "root", "cache", status},
		}
		calls, gaps := linkSpans(map[string]int{"t": 1}, rows)
		if len(calls) != 2 || calls[0].Signal != status || calls[0].To != "cache" {
			t.Fatal(calls)
		}
		r, err := analyzeBlast("api", blastEvidence{Requests: []blastRequest{{1, "api", "orders", "failure"}}, Calls: calls})
		if err != nil {
			t.Fatal(err)
		}
		if status == "ok" {
			if gaps != 0 || !slices.Equal(r.Candidates, []string{"worker"}) {
				t.Fatal(gaps, r)
			}
		} else if gaps != 1 || r.Gaps != 1 || len(r.Candidates) != 0 {
			t.Fatal(gaps, r)
		}
	}
}

func TestLinkSpansLimits(t *testing.T) {
	m := map[string]int{}
	var rows []evidenceSpan
	for i := 1; i <= 1025; i++ {
		k := fmt.Sprintf("t%d", i)
		m[k] = i
		rows = append(rows, evidenceSpan{k, "root", "", "api", "ok"}, evidenceSpan{k, "child", "root", "worker", "ok"}, evidenceSpan{k, "leaf", "child", "db", "ok"})
		if i == 1024 {
			if got, gaps := linkSpans(m, rows); len(got) != 2048 || gaps != 0 {
				t.Fatal(len(got), gaps)
			}
		}
	}
	if got, gaps := linkSpans(m, rows); len(got) != 0 || gaps != 1025 {
		t.Fatal(len(got), gaps)
	}
	if got, gaps := linkSpans(m, make([]evidenceSpan, 8193)); len(got) != 0 || gaps != 1025 {
		t.Fatal(len(got), gaps)
	}
}

func TestLinkSpansEntryProjection(t *testing.T) {
	entries, lookup, missing := linkRequests("api", []string{"secret-third", "secret-first", "secret-first", "secret-second"}, []evidenceRequest{
		{"secret-first", "api", "submit", "failure"},
		{"secret-second", "api", "read", "success"},
		{"secret-fourth", "api", "submit", "failure"},
	})
	calls, gaps := linkSpans(lookup, []evidenceSpan{
		{"secret-first", "a", "", "api", "failed"},
		{"secret-first", "b", "a", "worker", "failed"},
		{"secret-first", "c", "b", "store", "failed"},
		{"secret-second", "a", "", "api", "ok"},
		{"secret-second", "b", "a", "cache", "ok"},
		{"secret-third", "a", "", "api", "failed"},
		{"secret-third", "b", "a", "unmatched", "failed"},
	})
	report, err := analyzeBlast("api", blastEvidence{Requests: entries, Calls: calls})
	if err != nil || missing != 1 || gaps != 0 || report.Calls != 3 || report.Requests != 2 || report.Failed != 1 || report.Success != 1 || !slices.Equal(report.Candidates, []string{"store"}) || slices.Contains(report.Downstream, "unmatched") {
		t.Fatal(err, missing, gaps, report)
	}
}
