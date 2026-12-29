package app

import (
	"slices"
	"strings"
	"testing"
)

func gradeFinding(name string, n int) fleetFinding {
	return fleetFinding{fleetSeries: fleetSeries{Service: name, Source: "private-source", Windows: []*fleetWindow{{Lines: 100, Labeled: 100, Errors: n}}}}
}
func TestIncidentGradeRPC(t *testing.T) {
	const service = "private-service"
	r := fleetReport{Services: []fleetFinding{gradeFinding(service, 2)}}
	for _, tc := range []struct {
		level, reason string
		c             terminalCodeSummary
	}{
		{"urgent", "system_fault", terminalCodeSummary{Fault: 1}},
		{"urgent", "transport_failed", terminalCodeSummary{TransportFailed: 1}},
		{"review", "code_unknown", terminalCodeSummary{MissingCode: 1}},
		{"review", "code_unknown", terminalCodeSummary{TransportUnknown: 1}},
		{"review", "code_unknown", terminalCodeSummary{Unknown: 1}},
		{"review", "code_unknown", terminalCodeSummary{MissingMethod: 1}},
		{"info", "parameter", terminalCodeSummary{Parameter: 1}},
		{"info", "rejection", terminalCodeSummary{Rejection: 1}},
		{"info", "success", terminalCodeSummary{Success: 1}},
	} {
		tc.c.Total = 1
		item := terminalReport{Service: service, Scope: "rpc", Sample: &terminalSample{WindowErrors: 2, ErrorRows: 2}, RPC: &terminalRPCSummary{Groups: 1, Matched: 1}, Codes: &tc.c}
		check := func(level, reason string) {
			t.Helper()
			got := r.gradeIncidents([]terminalReport{item}, nil)
			if len(got) != 1 || got[0].Service != service || got[0].Level != level || got[0].Reason != reason || got[0].Summary == "" || strings.Contains(got[0].Summary, "private") {
				t.Fatalf("want %s %s, got %+v", level, reason, got)
			}
		}
		check(tc.level, tc.reason)
		item.Sample.ErrorRows = 1
		if tc.level == "info" {
			check("review", "incomplete_sample")
		} else {
			check(tc.level, tc.reason)
		}
		item.RPC.Groups = 2
		item.RPC.TimeOnly = 1
		if tc.level == "urgent" {
			check(tc.level, tc.reason)
		} else {
			check("review", "rpc_unresolved")
		}
	}
}
func TestIncidentGradeAttempts(t *testing.T) {
	r := fleetReport{Services: []fleetFinding{gradeFinding("service", 0)}}
	for _, tc := range []struct {
		scope, level, reason string
		a                    terminalLifecycle
	}{
		{"job", "urgent", "job_failed", terminalLifecycle{Failure: 1, Success: 1}},
		{"device", "urgent", "device_failed", terminalLifecycle{Failure: 1}},
		{"job", "urgent", "explicit_timeout", terminalLifecycle{TimedOut: 1}},
		{"device", "review", "conflict", terminalLifecycle{Conflict: 1}},
		{"job", "review", "overdue", terminalLifecycle{Overdue: 1}},
		{"device", "review", "orphan", terminalLifecycle{Orphan: 1}},
		{"device", "review", "cancelled", terminalLifecycle{Cancelled: 1}},
		{"job", "review", "late", terminalLifecycle{Success: 1, Late: 1}},
		{"job", "info", "pending", terminalLifecycle{Pending: 1}},
		{"device", "info", "success", terminalLifecycle{Success: 1}},
	} {
		current := []terminalReport{{Service: "service", Scope: tc.scope, Lifecycle: &tc.a}}
		carried := []terminalCarry{{Service: "service", Scope: tc.scope, Lifecycle: tc.a}}
		for _, got := range [][]incidentGrade{r.gradeIncidents(current, nil), r.gradeIncidents(nil, carried), r.gradeIncidents(current, carried)} {
			if len(got) != 1 || got[0].Level != tc.level || got[0].Reason != tc.reason {
				t.Fatalf("%s: %+v", tc.reason, got)
			}
		}
	}
}
func TestIncidentGradeOrderAndCoverage(t *testing.T) {
	r := fleetReport{Services: []fleetFinding{gradeFinding("quiet", 0), gradeFinding("z", 0), gradeFinding("v", 5), gradeFinding("b", 3), gradeFinding("a", 0), gradeFinding("d", 0)}}
	items := []terminalReport{
		{Service: "b", Scope: "job", Lifecycle: &terminalLifecycle{Success: 1}},
		{Service: "z", Scope: "device", Lifecycle: &terminalLifecycle{Failure: 1}},
		{Service: "a", Scope: "job", Lifecycle: &terminalLifecycle{Pending: 1}},
		{Service: "d", Scope: "job", Lifecycle: &terminalLifecycle{Success: 1}},
		{Service: "untrusted", Scope: "job", Lifecycle: &terminalLifecycle{Failure: 1}},
	}
	history := []terminalCarry{{Service: "a", Scope: "job", Lifecycle: terminalLifecycle{TimedOut: 1}}}
	first := r.gradeIncidents(items, history)
	slices.Reverse(r.Services)
	slices.Reverse(items)
	if !slices.Equal(first, r.gradeIncidents(items, history)) || len(first) != 5 {
		t.Fatal(first)
	}
	for i, name := range []string{"a", "z", "b", "v", "d"} {
		if first[i].Service != name || (name == "b" || name == "v") && first[i].Reason != "unverified_errors" {
			t.Fatal(first)
		}
	}
}
