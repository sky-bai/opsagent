package app

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestBlastRequestScope(t *testing.T) {
	total := 2
	data := blastEvidence{
		Requests: []blastRequest{{952731, "api", "submit", "failure"}, {952731, "api", "submit", "failure"}, {952732, "api", "submit", "success"}},
		Calls: []blastCall{
			{952731, 1, "api", "worker", "failed"},
			{952731, 2, "worker", "store", "failed"},
			{952731, 2, "worker", "store", "failed"},
			{952732, 1, "api", "worker", "ok"},
			{952732, 2, "worker", "cache", "failed"},
		},
		Coincident: []string{"orders", "orders", "store", "api"},
		Total:      &total,
	}
	r, e := analyzeBlast("worker", data)
	if e != nil || r.Requests != 2 || r.Failed != 1 || r.Success != 1 || r.Unknown != 0 || r.Calls != 4 || r.Services != 4 || r.Routes != 1 || r.FailedRoutes != 1 || r.Gaps != 0 || r.FailureRate == nil || *r.FailureRate != 0.5 {
		t.Fatal(r, e)
	}
	if !slices.Equal(r.Candidates, []string{"store"}) || !slices.Equal(r.Upstream, []string{"api"}) || !slices.Equal(r.Downstream, []string{"cache", "store"}) || !slices.Equal(r.Coincident, []string{"orders"}) {
		t.Fatal(r)
	}
	if len(r.Affected) != 1 || r.Affected[0].Entry != "api" || r.Affected[0].Failed != 1 || len(r.Affected[0].Endpoint) != 16 {
		t.Fatal(r.Affected)
	}
	if len(r.Edges) != 3 || r.Edges[0] != (blastEdge{"api", "worker", 2, 1, 0}) {
		t.Fatal(r)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "95273") || strings.Contains(string(raw), "submit") {
		t.Fatal("leaked identifiers")
	}
	slices.Reverse(data.Requests)
	slices.Reverse(data.Calls)
	a, e := analyzeBlast("worker", data)
	if e != nil || !reflect.DeepEqual(r, a) {
		t.Fatal("unstable report", a, e)
	}
}

func TestBlastUnknownDenominator(t *testing.T) {
	n := 3
	data := blastEvidence{Requests: []blastRequest{{1, "api", "submit", "success"}, {1, "api", "submit", "failure"}, {2, "api", "read", "unknown"}, {3, "api", "read", "failure"}}, Total: &n}
	r, e := analyzeBlast("api", data)
	if e != nil || r.Requests != 3 || r.Conflicts != 1 || r.Unknown != 2 || r.Failed != 1 || r.FailureRate != nil || r.Gaps != 3 || r.Routes != 2 {
		t.Fatal(r, e)
	}
	data.Requests = data.Requests[:1]
	r, e = analyzeBlast("api", data)
	if e != nil || r.FailureRate != nil {
		t.Fatal(r, e)
	}
	n = 1
	r, e = analyzeBlast("api", data)
	if e != nil || r.FailureRate == nil || *r.FailureRate != 0 {
		t.Fatal(r, e)
	}
	data.Total = nil
	r, e = analyzeBlast("api", data)
	if e != nil || r.FailureRate != nil {
		t.Fatal(r, e)
	}
	r, e = analyzeBlast("api", blastEvidence{Coincident: []string{"worker"}})
	if e != nil || r.Services != 0 || r.Requests != 0 || r.Calls != 0 || r.FailureRate != nil || !slices.Equal(r.Coincident, []string{"worker"}) {
		t.Fatal(r, e)
	}
}

func TestBlastDirectionAndGaps(t *testing.T) {
	data := blastEvidence{
		Requests: []blastRequest{{1, "api", "submit", "failure"}, {2, "api", "submit", "failure"}, {3, "api", "submit", "failure"}, {4, "api", "submit", "failure"}, {5, "api", "submit", "failure"}},
		Calls: []blastCall{
			{1, 1, "api", "a", "failed"}, {1, 2, "a", "api", "failed"},
			{2, 1, "api", "a", "failed"}, {2, 2, "api", "b", "failed"},
			{3, 1, "a", "z", "failed"},
			{4, 1, "api", "b", "unknown"},
			{5, 1, "api", "b", "ok"}, {5, 2, "b", "store", "failed"},
		},
	}
	r, e := analyzeBlast("api", data)
	if e != nil || len(r.Candidates) > 0 || r.Gaps != 5 || r.Cycles != 1 || r.Disconnected != 1 || r.Ambiguous != 1 || r.Calls != 7 || slices.Contains(r.Downstream, "z") {
		t.Fatal(r, e)
	}
	r, e = analyzeBlast("store", data)
	if e != nil || r.Unknown != 4 || r.Failed != 1 || r.Calls != 2 || r.Services != 3 || r.Gaps != 5 || len(r.Candidates) != 0 {
		t.Fatal(r, e)
	}
}

func TestBlastRejectInvalid(t *testing.T) {
	n := 0
	req := []blastRequest{{1, "api", "orders", "failure"}}
	many := []string{}
	for i := 0; i < 256; i++ {
		many = append(many, fmt.Sprintf("n%d", i))
	}
	for i, data := range []blastEvidence{
		{Total: &n, Requests: req},
		{Requests: append(slices.Clone(req), blastRequest{1, "other", "orders", "failure"})},
		{Requests: []blastRequest{{0, "api", "orders", "success"}}},
		{Requests: []blastRequest{{1, "api", "/raw?user=secret", "success"}}},
		{Requests: []blastRequest{{1, "api", "orders", "200"}}},
		{Requests: req, Calls: []blastCall{{1, 1, "api", "b", "failed"}, {1, 1, "api", "b", "ok"}}},
		{Requests: req, Calls: []blastCall{{2, 1, "api", "b", "failed"}}},
		{Requests: req, Calls: []blastCall{{1, 1, "api", "b", "observed"}}},
		{Requests: req, Coincident: []string{"a\nb"}},
		{Requests: req, Coincident: many},
		{Requests: make([]blastRequest, 2049)},
		{Calls: make([]blastCall, 2049)},
	} {
		if _, e := analyzeBlast("api", data); e == nil {
			t.Fatal(i)
		}
	}
	if _, e := analyzeBlast("", blastEvidence{}); e == nil {
		t.Fatal("empty root accepted")
	}
}

func TestBlastBranchesCannotProveCause(t *testing.T) {
	for _, calls := range [][]blastCall{
		{{1, 1, "api", "store", "failed"}, {1, 2, "api", "store", "ok"}},
		{{1, 1, "api", "a", "failed"}, {1, 2, "api", "b", "failed"}, {1, 3, "a", "store", "failed"}, {1, 4, "b", "store", "failed"}},
	} {
		data := blastEvidence{Requests: []blastRequest{{1, "api", "orders", "failure"}}, Calls: calls}
		r, err := analyzeBlast("api", data)
		if err != nil || r.Ambiguous != 1 || r.Gaps != 1 || r.FailedEntries != 1 || len(r.Candidates) > 0 {
			t.Fatal(r, err)
		}
	}
}
