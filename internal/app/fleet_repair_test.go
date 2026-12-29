package app

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestFleetRepairEvidence(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("svc", fleetCleanWindow, fleetErrorWindow), fleetServiceInput("other", fleetCleanWindow, fleetCleanWindow))
	r.RequestChecks = []fleetRequestCheck{
		{Service: "svc", Kind: "mq", Failed: 1, FailedMatched: 1, Errors: 1},
		{Service: "other", Kind: "redis", Failed: 1, FailedMatched: 1, Errors: 2},
		{Service: "svc", Kind: "mysql", Failed: 1, FailedMatched: 1, Successful: 1, SuccessfulMatched: 1, Errors: 1},
		{Service: "svc", Kind: "redis", Failed: 1, FailedMatched: 1, Successful: 1, Errors: 2},
	}
	revision := strings.Repeat("a", 40)
	r.Locations = []fleetLocation{{fleetFrame: fleetFrame{Service: "svc", File: "internal/private.go", Line: 7, Revision: revision}, Status: "revision_matched", Function: "Private"}}
	r.Versions = []fleetVersion{{Service: "svc", Status: "tag_candidate", Revision: revision}}
	got := suggestFleetRepairs(r)
	if len(got) != 3 {
		t.Fatal(got)
	}
	for i, k := range []string{"mysql", "redis", "mq"} {
		a := got[i]
		if a.Service != "svc" || a.Kind != k || a.Status != "candidate" || !strings.Contains(a.Prerequisite, "先核对部署") || a.Change == "" || a.Test == "" || a.Evidence == "" {
			t.Fatal(a)
		}
	}
	if !strings.Contains(got[0].Prerequisite, "成功请求也有关联") || !strings.Contains(got[2].Prerequisite, "补采") {
		t.Fatal(got)
	}
	slices.Reverse(r.RequestChecks)
	if !slices.Equal(got, suggestFleetRepairs(r)) {
		t.Fatal("input order changed suggestions")
	}
	r.Versions[0].Status = "digest_matched"
	got = suggestFleetRepairs(r)
	b, _ := json.Marshal(got)
	if !strings.Contains(got[0].Prerequisite, "逐请求复现") || strings.Contains(strings.ToLower(string(b)), "private") || strings.Contains(string(b), revision) {
		t.Fatal("service frame promoted to blame or disclosed")
	}
	r.Locations[0].Revision = strings.Repeat("b", 40)
	if !strings.Contains(suggestFleetRepairs(r)[0].Prerequisite, "先核对部署") {
		t.Fatal("revision mismatch ignored")
	}
}

func TestFleetRepairDoesNotPromoteClues(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("svc", fleetCleanWindow, fleetErrorWindow))
	r.Investigation = &fleetInvestigation{Hypothesis: fleetHypothesis{Kind: "mysql", Source: "model", Verdict: "observed"}, Rows: []fleetEvidence{{Service: "svc", Errors: 4, Redis: 2}}}
	got := suggestFleetRepairs(r)
	if len(got) != 1 || got[0].Kind != "application" || got[0].Status != "collect_evidence" {
		t.Fatal(got)
	}
	r.Investigation.Rows[0].Errors = 5
	got = suggestFleetRepairs(r)
	if len(got) != 1 || got[0].Kind != "redis" || got[0].Status != "collect_evidence" {
		t.Fatal(got)
	}
	r.Investigation = nil
	for _, c := range []fleetRequestCheck{
		{Keywords: 1}, {TimeMismatch: 1}, {Unlinked: 1}, {UnknownEvents: 1},
		{Failed: 2, Successful: 2, SuccessfulMatched: 1},
		{Failed: 1, FailedMatched: 1, Slow: 1},
	} {
		c.Kind, c.Service = "mq", "svc"
		r.RequestChecks = []fleetRequestCheck{c}
		got := suggestFleetRepairs(r)
		if len(got) != 1 || got[0].Kind != "mq" || got[0].Status != "collect_evidence" || got[0].Change == "" || got[0].Test == "" || got[0].Evidence == "" {
			t.Fatal(c, got)
		}
	}
}
