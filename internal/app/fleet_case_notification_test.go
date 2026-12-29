package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func caseNotifyOptions(t *testing.T) investigationOptions {
	t.Helper()
	o := investigationOptions{state: filepath.Join(t.TempDir(), "state.json"), audit: t.TempDir()}
	if err := os.Chmod(o.audit, 0700); err != nil {
		t.Fatal(err)
	}
	return o
}

func caseNotifyReport(t *testing.T, points ...episodePoint) investigationReport {
	t.Helper()
	s := episode17Series(points...)
	s.Fingerprint = "private-fingerprint"
	report, err := (investigationFile{Schema: 1, Minutes: 5, Series: []episodeSeries{s}}).prepare()
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func caseNotifyAudit(t *testing.T, o investigationOptions, end time.Time) caseDecision {
	t.Helper()
	f := filepath.Join(o.audit, "notice-"+end.UTC().Format("20060102T150405Z")+"-05m.json")
	raw, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	var row struct {
		Schema, Minutes int
		End             time.Time
		Summary         caseDecision
	}
	if json.Unmarshal(raw, &row) != nil || row.Schema != 1 || row.Minutes != 5 || !row.End.Equal(end) || !row.Summary.End.Equal(end) || row.Summary.Preview != "" || strings.Contains(string(raw), "private-") {
		t.Fatalf("invalid audit: %s", raw)
	}
	return row.Summary
}

func TestFleetCaseNotificationLifecycle(t *testing.T) {
	o := caseNotifyOptions(t)
	var points []episodePoint
	var messages []string
	send := func(_ context.Context, text string) error { messages = append(messages, text); return nil }
	// The first recovery is throttled. Only uninterrupted clean observations
	// keep that recovery eligible when the 30-minute interval expires.
	counts := []int{20, 20, 20, 20, 20, 20, 50, 0, 0, 0, 0, 0, 0}
	var final investigationReport
	for i, count := range counts {
		points = append(points, episode17Point(i+1, 200, count))
		r := caseNotifyReport(t, points...)
		if err := r.deliver(context.Background(), o, send, r.End); err != nil {
			t.Fatal(err)
		}
		audit := caseNotifyAudit(t, o, r.End)
		n := r.Delivery
		if audit.Status != n.Status || audit.Opened != n.Opened || audit.Recovered != n.Recovered || audit.Escalated != n.Escalated {
			t.Fatalf("window %d: %+v %+v", i, audit, n)
		}
		switch i {
		case 0:
			if n.Status != "sent" || n.Opened != 1 {
				t.Fatal(n)
			}
		case 6:
			if n.Status != "sent" || n.Escalated != 1 {
				t.Fatal(n)
			}
		case 9, 10, 11:
			if n.Status != "cooldown" || n.Recovered != 1 {
				t.Fatal(n)
			}
		case 12:
			if n.Status != "sent" || n.Recovered != 1 {
				t.Fatal(n)
			}
		default:
			if n.Status != "quiet" {
				t.Fatal(n)
			}
		}
		final = r
	}
	if len(messages) != 3 {
		t.Fatal(messages)
	}
	for i, label := range []string{"新告警 api", "恶化 api", "恢复 api"} {
		if !strings.Contains(messages[i], label) || strings.Contains(messages[i], "private-") {
			t.Fatal(messages)
		}
	}
	state, err := readNoticeState(o.state, 5)
	if err != nil || state.Used != 3 || len(state.Cases) != 0 {
		t.Fatal(state, err)
	}
	final.replay(true)
	if len(final.Decisions) != len(counts) || final.Decisions[9].Status != "cooldown" || final.Decisions[9].Preview != "" || final.Decisions[12].Recovered != 1 || final.Decisions[12].Status != "would_send" {
		t.Fatal(final.Decisions)
	}
}

func TestFleetCaseNotificationNoRecoveryAcrossGap(t *testing.T) {
	p := episode17Point
	r := caseNotifyReport(t, p(1, 100, 20), p(2, 100, 0), p(3, 100, 0), p(4, 100, 0), p(7, 100, 0))
	r.replay(true)
	if len(r.Decisions) != 5 || r.Decisions[3].Status != "cooldown" || r.Decisions[4].Status != "quiet" {
		t.Fatal(r.Decisions)
	}
}

func TestFleetCaseNotificationFailure(t *testing.T) {
	o := caseNotifyOptions(t)
	calls := 0
	send := func(context.Context, string) error { calls++; return errors.New("private-failure") }
	first := episode17Point(1, 100, 20)
	r := caseNotifyReport(t, first)
	if err := r.deliver(context.Background(), o, send, r.End); err == nil || strings.Contains(err.Error(), "private-") || r.Delivery.Status != "failed" {
		t.Fatal(err, r.Delivery)
	}
	if err := r.deliver(context.Background(), o, send, r.End); err != nil || r.Delivery.Status != "replayed" {
		t.Fatal(err, r.Delivery)
	}
	if d := caseNotifyAudit(t, o, r.End); d.Status != "failed" || d.Opened != 1 {
		t.Fatal(d)
	}
	next := caseNotifyReport(t, first, episode17Point(2, 100, 20))
	if err := next.deliver(context.Background(), o, send, next.End); err != nil || next.Delivery.Status != "cooldown" || calls != 1 {
		t.Fatal(err, next.Delivery, calls)
	}
	state, err := readNoticeState(o.state, 5)
	if err != nil || state.Used != 1 || len(state.Cases) != 0 {
		t.Fatal(state, err)
	}
}

func TestFleetCaseNotificationConcurrent(t *testing.T) {
	o := caseNotifyOptions(t)
	r := caseNotifyReport(t, episode17Point(1, 100, 20))
	var calls atomic.Int32
	send := func(context.Context, string) error { calls.Add(1); return nil }
	results := make(chan error, 8)
	for i := 0; i < cap(results); i++ {
		go func(report investigationReport) {
			results <- report.deliver(context.Background(), o, send, report.End)
		}(r)
	}
	for i := 0; i < cap(results); i++ {
		if err := <-results; err != nil && !errors.Is(err, errFleetNoticeState) {
			t.Error(err)
		}
	}
	if calls.Load() != 1 || caseNotifyAudit(t, o, r.End).Status != "sent" {
		t.Fatal(calls.Load())
	}
	files, err := os.ReadDir(o.audit)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
}

func TestFleetCaseNotificationBoundaries(t *testing.T) {
	o := caseNotifyOptions(t)
	r := caseNotifyReport(t, episode17Point(13, 100, 20))
	send := func(context.Context, string) error { t.Fatal("forbidden delivery"); return nil }
	for _, delta := range []time.Duration{-time.Second, 5 * time.Minute} {
		if err := r.deliver(context.Background(), o, send, r.End.Add(delta)); err == nil {
			t.Fatal("accepted stale or future window")
		}
	}
	if _, err := os.Lstat(o.state); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	files, err := os.ReadDir(o.audit)
	if err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	s, err := readNoticeState(o.state, 5)
	if err != nil {
		t.Fatal(err)
	}
	s.End = r.End.Add(-5 * time.Minute)
	s.Last = r.End.Add(-30 * time.Minute)
	s.Used = fleetNoticeDaily
	if err := writeNoticeState(o.state, s); err != nil {
		t.Fatal(err)
	}
	if err := r.deliver(context.Background(), o, send, r.End); err != nil || r.Delivery.Status != "daily_limit" {
		t.Fatal(err, r.Delivery)
	}
	if d := caseNotifyAudit(t, o, r.End); d.Status != "daily_limit" {
		t.Fatal(d)
	}
}

func TestFleetCaseNotificationDeferredRecoveryUsesIncidentPeak(t *testing.T) {
	p := episode17Point
	r := caseNotifyReport(t, p(1, 1000, 20), p(2, 300, 0), p(3, 300, 0), p(4, 300, 0), p(5, 150, 0), p(6, 150, 0), p(7, 150, 0))
	r.replay(true)
	if !r.Cases[0].Episode.Recovered || r.Decisions[3].Status != "cooldown" || r.Decisions[6].Status != "quiet" {
		t.Fatalf("recovery at low traffic: %+v", r.Decisions)
	}
}

func TestFleetCaseNotificationOnlyCommitsVisibleLines(t *testing.T) {
	at := time.Now().UTC()
	var actions []caseAction
	for i := 0; i < 70; i++ {
		id := fmt.Sprintf("%010d%022d", i, i)
		actions = append(actions, caseAction{id: id, key: id, service: "api", step: episodeStep{Eligible: true, Errors: 10}})
	}
	for _, kind := range []string{"open", "recover", "escalate"} {
		prev := fleetNoticeState{Minutes: 5, Cases: map[string]string{}}
		for i, a := range actions {
			actions[i].step.State = kind
			actions[i].step.Escalated = kind == "escalate"
			if kind != "open" {
				prev.Cases[a.key] = a.id
			}
			if kind == "recover" {
				actions[i].step.State = "recovered"
			}
		}
		next, d := casePlan(at, actions, prev)
		if d.Reasons["truncated"] == 0 || d.Opened+d.Escalated+d.Recovered+d.Reasons["truncated"] != len(actions) || len(d.Preview) > 1700 {
			t.Fatalf("%s: %+v", kind, d)
		}
		for _, a := range actions {
			if strings.Contains(d.Preview, a.id[:10]) != (next.Cases[a.key] != prev.Cases[a.key]) {
				t.Fatalf("%s: wrong state for %s", kind, a.key)
			}
		}
		_, retry := casePlan(at.Add(time.Hour), actions, next)
		if retry.Status != "would_send" || strings.Contains(retry.Preview, actions[0].id[:10]) {
			t.Fatalf("%s: deferred lines not retried", kind)
		}
	}
}

func TestFleetCaseNotificationEvidenceTiming(t *testing.T) {
	d, err := readExport(investigationExample, readInvestigation)
	if err != nil {
		t.Fatal(err)
	}
	preview := func() investigationReport {
		t.Helper()
		r, err := d.prepare()
		if err != nil {
			t.Fatal(err)
		}
		r.replay(true)
		for _, dec := range r.Decisions {
			for _, private := range []string{"pattern-01", "pattern-02", "edge", "worker", "store", "billing", "dependency", "submit", r.Cases[0].ID} {
				if strings.Contains(dec.Preview, private) {
					t.Fatalf("private output %q", private)
				}
			}
		}
		return r
	}
	r := preview()
	first, worse, final := r.Decisions[1].Preview, r.Decisions[7].Preview, r.Decisions[13].Preview
	if !strings.Contains(first, "本窗已确认 1 个失败请求") || !strings.Contains(worse, "本窗已确认 2 个失败请求") || strings.Contains(first+worse, "事件样本") || strings.Contains(first+worse, "人工确认") {
		t.Fatal("future evidence leaked or window impact lost", first, worse)
	}
	for _, want := range []string{"明确失败 3", "失败率75.0%", "观测跨度 65 分钟", "根因已人工确认", "结果未知 1，失败率未知", "请先核对缺失或冲突"} {
		if !strings.Contains(final, want) {
			t.Fatalf("missing %s in %s", want, final)
		}
	}
	// An annotation with no recorded time cannot establish when it became known.
	d.Series[0].Windows = append(d.Series[0].Windows, episode17Point(15, 1000, 0))
	past := preview().Decisions[13].Preview
	if strings.Contains(past, "根因已人工确认") || !strings.Contains(past, "当时的根因确认状态未知") {
		t.Fatal(past)
	}
}

func TestFleetCaseNotificationLiveAggregateMatchesPreview(t *testing.T) {
	d, err := readExport(investigationExample, readInvestigation)
	if err != nil {
		t.Fatal(err)
	}
	d.Series = d.Series[:1]
	d.Cases = d.Cases[:1]
	d.Cases[0].Feedback = caseFeedback{}
	o := caseNotifyOptions(t)
	for _, n := range []int{2, 8} {
		current := d
		current.Series = []episodeSeries{d.Series[0]}
		current.Series[0].Windows = current.Series[0].Windows[:n]
		current.Cases[0].End = current.Series[0].Windows[n-1].End
		// No per-window business attribution is available in these exports.
		for i := range current.Series[0].Windows {
			current.Series[0].Windows[i].Failed = nil
		}
		r, err := current.prepare()
		if err != nil {
			t.Fatal(err)
		}
		r.replay(true)
		body := r.Decisions[n-1].Preview
		for _, want := range []string{"事件样本去重后 4 个请求", "明确失败 3", "失败率75.0%", "疑似下游异常传播"} {
			if !strings.Contains(body, want) {
				t.Fatal(body)
			}
		}
		var got string
		if err := r.deliver(context.Background(), o, func(_ context.Context, text string) error { got = text; return nil }, r.End); err != nil || got != body {
			t.Fatal(err, got, body)
		}
		if n == 8 && (!strings.Contains(body, "恶化 api") || strings.Contains(r.Decisions[1].Preview, "事件样本")) {
			t.Fatal(r.Decisions)
		}
		if audit := caseNotifyAudit(t, o, r.End); audit.Preview != "" || audit.Status != "sent" {
			t.Fatal(audit)
		}
	}
}

func TestFleetCaseNotificationRecoverySummary(t *testing.T) {
	p := episode17Point
	r := caseNotifyReport(t, p(1, 100, 20), p(2, 100, 0), p(3, 100, 0), p(4, 100, 0), p(5, 100, 0), p(6, 100, 0), p(7, 100, 0))
	r.replay(true)
	if !strings.Contains(r.Decisions[0].Preview, "请求影响未知") || !strings.Contains(r.Decisions[6].Preview, "观测跨度 20 分钟") || !strings.Contains(r.Decisions[6].Preview, "根因未确认") {
		t.Fatal(r.Decisions)
	}
	gap := caseNotifyReport(t, p(1, 100, 20), p(5, 100, 0), p(6, 100, 0), p(7, 100, 0))
	gap.replay(true)
	if !strings.Contains(gap.Decisions[3].Preview, "采集有缺口") {
		t.Fatal(gap.Decisions)
	}
}
