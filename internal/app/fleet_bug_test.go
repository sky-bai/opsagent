package app

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestFleetBugLocalReview(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("svc", fleetCleanWindow, fleetCleanWindow))
	r.Priorities = prioritizeFleet(r)
	r.Outcomes = []fleetOutcomeSummary{{Service: "svc", Requests: 1, Failed: 1, HTTPFailures: 1}}
	r.Sites = []fleetSite{{Service: "svc", Status: "candidate", File: "pkg/api.go", Line: 31, Function: "Submit", Constant: "PrivateConstant"}, {Service: "svc", Status: "truncated"}}
	r.Investigation = &fleetInvestigation{Status: "complete", Stop: "signal", Hypothesis: fleetHypothesis{Limit: "raw model text"}}
	r.Confidence = assessFleet(r)
	report := renderFleetBug(r)
	for _, s := range []string{"svc", "weak", "pkg/api.go:31", "已截断", "根因未确认", "回归测试", "未执行修复"} {
		if !strings.Contains(report, s) {
			t.Fatal(s, report)
		}
	}
	if strings.Contains(report, "PrivateConstant") || strings.Contains(report, "raw model text") {
		t.Fatal(report)
	}
	r.Business = []fleetBusinessReview{{Service: "svc", Rejected: 1}}
	r.Outcomes[0].HTTPFailures = 0
	r.Confidence = assessFleet(r)
	if len(r.Confidence) != 1 || r.Confidence[0].Level != "insufficient" || !strings.Contains(renderFleetBug(r), "预期拒绝") {
		t.Fatal(r.Confidence)
	}
}

func TestFleetBugExampleAndPrivacy(t *testing.T) {
	const base = "../../examples/fleet/"
	args := []string{"--file", base + "windows.json", "--events", base + "events.json", "--requests", base + "requests.json", "--traces", base + "traces.json", "--follow-depth", "3", "--follow-file", base + "follow.json", "--evidence", base + "evidence.json", "--plan", "evidence-first"}
	run := func(opts ...string) string {
		var b bytes.Buffer
		if err := fleetCLI(context.Background(), append(args, opts...), &b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	md := run("--format", "markdown")
	var r fleetReport
	if err := json.Unmarshal([]byte(run("--bug-report")), &r); err != nil {
		t.Fatal(err)
	}
	if md != r.BugReport || r.RootCause != "unknown" || len(r.Confidence) == 0 || len(r.Clusters) != 2 || r.Follow == nil || len(r.Follow.Steps) != 3 {
		t.Fatal(md)
	}
	for _, s := range []string{"第 3 层 catalog", "3 条唯一事件归入 2 组", "1 条重复记录", "支持证据", "反例", "证据缺口", "回归测试"} {
		if !strings.Contains(md, s) {
			t.Fatal(s, md)
		}
	}
	var preview fleetReport
	if err := json.Unmarshal([]byte(run("--bug-report", "--review", "preview")), &preview); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(preview.Investigation.Hypothesis.Preview)
	for _, s := range []string{"event_groups", "checked_services", "unique_events"} {
		if !bytes.Contains(raw, []byte(s)) {
			t.Fatal(string(raw))
		}
	}
	for _, s := range []string{"orders", "catalog", "payments", "fingerprint", "bug_report", "支持证据"} {
		if bytes.Contains(raw, []byte(s)) {
			t.Fatal(s)
		}
	}
	if strings.Contains(md, "fingerprint") || strings.Contains(md, "r1") || strings.Contains(md, "t1") {
		t.Fatal(md)
	}
	var b bytes.Buffer
	if err := fleetCLI(context.Background(), append(args, "--review", "preview", "--format", "markdown"), &b); err == nil || b.Len() != 0 {
		t.Fatal("silent preview")
	}
}
