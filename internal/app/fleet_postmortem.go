package app

import (
	"fmt"
	"io"
	"strings"
	"time"
)

// Feedback is independent of the model. Missing labels never enter a
// denominator, and a hypothesis cannot become a confirmed cause by repetition.
type investigationQuality struct {
	Timed              int      `json:"timed_investigations"`
	MeanMS             *float64 `json:"mean_investigation_ms"`
	Cases              int      `json:"cases"`
	Recovered          int      `json:"recovered"`
	WithRequests       int      `json:"with_requests"`
	ToolChecks         int      `json:"tool_checks"`
	Complete           int      `json:"complete_checks"`
	Partial            int      `json:"partial_checks"`
	Missing            int      `json:"missing_checks"`
	Requests           int      `json:"model_requests"`
	Valid              int      `json:"valid_choices"`
	Tokens             int64    `json:"known_tokens"`
	UnknownUsage       int      `json:"unknown_usage"`
	RatedAdvice        int      `json:"rated_advice"`
	Accepted           int      `json:"accepted_advice"`
	RatedAlerts        int      `json:"rated_alerts"`
	FalsePositives     int      `json:"false_positives"`
	Confirmed          int      `json:"confirmed"`
	RequestCoverage    *float64 `json:"cases_with_requests_rate"`
	CompleteRate       *float64 `json:"complete_check_rate"`
	ValidRate          *float64 `json:"valid_choice_rate"`
	AdoptionRate       *float64 `json:"adoption_rate"`
	FalsePositiveShare *float64 `json:"false_positive_share"`
	ConfirmedRate      *float64 `json:"confirmed_case_share"`
}

func evaluateInvestigations(items []investigationResult) investigationQuality {
	q := investigationQuality{Cases: len(items)}
	var ms int64
	for _, c := range items {
		if c.ElapsedMS != nil {
			q.Timed++
			ms += *c.ElapsedMS
		}
		if c.Episode.Recovered {
			q.Recovered++
		}
		if c.Impact.Requests > 0 {
			q.WithRequests++
		}
		run := c.Investigation
		q.Requests += run.Requests
		q.Valid += run.Valid
		q.Tokens += run.Tokens
		q.UnknownUsage += run.UnknownUsage
		for _, step := range run.Steps {
			q.ToolChecks++
			switch step.Observation.Status {
			case "observed":
				q.Complete++
			case "partial":
				q.Partial++
			default:
				q.Missing++
			}
		}
		f := c.Feedback
		if f.Alert != "" {
			q.RatedAlerts++
			if f.Alert == "false_positive" {
				q.FalsePositives++
			}
		}
		if f.Advice != "" {
			q.RatedAdvice++
			if f.Advice == "accepted" {
				q.Accepted++
			}
		}
		if f.ConfirmedCause != "" {
			q.Confirmed++
		}
	}
	if q.Timed > 0 {
		mean := float64(ms) / float64(q.Timed)
		q.MeanMS = &mean
	}
	q.RequestCoverage = verifyRatio(q.WithRequests, q.Cases)
	q.CompleteRate = verifyRatio(q.Complete, q.ToolChecks)
	q.ValidRate = verifyRatio(q.Valid, q.Requests)
	q.AdoptionRate = verifyRatio(q.Accepted, q.RatedAdvice)
	q.FalsePositiveShare = verifyRatio(q.FalsePositives, q.RatedAlerts)
	q.ConfirmedRate = verifyRatio(q.Confirmed, q.Cases)
	return q
}

type casePostmortem struct {
	FirstWindowStart   time.Time `json:"first_window_start"`
	Recovery           time.Time `json:"recovery_observed"`
	ElapsedMinutes     int64     `json:"elapsed_minutes"`
	Gaps               bool      `json:"gaps"`
	Conclusion         string    `json:"conclusion"`
	KnowledgeCandidate bool      `json:"knowledge_candidate"`
	Checks             []string  `json:"next_checks"`
}

func (c investigationResult) postmortem(minutes int) *casePostmortem {
	e := c.Episode
	if !e.Recovered {
		return nil
	}
	start := e.Start.Add(-time.Duration(minutes) * time.Minute)
	p := &casePostmortem{FirstWindowStart: start, Recovery: e.End, ElapsedMinutes: (e.End.Unix() - start.Unix()) / 60, Conclusion: "unknown"}
	for _, s := range e.Steps {
		if s.Gap || s.State == "interrupted" {
			p.Gaps = true
		}
	}
	if f := c.Feedback; f.ConfirmedCause != "" {
		p.Conclusion = f.ConfirmedCause
		p.KnowledgeCandidate = true
	}
	if p.Gaps {
		p.Checks = append(p.Checks, "核对采集缺口，避免将缺窗时间算作持续故障。")
	}
	if c.Impact.Requests == 0 || c.Impact.Unknown > 0 {
		p.Checks = append(p.Checks, "补齐入口业务结果，先去重再评估失败范围。")
	}
	if len(c.Impact.Candidates) > 0 {
		p.Checks = append(p.Checks, "核对候选依赖的调用时序，并用成功请求验证反例。")
	}
	if c.Impact.Gaps > 0 || c.Impact.Cycles > 0 {
		p.Checks = append(p.Checks, "核查跨服务缺口、并发调用和重试，不按时间重叠归因。")
	}
	if p.KnowledgeCandidate {
		p.Checks = append(p.Checks, "把人工确认的场景加入回归测试，核对修复后同等流量下的结果。")
	} else {
		p.Checks = append(p.Checks, "保留待核查状态，补充独立证据后再归档。")
	}
	return p
}

func pctInvestigation(rate *float64) string {
	if rate == nil {
		return "未知"
	}
	return fmt.Sprintf("%.1f%%", *rate*100)
}

func (r investigationReport) markdown(out io.Writer) error {
	var b strings.Builder
	q := r.Quality
	fmt.Fprintf(&b, "# 故障调查与恢复复盘\n\n共 %d 个事件，%d 个已观测恢复。时间均为 UTC，窗口跨度包含恢复确认期。\n\n", q.Cases, q.Recovered)
	fmt.Fprintf(&b, "工具完整返回 %d/%d，模型有效选择 %d/%d，已知用量 %d Token，缺失用量 %d 次。\n\n", q.Complete, q.ToolChecks, q.Valid, q.Requests, q.Tokens, q.UnknownUsage)
	fmt.Fprintf(&b, "有请求证据的事件占比 %s，已标注告警中的误报占比 %s（标注 %d），建议采纳率 %s（评价 %d），人工确认根因 %d 项。\n\n", pctInvestigation(q.RequestCoverage), pctInvestigation(q.FalsePositiveShare), q.RatedAlerts, pctInvestigation(q.AdoptionRate), q.RatedAdvice, q.Confirmed)
	if q.MeanMS != nil {
		fmt.Fprintf(&b, "云端调查平均耗时 %.1f ms（%d 个计时事件）。\n\n", *q.MeanMS, q.Timed)
	}
	for _, c := range r.Cases {
		e, v := c.Episode, c.Impact
		fmt.Fprintf(&b, "## %s / %s / %s\n\n事件编号 %s。共 %d 行错误，按入口去重 %d 个请求，成功 %d，失败 %d，未知 %d。失败率 %s。\n\n", e.Service, e.Source, e.Fingerprint, c.ID, e.Errors, v.Requests, v.Success, v.Failed, v.Unknown, pctInvestigation(v.FailureRate))
		fmt.Fprintf(&b, "关联 %d 个服务，%d 个入口接口，其中 %d 个出现失败。调用证据缺口 %d 组。\n\n", v.Services, v.Routes, v.FailedRoutes, v.Gaps)
		if c.Probe != nil {
			fmt.Fprintf(&b, "%s\n\n", c.Probe.text())
		}
		for _, a := range v.Affected {
			fmt.Fprintf(&b, "- 入口 %s，接口代号 %s，明确失败 %d 个请求\n", a.Entry, a.Endpoint, a.Failed)
		}
		for _, edge := range v.Edges {
			fmt.Fprintf(&b, "- %s → %s，调用 %d，失败 %d，未知 %d\n", edge.From, edge.To, edge.Calls, edge.Failed, edge.Unknown)
		}
		if len(v.Candidates) > 0 {
			fmt.Fprintf(&b, "\n待验证的传播源候选：%s。调用关系本身无法证明根因。\n", strings.Join(v.Candidates, "、"))
		}
		if len(v.Coincident) > 0 {
			fmt.Fprintf(&b, "\n仅同窗出现：%s。\n", strings.Join(v.Coincident, "、"))
		}
		b.WriteString("\n| 窗口结束 | 状态 | 错误行 | 恶化 | 有缺窗 |\n|---|---|---:|---|---|\n")
		for _, s := range e.Steps {
			fmt.Fprintf(&b, "| %s | %s | %d | %t | %t |\n", s.End.Format(time.RFC3339), s.State, s.Errors, s.Escalated, s.Gap)
		}
		fmt.Fprintf(&b, "\n调查停止原因 %s。已知用量 %d Token。\n\n", c.Investigation.Stop, c.Investigation.Tokens)
		for _, m := range c.Investigation.Preview {
			fmt.Fprintf(&b, "模型输入预览（%s）\n\n    %s\n\n", m.Role, strings.ReplaceAll(m.Content, "\n", "\n    "))
		}
		for _, s := range c.Investigation.Steps {
			fmt.Fprintf(&b, "- %s · %s，观测数 %d，异常数 %d，缺口 %d\n", s.Tool, s.Observation.Status, s.Observation.Count, s.Observation.Failures, s.Observation.Unknown)
		}
		if p := c.Postmortem; p != nil {
			fmt.Fprintf(&b, "\n### 恢复复盘\n\n%s 至 %s，观测跨度 %d 分钟。根因 %s。", p.FirstWindowStart.Format(time.RFC3339), p.Recovery.Format(time.RFC3339), p.ElapsedMinutes, p.Conclusion)
			if p.KnowledgeCandidate {
				b.WriteString("已人工确认，可作为知识库候选。")
			}
			b.WriteString("\n\n")
			for _, s := range p.Checks {
				fmt.Fprintf(&b, "- %s\n", s)
			}
		} else {
			b.WriteString("\n未确认恢复，继续观察。\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("## 通知回放（按窗口模拟）\n\n")
	for _, v := range r.Decisions {
		fmt.Fprintf(&b, "- %s · %s，新增 %d，升级 %d，恢复 %d\n", v.End.Format(time.RFC3339), v.Status, v.Opened, v.Escalated, v.Recovered)
		if v.Preview != "" {
			fmt.Fprintf(&b, "\n    %s\n\n", strings.ReplaceAll(v.Preview, "\n", "\n    "))
		}
	}
	if r.Delivery != nil {
		fmt.Fprintf(&b, "\n实际投递状态 %s\n", r.Delivery.Status)
	}
	_, err := io.WriteString(out, b.String())
	return err
}
