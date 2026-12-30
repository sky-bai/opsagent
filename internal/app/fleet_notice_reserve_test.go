package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFleetNoticeReservedAttempt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	at := time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)
	s, err := readNoticeState(path, 5)
	if err != nil {
		t.Fatal(err)
	}
	s.Last, s.End, s.Used = at, at, 5
	if err := writeNoticeState(path, s); err != nil {
		t.Fatal(err)
	}
	for i, step := range []struct {
		minutes             int
		level, reason, want string
	}{
		{29, "urgent", "system_fault", "cooldown"},
		{30, "review", "result_failure", "daily_limit"},
		{35, "urgent", "unverified_errors", "daily_limit"},
		{40, "urgent", "transport_failed", "failed"},
		{70, "urgent", "transport_failed", "daily_limit"},
	} {
		r := noticeFlowReport(i+11, nil, &fleetWindow{Lines: 200, Labeled: 200, Errors: 20})
		r.Incident = &fleetIncidentReview{Grades: []incidentGrade{{Service: "api", Level: step.level, Reason: step.reason}}}
		calls := 0
		n, err := r.deliverNoticeAt(context.Background(), path, func(context.Context, string) error {
			calls++
			return errors.New("unconfirmed")
		}, at.Add(time.Duration(step.minutes)*time.Minute))
		if n.Status != step.want || (calls == 1) != (step.want == "failed") || (err != nil) != (step.want == "failed") {
			t.Errorf("step %d: %s, calls %d, err %v", i, n.Status, calls, err)
		}
	}
	s, err = readNoticeState(path, 5)
	if err != nil || s.Used != 6 || len(s.Active) != 0 {
		t.Fatal(s, err)
	}
}

func TestFleetCaseReservedAttempt(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r := investigationReport{Minutes: 5, windows: map[time.Time][]caseAction{}}
	for i := 0; i < 8; i++ {
		end := at.Add(time.Duration(i) * 30 * time.Minute)
		key := fmt.Sprintf("%032x", i)
		r.windows[end] = []caseAction{{key: key, id: key, service: "api", step: episodeStep{End: end, Eligible: true, Escalated: i >= 6, Errors: 21}}}
	}
	r.replay(true)
	for i, d := range r.Decisions {
		if (d.Status == "would_send") != (i < 5 || i == 6) || (d.Status == "daily_limit") != (i == 5 || i == 7) {
			t.Fatalf("step %d: %+v", i, d)
		}
	}
}

func TestFleetNoticeReadablePreview(t *testing.T) {
	r := noticeFlowReport(0, &fleetWindow{Lines: 50000, Labeled: 50000}, &fleetWindow{Lines: 50000, Labeled: 50000, Errors: 27})
	_, _, body, err := r.noticePlan(fleetNoticeState{})
	if err != nil || !strings.Contains(body, "北京时间 2026-01-01 08:05–08:10") || !strings.Contains(body, "错误日志突增") || !strings.Contains(body, "影响") || !strings.Contains(body, "建议") || strings.Contains(body, "50000") || strings.Contains(body, "恢复 0") {
		t.Fatal(body, err)
	}
	s := fleetNoticeState{End: r.End.Add(-5 * time.Minute), Active: map[string]fleetNoticeActive{"api": {Source: "private-source", Clean: 2}}}
	r.Services[0].Windows[1].Errors = 0
	_, _, body, err = r.noticePlan(s)
	if err != nil || !strings.Contains(body, "恢复 api") || !strings.Contains(body, "15 分钟") || strings.Contains(body, "新告警") || strings.Contains(body, "请按请求") {
		t.Fatal(body, err)
	}
}

func TestFleetNoticeActiveBurstEscalation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	api := &fleetWindow{Lines: 100, Labeled: 100, Errors: 27}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, step := range []struct {
		slot int
		want string
	}{{0, "sent"}, {1, "cooldown"}, {6, "sent"}, {12, "quiet"}} {
		r := noticeFlowReport(step.slot, api, api)
		if step.slot > 0 {
			r.Burst = &burstReport{Service: "api", Status: "partial", Peak: &burstPeak{}, Summary: "短时请求集中变慢"}
			r.noticeCheck = &noticeDecision{Service: "api", Reason: "isolated_cancellations"}
		}
		calls := 0
		n, err := r.deliverNoticeAt(context.Background(), path, func(_ context.Context, body string) error {
			calls++
			if step.slot > 0 && (!strings.Contains(body, "紧急") || !strings.Contains(body, "恶化 1")) {
				t.Fatal(body)
			}
			return nil
		}, start.Add(time.Duration(step.slot)*5*time.Minute))
		if err != nil || n.Status != step.want || (calls == 1) != (step.want == "sent") {
			t.Fatal(step, n, err)
		}
	}
}

func TestFleetNoticeBurstFirstAndVisibleOnly(t *testing.T) {
	r := noticeFlowReport(0, nil, &fleetWindow{Lines: 100, Labeled: 100, Errors: 30})
	r.Incident = &fleetIncidentReview{}
	for i := 0; i < 30; i++ {
		s := r.Services[0]
		s.Service = fmt.Sprintf("worker%02d", i)
		r.Services = append(r.Services, s)
		r.Incident.Grades = append(r.Incident.Grades, incidentGrade{Service: s.Service, Level: "urgent", Reason: "system_fault"})
	}
	r.Burst = &burstReport{Service: "worker29", Status: "partial", Peak: &burstPeak{}, Summary: "短时请求集中变慢"}
	st, n, body, err := r.noticePlan(fleetNoticeState{})
	if err != nil || n.Opened != 31 || !strings.Contains(body, "另有") || !strings.Contains(body, "worker29") || strings.Index(body, "worker29") > strings.Index(body, "worker00") {
		t.Fatal(body, err)
	}
	for _, s := range r.Services {
		if _, ok := st.Active[s.Service]; ok != strings.Contains(body, "告警 "+s.Service+" ·") {
			t.Fatal(s.Service, body)
		}
	}
}

func TestFleetNoticeMidnightHeader(t *testing.T) {
	body := noticeHeader(time.Date(2026, 1, 1, 16, 0, 0, 0, time.UTC), 5, 0, 0, 2)
	if body != "OpsAgent · 恢复 2\n北京时间 2026-01-01 23:55–2026-01-02 00:00" {
		t.Fatal(body)
	}
}

func TestFleetCaseReservedDelivery(t *testing.T) {
	o := caseNotifyOptions(t)
	at := time.Date(2026, 1, 1, 4, 0, 0, 0, time.UTC)
	st, err := readNoticeState(o.state, 5)
	if err != nil {
		t.Fatal(err)
	}
	st.Last, st.End, st.Used = at.Add(-time.Hour), at.Add(-5*time.Minute), 5
	if err := writeNoticeState(o.state, st); err != nil {
		t.Fatal(err)
	}
	for i, status := range []string{"daily_limit", "sent", "daily_limit"} {
		end := at.Add(time.Duration(i) * 30 * time.Minute)
		key := fmt.Sprintf("%032x", i)
		r := investigationReport{Minutes: 5, End: end, windows: map[time.Time][]caseAction{end: {{key: key, id: key, service: "api", step: episodeStep{End: end, Eligible: true, Escalated: i > 0, Errors: 30}}}}}
		calls := 0
		err := r.deliver(context.Background(), o, func(context.Context, string) error { calls++; return nil }, end)
		if err != nil || r.Delivery.Status != status || (calls == 1) != (status == "sent") || caseNotifyAudit(t, o, end).Status != status {
			t.Fatal(i, r.Delivery, err)
		}
	}
}

func TestFleetNoticeSharedUnverifiedDetails(t *testing.T) {
	r := noticeFlowReport(0, nil, &fleetWindow{Lines: 100, Labeled: 100, Errors: 30})
	r.Incident = &fleetIncidentReview{}
	for i, name := range []string{"jobs", "store", "cache"} {
		s := r.Services[0]
		s.Service = name
		s.Windows = []*fleetWindow{nil, {Lines: 100, Labeled: 100, Errors: 31 + i}}
		r.Services = append(r.Services, s)
		r.Incident.Grades = append(r.Incident.Grades, incidentGrade{Service: name, Level: "review", Reason: "unverified_errors"})
	}
	r.noticeCheck = &noticeDecision{Service: "api", Reason: "business_nonzero", Summary: "有 2 条业务码非零。"}
	_, n, body, err := r.noticePlan(fleetNoticeState{})
	if err != nil || n.Opened != 4 || strings.Count(body, "未确认失败请求数") != 1 || strings.Count(body, "按请求去重") != 1 || strings.Count(body, "影响 · ") != 2 || !strings.Contains(body, r.noticeCheck.Summary) || !strings.Contains(body, "核对非零业务码的含义") {
		t.Fatal(body, err)
	}
	for i, name := range []string{"jobs", "store", "cache"} {
		if !strings.Contains(body, fmt.Sprintf("告警 %s · 记录到 %d 行错误", name, 31+i)) {
			t.Fatal(body)
		}
	}
}
