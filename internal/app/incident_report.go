package app

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// A local summary of one focused route. Index links back to the same
// discovery report without copying a template, route ID or trace key.
type incidentReport struct {
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
	RouteIndex int       `json:"route_index"`
	Impact     string    `json:"impact"`
	Evidence   []string  `json:"evidence"`
	Limits     []string  `json:"limits"`
	Direction  string    `json:"direction,omitempty"`
	NextCheck  string    `json:"next_check"`
	RootCause  string    `json:"root_cause"`
	AIStatus   string    `json:"ai_status"`
	Unchecked  []string  `json:"unchecked,omitempty"`
	StopReason string    `json:"stop_reason,omitempty"`
}

func buildIncidentReport(e *incident) *incidentReport {
	d := e.Discovery
	if d == nil || d.State != "ready" || d.AlertCount < 1 {
		return nil
	}
	index := -1
	for i, row := range d.Routes {
		if row.Status != "alert" {
			continue
		}
		if index < 0 {
			index = i
		}
		if e.AIProbe != nil && row.ID == e.AIProbe.Route {
			index = i
			break
		}
	}
	if index < 0 {
		return nil
	}
	row := d.Routes[index]
	r := &incidentReport{
		Start: d.Start.UTC(), End: d.End.UTC(), RouteIndex: index, RootCause: "unknown",
		Evidence:  []string{},
		Impact:    fmt.Sprintf("本窗有 %d 个接口告警。重点接口共 %d 次请求，P95 为 %d ms，HTTP 5xx 有 %d 次。", d.AlertCount, row.Requests, row.P95MS, row.Errors5xx),
		Limits:    []string{"异常重合不能证明因果，根因待核实。"},
		NextCheck: "对比同一接口快慢请求的分段耗时，核对处理、等待和重试时间。",
	}
	switch e.AIStatus {
	case "selected", "budget", "fallback", "skipped":
		r.AIStatus = e.AIStatus
	default:
		r.AIStatus = "disabled"
	}
	// Build observations from typed counts. Do not interpolate findings,
	// case descriptions or text supplied by providers into the report.
	if row.BaselineMS != nil {
		r.Evidence = append(r.Evidence, fmt.Sprintf("历史 P95 基线为 %d ms。", *row.BaselineMS))
	}
	if p := row.Policy; p != nil {
		if slices.Contains(row.Reasons, "absolute_p95") {
			r.Evidence = append(r.Evidence, fmt.Sprintf("P95 达到 %d ms 告警阈值。", p.APIP95MS))
		}
		if row.Requests < p.MinRequests {
			r.Limits = append(r.Limits, "请求量低于常规评估门槛，需对照相邻完整窗口。")
		}
		if slices.Contains(row.Reasons, "slow_fraction") {
			r.Evidence = append(r.Evidence, fmt.Sprintf("耗时至少 %d ms 的请求有 %d 次。", p.SlowMS, row.SlowRequests))
		}
	}
	if row.BusinessKnown > 0 || row.Policy != nil && row.Policy.BusinessEnabled {
		r.Evidence = append(r.Evidence, fmt.Sprintf("已知业务结果 %d 次，其中失败 %d 次。另有 %d 次结果未知。", row.BusinessKnown, row.BusinessFailures, row.Requests-row.BusinessKnown))
	}
	if slices.Contains(row.Reasons, "business_failure") {
		r.NextCheck = "核对业务成功码和失败分支，检查 HTTP 200 中的业务失败。"
	}
	if slices.Contains(row.Reasons, "http_5xx") {
		r.Evidence = append(r.Evidence, "HTTP 5xx 占比达到告警条件。")
		r.NextCheck = "按请求对照网关和应用返回的状态码，定位 5xx 来源。"
	}
	if row.RCA == nil || len(row.RCA.Samples) == 0 {
		r.Limits = append(r.Limits, "缺少请求样本，无法核对请求内的先后顺序。")
	}
	if e.AIReason == "evidence" && r.AIStatus == "skipped" {
		r.Limits = append(r.Limits, "没有同时满足核查条件的证据，已跳过模型。")
	}
	if p := e.AIProbe; p != nil && p.Route == row.ID {
		switch p.Stop {
		case "plan_unavailable", "model_stop", "insufficient_overlap", "reassessment_unavailable", "model_abstained", "hypothesis_selected":
			r.StopReason = p.Stop
		}
		// Only names from the local catalogue can enter this list. An unchecked
		// alternative remains a gap even after a syntactically valid selection.
		if row.Policy != nil && row.RCA != nil {
			plan := probeOptions(row, discoveryEvidence(row))
			for _, c := range plan.Candidates {
				if c.ID == "stop" || c.ID == p.Tool || slices.ContainsFunc(p.Additional, func(step probeStep) bool { return step.Tool == c.ID }) {
					continue
				}
				r.Unchecked = append(r.Unchecked, c.ID)
			}
			if len(r.Unchecked) > 0 {
				r.Limits = append(r.Limits, "仍有可核查方向未检查，不能排除。")
			}
		}
		r.addCheck(p.Tool, p.Check)
		for _, step := range p.Additional[:min(maxProbeChecks-1, len(p.Additional))] {
			r.addCheck(step.Tool, step.Check)
		}
	}
	if r.AIStatus == "selected" && row.RCA != nil && row.RCA.Review != nil {
		// Rebuild the local catalogue, never reuse arbitrary review text.
		v := row.RCA.Review
		for _, c := range discoveryEvidence(row).Candidates {
			if c.ID == v.Primary {
				r.Direction, r.NextCheck = c.ID, c.Verify
				if len(c.Counter) > 0 {
					r.Limits = append(r.Limits, "请求样本与窗口资源信号不一致，需核对同一时段的依赖耗时。")
				}
				break
			}
		}
		if v.Assessment.Status == "disagrees" {
			r.Limits = append(r.Limits, "模型与本地交集规则的优先级不同，需人工复核。")
		}
	}
	// Casebook trimming handles that combination separately. A derived
	// report must never prevent a valid incident from reaching the journal.
	if d.CasebookStatus == "" {
		copy := *e
		copy.Report = r
		if b, err := json.Marshal(&copy); err != nil || len(b) > incidentBytes(e) {
			return nil
		}
	}
	return r
}

func (r *incidentReport) addCheck(tool string, c *probeResult) {
	var name string
	switch tool {
	case "http":
		name = "HTTP 5xx"
	case "business":
		name = "业务失败"
	case "application":
		name = "应用错误"
	case "mysql", "redis", "rabbitmq":
		name = tool + " 耗时或等待偏高"
	default:
		return
	}
	if c == nil || (c.Scope != "window" && c.Scope != "samples") {
		r.Evidence = append(r.Evidence, name+"核查未取得可用证据。")
		r.Limits = append(r.Limits, "缺少交集证据，不能按零匹配处理。")
		return
	}
	scope := "全窗"
	if c.Scope == "samples" {
		scope = "仅保留样本，不代表全窗"
	}
	r.Evidence = append(r.Evidence, fmt.Sprintf("%s核查（%s）在耗时至少 %d ms 的 %d 条记录中匹配 %d 条，未知 %d 条。", name, scope, c.Threshold, c.Slow, c.Matched, c.Unknown))
}
