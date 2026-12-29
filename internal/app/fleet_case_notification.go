package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

var caseKeyPattern = regexp.MustCompile("^[0-9a-f]{32}$")

type caseDecision struct {
	End       time.Time      `json:"end"`
	Status    string         `json:"status"`
	Opened    int            `json:"opened"`
	Escalated int            `json:"escalated"`
	Recovered int            `json:"recovered"`
	Reasons   map[string]int `json:"reasons"`
	Preview   string         `json:"preview,omitempty"`
}

type caseAction struct {
	key, id, service string
	step             episodeStep
	summary          string
}

// Project only approved counters and fixed advice. Episode evidence is scoped
// to its end, never to earlier windows, even in a retrospective replay.
func caseNoticeSummary(c investigationResult, minutes int, latest bool) string {
	var b strings.Builder
	v := c.Impact
	if v.Requests > 0 {
		fmt.Fprintf(&b, " · 事件样本去重后 %d 个请求，明确失败 %d，结果未知 %d，失败率%s", v.Requests, v.Failed, v.Unknown, pctInvestigation(v.FailureRate))
	}
	if p := c.postmortem(minutes); p != nil {
		fmt.Fprintf(&b, " · 观测跨度 %d 分钟（含恢复确认期）", p.ElapsedMinutes)
		if p.Gaps {
			b.WriteString("，采集有缺口")
		}
		// Feedback has no timestamp. Never backdate it into earlier previews.
		switch {
		case !latest:
			b.WriteString("，当时的根因确认状态未知")
		case c.Feedback.Alert == "false_positive":
			b.WriteString("，人工标注为误报")
		case p.KnowledgeCandidate:
			b.WriteString("，根因已人工确认")
		default:
			b.WriteString("，根因未确认")
		}
	} else {
		switch {
		case v.Requests == 0:
			return ""
		case v.Unknown > 0:
			b.WriteString(" · 请先核对缺失或冲突的入口结果")
		case v.Gaps > 0:
			b.WriteString(" · 调用证据有缺口，请核对上下游时序")
		case len(v.Candidates) > 0:
			b.WriteString(" · 疑似下游异常传播，请核对调用时序及成功请求")
		default:
			b.WriteString(" · 请对照正常流量核查入口与依赖")
		}
	}
	return b.String()
}

func (a caseAction) alertSummary() string {
	if a.summary != "" {
		return a.summary
	}
	if a.step.Failed != nil {
		return fmt.Sprintf(" · 本窗已确认 %d 个失败请求，请核对入口与依赖", *a.step.Failed)
	}
	return " · 请求影响未知，请先按入口请求去重核对"
}

// Keep a previously confirmed recovery eligible after a cooldown while
// consecutive clean, comparable windows continue. Never bridge a gap.
func (r *investigationReport) indexWindows(in []episodeSeries) {
	r.windows = map[time.Time][]caseAction{}
	byPattern := map[string]map[time.Time]episodePoint{}
	for _, s := range in {
		key := investigationCaseID(s.Service, s.Source, s.Fingerprint, time.Time{}, r.Minutes)
		if byPattern[key] == nil {
			byPattern[key] = map[time.Time]episodePoint{}
		}
		for _, p := range s.Windows {
			t := p.End.UTC()
			byPattern[key][t] = p
			if _, ok := r.windows[t]; !ok {
				r.windows[t] = nil
			}
		}
	}
	for _, c := range r.Cases {
		e := c.Episode
		key := investigationCaseID(e.Service, e.Source, e.Fingerprint, time.Time{}, r.Minutes)
		a := caseAction{key: key, id: c.ID, service: e.Service}
		anchor := byPattern[key][e.End].Lines
		for _, s := range e.Steps {
			if s.Errors > 0 {
				anchor = max(anchor, byPattern[key][s.End].Lines)
			}
			a.step = s
			if s.End.Equal(e.End) {
				a.summary = caseNoticeSummary(c, r.Minutes, s.End.Equal(r.End))
			}
			r.windows[s.End] = append(r.windows[s.End], a)
		}
		if e.Recovered {
			interval := time.Duration(r.Minutes) * time.Minute
			for t := e.End.Add(interval); ; t = t.Add(interval) {
				p, ok := byPattern[key][t]
				if !ok || !p.complete() || p.Lines <= anchor/5 || p.Errors != 0 {
					break
				}
				a.step.End = t
				if t.Equal(r.End) {
					a.summary = caseNoticeSummary(c, r.Minutes, true)
				}
				r.windows[t] = append(r.windows[t], a)
				anchor = max(anchor, p.Lines)
			}
		}
	}
}

func casePlan(at time.Time, actions []caseAction, prev fleetNoticeState) (fleetNoticeState, caseDecision) {
	next := prev
	next.End = at
	next.Cases = maps.Clone(prev.Cases)
	if next.Cases == nil {
		next.Cases = map[string]string{}
	}
	d := caseDecision{End: at, Status: "quiet", Reasons: map[string]int{}}
	type entry struct{ key, value, text, kind string }
	var urgent, lines []entry
	for _, a := range actions {
		last := prev.Cases[a.key]
		active := strings.TrimPrefix(last, "high-") == a.id
		label := a.service + " · " + a.id[:10]
		switch {
		case a.step.State == "recovered":
			if !active {
				d.Reasons["not_open"]++
				continue
			}
			lines = append(lines, entry{a.key, "", "恢复 " + label + " · 连续三窗未见该模式的错误" + a.summary, "recover"})
		case !a.step.Eligible:
			d.Reasons["observing"]++
			continue
		case !active:
			line := fmt.Sprintf("新告警 %s · %d 行错误%s", label, a.step.Errors, a.alertSummary())
			if a.step.Escalated {
				urgent = append(urgent, entry{a.key, "high-" + a.id, "优先核查 · " + line, "open"})
			} else {
				lines = append(lines, entry{a.key, a.id, line, "open"})
			}
		case a.step.Escalated && last == a.id:
			urgent = append(urgent, entry{a.key, "high-" + a.id, fmt.Sprintf("恶化 %s · %d 行错误%s", label, a.step.Errors, a.alertSummary()), "escalate"})
		default:
			d.Reasons["duplicate"]++
		}
	}
	lines = append(urgent, lines...)
	if len(lines) == 0 {
		return next, d
	}
	var body, b strings.Builder
	// State and counts must describe only the lines seen by recipients.
	for i, line := range lines {
		if body.Len()+len(line.text)+1 > 1350 {
			d.Reasons["truncated"] = len(lines) - i
			fmt.Fprintf(&body, "另有 %d 项，请查看本地报告。\n", len(lines)-i)
			break
		}
		switch line.kind {
		case "recover":
			d.Recovered++
			delete(next.Cases, line.key)
		case "open":
			d.Opened++
			next.Cases[line.key] = line.value
		case "escalate":
			d.Escalated++
			next.Cases[line.key] = line.value
		}
		body.WriteString(line.text + "\n")
	}
	fmt.Fprintf(&b, "OpsAgent · 新告警 %d · 恶化 %d · 恢复 %d\n%s UTC · 最近 %d 分钟\n", d.Opened, d.Escalated, d.Recovered, at.Format("2006-01-02 15:04"), prev.Minutes)
	b.WriteString(body.String())
	b.WriteString("请核对独立请求和上下游记录，错误行数不代表失败请求数。")
	d.Preview = b.String()
	d.Status = "would_send"
	return next, d
}

func (r *investigationReport) replay(preview bool) {
	times := make([]time.Time, 0, len(r.windows))
	for t := range r.windows {
		times = append(times, t)
	}
	slices.SortFunc(times, time.Time.Compare)
	state := fleetNoticeState{Minutes: r.Minutes}
	for _, t := range times {
		next, d := casePlan(t, r.windows[t], state)
		if d.Status == "would_send" {
			if limit := noticeLimit(&state, t); limit != "" {
				d.Status = limit
			} else {
				next.Last = t
				next.Used = state.Used + 1
				state = next
			}
		}
		if !preview || d.Status != "would_send" {
			d.Preview = ""
		}
		r.Decisions = append(r.Decisions, d)
	}
}

func (r *investigationReport) deliver(ctx context.Context, o investigationOptions, send func(context.Context, string) error, now time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if send == nil || r.End.After(now) || now.Sub(r.End) >= time.Duration(r.Minutes)*time.Minute {
		return errors.New("仅可投递最近一个已结束窗口，历史数据请使用 --notify preview")
	}
	lock := o.state + ".lock"
	if os.Mkdir(lock, 0700) != nil {
		return errFleetNoticeState
	}
	defer os.Remove(lock)
	prev, err := readNoticeState(o.state, r.Minutes)
	if err != nil {
		return err
	}
	if !r.End.After(prev.End) {
		r.Delivery = &fleetNotice{Status: "replayed"}
		return nil
	}
	next, d := casePlan(r.End, r.windows[r.End], prev)
	if len(next.Cases) > 256 {
		return errFleetNoticeState
	}
	prev.End = r.End
	n := fleetNotice{Status: "quiet", Opened: d.Opened, Recovered: d.Recovered, Escalated: d.Escalated}
	n, err = commitNotice(ctx, o.state, send, now, prev, next, n, d.Preview)
	r.Delivery = &n
	d.Status, d.Preview = n.Status, ""
	if err != nil && d.Status == "quiet" {
		d.Status = "state_error"
	}
	return errors.Join(err, writeNoticeAudit(o.audit, r.End, r.Minutes, d))
}
