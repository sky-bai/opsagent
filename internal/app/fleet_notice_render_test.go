package app

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestFleetNoticeRenderFixedTemplates(t *testing.T) {
	const marker = "private-marker"
	r := noticeFlowReport(0, nil, &fleetWindow{Lines: 100, Labeled: 100, Errors: 30})
	r.Incident = &fleetIncidentReview{
		Grades:  []incidentGrade{{Service: "api", Level: "urgent", Reason: "system_fault", Summary: marker}},
		Summary: marker, Source: "model", Focus: "api",
	}
	r.noticeCheck = &noticeDecision{Service: "api", Reason: "partial", Summary: "业务结果未核实。"}
	o := proposalOptions("error_lines")[1]
	p := fleetProposal{Source: "model", Service: "api", Signal: "error_lines", Hypothesis: o.Hypothesis, Check: o.Check, Refute: o.Refute, Note: marker, Model: marker}
	r.Proposal = &p
	render := func(want bool) {
		t.Helper()
		_, n, body, err := r.noticePlan(fleetNoticeState{})
		if err != nil || n.Opened != 1 || strings.Contains(body, marker) || !strings.Contains(body, "紧急") || !strings.Contains(body, r.noticeCheck.Summary) || strings.Contains(body, "模型建议") != want || strings.Contains(body, o.note) != want {
			t.Fatal(body, err)
		}
	}
	render(true)
	r.Proposal = &fleetProposal{Source: "rules", Service: "api"}
	r.noticeAdvice = &p
	render(true)
	for _, mutate := range []func(*fleetProposal){
		func(v *fleetProposal) { v.Service = "other" },
		func(v *fleetProposal) { v.Check = "compare_request_counts" },
		func(v *fleetProposal) { v.Refute = "distinct_failures" },
		func(v *fleetProposal) { v.Fallback = "invalid" },
		func(v *fleetProposal) { v.Source = marker },
	} {
		bad := p
		mutate(&bad)
		r.noticeAdvice = &bad
		render(false)
	}
	r.noticeAdvice = &p
	r.Incident.Grades[0].Level = "info"
	if text, high := r.noticeGrade("api"); text != "" || high {
		t.Fatal("mismatched grade accepted")
	}
	r.noticeCheck.Reason = "isolated_cancellations"
	if _, n, body, err := r.noticePlan(fleetNoticeState{}); err != nil || n.Suppressed != 1 || body != "" {
		t.Fatal("grade or model bypassed suppression")
	}
}

func TestFleetNoticeRenderTruncation(t *testing.T) {
	r := noticeFlowReport(0, nil, &fleetWindow{Lines: 100, Labeled: 100, Errors: 30})
	r.Incident = &fleetIncidentReview{}
	for i := 0; i < 32; i++ {
		s := r.Services[0]
		s.Service = fmt.Sprintf("svc%02d", i)
		r.Services = append(r.Services, s)
		r.Incident.Grades = append(r.Incident.Grades, incidentGrade{Service: s.Service, Level: "review", Reason: "unverified_errors"})
	}
	o := proposalOptions("error_lines")[0]
	r.noticeAdvice = &fleetProposal{Service: "svc31", Source: "model", Signal: "error_lines", Hypothesis: o.Hypothesis, Check: o.Check, Refute: o.Refute}
	_, n, body, err := r.noticePlan(fleetNoticeState{})
	if err != nil || n.Opened != 33 || len(body) > 2048 || !strings.Contains(body, "另有") || strings.Contains(body, "svc31") || strings.Contains(body, o.note) {
		t.Fatal(body, err)
	}
	r.Incident.Grades[31] = incidentGrade{Service: "svc31", Level: "urgent", Reason: "system_fault"}
	_, _, body, err = r.noticePlan(fleetNoticeState{})
	if err != nil || !strings.Contains(body, "svc31 模型建议") || strings.Index(body, "告警 svc31") > strings.Index(body, "告警 api") {
		t.Fatal(body, err)
	}
}

func TestFleetNoticeRenderRejectAdviceModes(t *testing.T) {
	file := filepath.Join("..", "..", "examples", "fleet", "notify.json")
	for _, args := range [][]string{
		{"--auto-review"},
		{"--notify", "preview"},
		{"--notify", "preview", "--auto-review", "--review", "preview"},
		{"--notify", "preview", "--auto-review", "--incident-review", "ollama-cloud"},
		{"--notify", "preview", "--auto-review", "--notice-advice", "duplicate"},
	} {
		var out bytes.Buffer
		err := fleetCLI(context.Background(), append([]string{"--file", file, "--notice-advice", "private-marker"}, args...), &out)
		if err == nil || out.Len() != 0 || strings.Contains(err.Error(), "private-marker") {
			t.Fatal(args, err)
		}
	}
}
