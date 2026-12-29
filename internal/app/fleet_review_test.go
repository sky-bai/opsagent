package app

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestFleetReviewJoinedCLI(t *testing.T) {
	const ex = "../../examples/fleet/"
	args := []string{"fleet", "--file", ex + "windows.json", "--deployments", ex + "deployments.json", "--repo", t.TempDir(), "--requests", ex + "requests.json", "--repair", "--evidence", ex + "evidence.json", "--plan", "evidence-first", "--review", "preview"}
	var out bytes.Buffer
	if err := Run(context.Background(), args, &out); err != nil {
		t.Fatal(err)
	}
	var r fleetReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Versions) != 2 || r.Versions[0].Status != "digest_matched" || r.Versions[1].Status != "ambiguous" || r.RootCause != "unknown" || len(r.Repairs) != 2 || r.Investigation == nil {
		t.Fatal("missing local review or unsupported inference")
	}
	for _, item := range r.Repairs {
		if item.Status != map[string]string{"orders/redis": "candidate", "payments/mysql": "collect_evidence"}[item.Service+"/"+item.Kind] || item.Test == "" || item.Prerequisite == "" {
			t.Fatal(item)
		}
	}
	h := r.Investigation.Hypothesis
	if h.Kind != "redis" || len(h.Preview) != 2 {
		t.Fatal("expected linked Redis failure before unlinked signal")
	}
	for _, msg := range h.Preview {
		for _, marker := range []string{"orders", "payments", "r1", "r2", "demo-payments", "sha256:", strings.Repeat("b", 40), "start_ms", "application", "2026-01-01"} {
			if strings.Contains(msg.Content, marker) {
				t.Fatalf("preview leaked %s", marker)
			}
		}
	}
	var p struct {
		Sample map[string]fleetLinkedCounts `json:"request_sample"`
	}
	if json.Unmarshal([]byte(h.Preview[1].Content), &p) != nil || len(p.Sample) != 3 || p.Sample["redis"].FailedLinked != 1 || p.Sample["mysql"].SuccessfulLinked != 1 || p.Sample["mysql"].FailedLinked != 0 {
		t.Fatal(p)
	}
	out.Reset()
	if err := Run(context.Background(), append(args, "--format", "text"), &out); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"orders/redis [candidate]", "payments/mysql [collect_evidence]", "人工审核", "区间内事件", "回归"} {
		if !strings.Contains(out.String(), s) {
			t.Fatal(s)
		}
	}
}

func TestFleetReviewApplicationErrorStaysLocal(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("orders", fleetCleanWindow, fleetErrorWindow))
	r.RequestChecks = []fleetRequestCheck{{Service: "orders", Kind: "application", InRequest: 1, Failed: 1, FailedMatched: 1, Errors: 1}}
	if len(r.linkedCounts()) != 0 {
		t.Fatal("application is not a dependency")
	}
	items := suggestFleetRepairs(r)
	if len(items) != 1 || items[0].Status != "collect_evidence" || !strings.Contains(items[0].Evidence, "区间内") {
		t.Fatal(items)
	}
}
