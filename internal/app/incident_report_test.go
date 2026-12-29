package app

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestIncidentReportGates(t *testing.T) {
	d := aiAlert("private-1")
	e := &incident{}
	if buildIncidentReport(e) != nil {
		t.Fatal("not discovery")
	}
	e.Discovery = d
	d.State = "incomplete"
	if buildIncidentReport(e) != nil {
		t.Fatal("incomplete window")
	}
	d.State = "ready"
	d.AlertCount = 0
	if buildIncidentReport(e) != nil {
		t.Fatal("no active alerts")
	}
	d.AlertCount = 1
	d.Routes[0].Status = "watch"
	if buildIncidentReport(e) != nil {
		t.Fatal("watch only")
	}
}

func TestIncidentReportLocal(t *testing.T) {
	d := aiAlert("private-1")
	d.End = time.Unix(1700000000, 0)
	d.Start = d.End.Add(-5 * time.Minute)
	d.Routes = append([]discoveryRow{{Status: "watch"}}, d.Routes...)
	row := &d.Routes[1]
	row.RCA = nil
	row.Requests = 12
	row.BusinessKnown, row.BusinessFailures = 7, 2
	row.Reasons = []string{"business_failure"}
	e := &incident{Discovery: d, Service: "private-service", AIStatus: "disabled"}
	r := buildIncidentReport(e)
	if r == nil || r.RouteIndex != 1 || !r.Start.Equal(d.Start) || !r.End.Equal(d.End) || r.AIStatus != "disabled" || r.RootCause != "unknown" || r.Direction != "" || !strings.Contains(r.NextCheck, "业务") || !strings.Contains(r.Impact, "12 次请求") {
		t.Fatal(r)
	}
	if !strings.Contains(strings.Join(r.Evidence, ""), "5 次结果未知") || !strings.Contains(strings.Join(r.Limits, ""), "缺少请求样本") {
		t.Fatal(r)
	}
}

func TestIncidentReportChecks(t *testing.T) {
	d := aiAlert("private-1")
	d.Routes = append(d.Routes, aiAlert("private-2").Routes[0])
	d.AlertCount = 2
	d.Routes[1].RCA.Review = &discoveryReview{Primary: "mysql", NextCheck: "private-hint", Counter: "private-counter", Evidence: "private-note"}
	p := &modelProbe{Route: "private-2", Tool: "http", Evidence: "private-tool", Check: &probeResult{Scope: "window", Slow: 5, Threshold: 1000}, Stop: "hypothesis_selected",
		Additional: []probeStep{{Tool: "mysql", Check: &probeResult{Scope: "samples", Slow: 2, Matched: 1, Unknown: 1, Threshold: 1000}}}}
	e := &incident{Service: "private-service", Discovery: d, AIStatus: "selected", AIProbe: p}
	before, _ := json.Marshal(e)
	r := buildIncidentReport(e)
	after, _ := json.Marshal(e)
	if !bytes.Equal(before, after) {
		t.Fatal("mutated evidence")
	}
	if r == nil || r.RouteIndex != 1 || r.Direction != "mysql" || !strings.Contains(r.NextCheck, "mysql") || r.StopReason != "hypothesis_selected" || !strings.Contains(strings.Join(r.Limits, ""), "不一致") {
		t.Fatal(r)
	}
	if n := len(r.Evidence); n < 2 || !strings.Contains(r.Evidence[n-2], "匹配 0 条") || !strings.Contains(r.Evidence[n-1], "不代表全窗") || !strings.Contains(r.Evidence[n-1], "未知 1 条") {
		t.Fatal(r.Evidence)
	}
	b, err := json.Marshal(r)
	if err != nil || bytes.Contains(b, []byte("private-")) || len(b) > 2048 {
		t.Fatal("unexpected report payload")
	}
	e.AIStatus = "budget"
	p.Stop = "reassessment_unavailable"
	if r = buildIncidentReport(e); r.Direction != "" || r.StopReason != p.Stop || len(r.Evidence) < 2 {
		t.Fatal("lost observations or retained stale review", r)
	}
	p.Additional[0].Check = nil
	p.Stop = "insufficient_overlap"
	r = buildIncidentReport(e)
	if !strings.Contains(strings.Join(r.Limits, ""), "不能按零匹配") {
		t.Fatal(r)
	}
	p.Tool, p.Stop, p.Additional[0].Tool, e.AIStatus = "private-tool", "private-reason", "private-event", "private-status"
	b, _ = json.Marshal(buildIncidentReport(e))
	if bytes.Contains(b, []byte("private-")) {
		t.Fatal("unknown tag copied")
	}
}

func TestIncidentReportNearJournalLimit(t *testing.T) {
	e := &incident{Discovery: aiAlert("private-route")}
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	e.Discovery.Routes[0].Template = strings.Repeat("x", incidentBytes(e)-len(raw)-32)
	raw, err = json.Marshal(e)
	if err != nil || len(raw) > incidentBytes(e) {
		t.Fatal("invalid fixture")
	}
	if buildIncidentReport(e) != nil {
		t.Fatal("summary should yield to the original observations")
	}
}
