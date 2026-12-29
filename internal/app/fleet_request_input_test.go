package app

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestLinkRequestsScopeAndIdentity(t *testing.T) {
	ids := []string{"Z-Key", "a_B.1-2", "Z-Key", "a_b.1-2", "no-row"}
	rows := []evidenceRequest{
		{"a_b.1-2", "shop", "checkout", "failure"},
		{"Z-Key", "shop", "search", "success"},
		{"a_B.1-2", "shop", "checkout", "unknown"},
		{"Z-Key", "shop", "search", "success"},
		{"unmatched", "shop", "search", "failure"},
		{"a_b.1-2-extra", "shop", "checkout", "failure"},
	}
	beforeErrors, beforeRows := slices.Clone(ids), slices.Clone(rows)
	got, keys, gaps := linkRequests("shop", ids, rows)
	want := []blastRequest{{1, "shop", "search", "success"}, {2, "shop", "checkout", "unknown"}, {3, "shop", "checkout", "failure"}}
	if !slices.Equal(got, want) || gaps != 2 || !maps.Equal(keys, map[string]int{"Z-Key": 1, "a_B.1-2": 2, "a_b.1-2": 3}) {
		t.Fatal("wrong join scope, multiplicity or gaps")
	}
	if !slices.Equal(ids, beforeErrors) || !slices.Equal(rows, beforeRows) {
		t.Fatal("mutated input")
	}
	b, err := analyzeBlast("shop", blastEvidence{Requests: got})
	if err != nil || b.Success != 1 || b.Failed != 1 || b.Unknown != 1 || b.FailureRate != nil {
		t.Fatal(b, err)
	}
	for _, payload := range []any{got, b, rows[0]} {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			if strings.Contains(string(raw), id) {
				t.Fatal("leaked private identifier")
			}
		}
	}
	slices.Reverse(rows)
	slices.Reverse(ids)
	again, m, missing := linkRequests("shop", ids, rows)
	if !slices.Equal(again, got) || !maps.Equal(m, keys) || missing != gaps {
		t.Fatal("nondeterministic join")
	}
}

func TestLinkRequestsRejectUntrustedKeys(t *testing.T) {
	invalid := []string{"", "", "0", "00-0.0_0", "-", "none", "UNSET", "Unknown", "fAlSe", "n/a", "n.a.", "NA", "null", "nil", "missing", "undefined", "true", " x", "x\n", "hack?x", "x:", strings.Repeat("x", 129), "编号"}
	keys := append(slices.Clone(invalid), strings.Repeat("z", 128))
	var rows []evidenceRequest
	for _, id := range keys {
		rows = append(rows, evidenceRequest{id, "api", "ok", "success"})
	}
	got, m, n := linkRequests("api", keys, rows)
	if n != len(invalid) || len(got) != 1 || len(m) != 1 || m[keys[len(invalid)]] != 1 {
		t.Fatal("incorrect invalid/missing key handling")
	}
	for _, bad := range []evidenceRequest{
		{"x", "/raw", "submit", "failure"},
		{"x", "shop", "/v1/users/42?email=hidden", "failure"},
		{"x", "shop", "", "failure"},
		{"x", "shop", "x", "failure"},
		{"x", "shop", "y", "failure"},
		{"x", "x", "submit", "failure"},
		{"x", "shop", "pay", "success"},
		{"x", "worker", "submit", "success"},
	} {
		v, links, g := linkRequests("shop", []string{"x", "y", "x"}, []evidenceRequest{{"x", "shop", "submit", "success"}, bad})
		if len(v) > 0 || len(links) > 0 || g != 2 {
			t.Fatal("attributed an ambiguous entry")
		}
	}
}

func TestLinkRequestsRetriesAndIncompleteOutcomes(t *testing.T) {
	for _, outcome := range []string{"unknown", "failure", "", "ok", "200", "SUCCESS", "cancelled"} {
		rows := []evidenceRequest{{"t1", "shop", "submit", "success"}, {"t1", "shop", "submit", outcome}, {"t1", "shop", "submit", "success"}}
		for i := 0; i < 3; i++ {
			got, m, gaps := linkRequests("shop", []string{"t1", "t1"}, rows)
			if !slices.Equal(got, []blastRequest{{1, "shop", "submit", "unknown"}}) || len(m) != 1 || m["t1"] != 1 || gaps != 1 {
				t.Fatal("conflicting or incomplete attempts must stay unknown")
			}
			rows = append(rows[1:], rows[0])
		}
	}
}

func TestLinkRequestsCrossServiceNeedsChain(t *testing.T) {
	got, keys, gaps := linkRequests("worker", []string{"x"}, []evidenceRequest{{"x", "shop", "submit", "failure"}})
	if len(got) != 1 || keys["x"] != 1 || gaps != 0 {
		t.Fatal("lost upstream observation")
	}
	data := blastEvidence{Requests: got}
	b, err := analyzeBlast("worker", data)
	if err != nil || b.Unknown != 1 || b.Failed != 0 {
		t.Fatal(b, err)
	}
	data.Calls = []blastCall{{keys["x"], 1, "shop", "worker", "failed"}}
	b, err = analyzeBlast("worker", data)
	if err != nil || b.Failed != 1 || b.Unknown != 0 {
		t.Fatal(b, err)
	}
}

func TestLinkRequestsFailClosedAtBounds(t *testing.T) {
	var ids []string
	var rows []evidenceRequest
	for i := 0; i < 2049; i++ {
		id := fmt.Sprintf("trace-%04d", i)
		ids = append(ids, id)
		rows = append(rows, evidenceRequest{id, fmt.Sprintf("entry-%03d", i%256), "checkout", "success"})
	}
	got, m, gaps := linkRequests("entry-000", ids[:2048], rows)
	if len(got) != 2048 || len(m) != 2048 || gaps != 0 {
		t.Fatal("exact bound rejected")
	}
	for _, tc := range []struct {
		root string
		n    int
	}{{"entry-000", 2049}, {"additional", 256}, {"invalid/root", 1}} {
		v, k, n := linkRequests(tc.root, ids[:tc.n], rows)
		if len(v) != 0 || len(k) != 0 || n != tc.n {
			t.Fatal("oversize or invalid scope accepted")
		}
	}
}
