package app

import (
	"fmt"
	"strings"
	"time"
)

// Render only local, structured fields. Never include raw events, trace IDs,
// user-supplied prose, source text, or a free-form model response.
func renderFleetBug(r fleetReport) string {
	var b strings.Builder
	fmt.Fprintln(&b, "# 故障核查报告（待复现）")
	fmt.Fprintf(&b, "\n观测区间 %s 至 %s，共 %d 个来源。末窗 %d 分钟。根因未确认。\n", r.Start.Format(time.RFC3339), r.End.Format(time.RFC3339), len(r.Services), r.Minutes)
	if r.Inventory != nil {
		fmt.Fprintf(&b, "就绪身份 %d 个，至少一窗有日志 %d 个。覆盖缺口记录 %d 条。\n", r.Inventory.Ready, r.Inventory.CoveredAny, len(r.Gaps))
	}
	if r.Investigation != nil {
		fmt.Fprintf(&b, "依赖核查 %s，停止原因 %s。\n", r.Investigation.Status, r.Investigation.Stop)
	}
	if r.Proposal != nil || len(r.Patterns)+len(r.Trends) > 0 {
		b.WriteString("\n## 业务异常与待核查假设\n\n")
		r.writeBusinessAnalysis(&b)
	}
	if r.Follow != nil {
		fmt.Fprintf(&b, "\n## 跨服务核查\n\n停止原因 %s，未核查的失败服务 %d 个。\n", r.Follow.Stop, r.Follow.UnvisitedFailures)
		for _, s := range r.Follow.Steps {
			note := ""
			if s.HintOnly {
				note = "（仅同编号线索，调用关系待核实）"
			}
			fmt.Fprintf(&b, "\n- 第 %d 层 %s %s %s%s\n", s.Depth, s.Service, s.Via, s.Status, note)
		}
	}
	if len(r.Clusters) > 0 {
		total, repeats := 0, 0
		for _, v := range r.Clusters {
			total += v.Count
			repeats += v.Duplicates
		}
		fmt.Fprintf(&b, "\n## 事件样本\n\n%d 条唯一事件归入 %d 组，另有 %d 条重复记录。组数不能代表独立事故数。\n", total, len(r.Clusters), repeats)
		for i, c := range r.Clusters {
			if i == 10 {
				fmt.Fprintln(&b, "- 其余分组见 JSON。")
				break
			}
			fmt.Fprintf(&b, "- %s / %s，模式 %d，第 %d 至 %d 窗，%d 条。\n", c.Service, c.Kind, c.Pattern, c.FirstWindow, c.LastWindow, c.Count)
		}
	}
	r.writeChanges(&b, true)
	if len(r.Confidence) == 0 && len(r.Changes) == 0 {
		fmt.Fprintln(&b, "\n当前证据不足以提出故障假设。检查采集范围和缺失样本。")
	}
	for _, p := range r.Priorities {
		service := p.Service
		first := true
		for _, a := range r.Confidence {
			if a.Service != service {
				continue
			}
			if first {
				fmt.Fprintf(&b, "\n## %s · %s\n\n触发条件待核实。末窗错误 %d 行，连续 %d 个窗口有错误。\n", service, p.Level, p.LatestErrors, p.Streak)
				for _, v := range r.Outcomes {
					if v.Service == service {
						fmt.Fprintf(&b, "样本 %d 条，失败 %d 条，其中 2xx 业务失败 %d 条，未知 %d 条。\n", v.Requests, v.Failed, v.BusinessFailures2xx, v.Unknown)
					}
				}
				fmt.Fprintln(&b, "\n在隔离环境固定部署版本和输入类型，分别回放失败样本及成功对照，核对响应和下游错误是否同步变化。")
				found := false
				for _, s := range r.Sites {
					if s.Service != service {
						continue
					}
					if s.Status == "truncated" {
						fmt.Fprintln(&b, "\n- 源码检索已截断，候选可能不完整。")
					} else if s.Status != "candidate" {
						fmt.Fprintf(&b, "\n- 未定位分支，检索状态 %s。\n", s.Status)
					} else {
						fmt.Fprintf(&b, "\n- 代码候选 `%s:%d`，函数 `%s`，版本依据 %s。尚未证明执行到此处。\n", s.File, s.Line, s.Function, s.Anchor)
						found = true
					}
				}
				if !found && r.Burst != nil && r.Burst.Code != nil {
					for _, site := range r.Burst.Code.Sites {
						if site.Location.Service == service {
							fmt.Fprintln(&b, "\n已取得日志记录位置。请求关联和源码匹配状态见短窗分析或 JSON 详情。")
							found = true
							break
						}
					}
				}
				if !found && !r.hasChangeCandidates(service) {
					fmt.Fprintln(&b, "\n代码位置未定位。先补充构建记录、业务码和请求入口。")
				}
				first = false
			}
			fmt.Fprintf(&b, "\n### %s · %s\n\n- 支持证据  %s\n- 反例  %s\n- 证据缺口  %s\n", a.Kind, a.Level, observationsText(a.Support), observationsText(a.Counter), observationsText(a.Missing))
		}
		if first {
			continue
		}
		for _, item := range r.Repairs {
			if item.Service == service {
				fmt.Fprintf(&b, "\n**%s 人工审核**\n\n- 前提  %s\n- 建议  %s\n- 回归测试  %s\n", item.Kind, item.Prerequisite, item.Change, item.Test)
			}
		}
	}
	fmt.Fprintln(&b, "\n## 人工验收\n\n- 建议  核对业务规则和部署版本，先排除预期拒绝，再用脱敏输入尝试复现。\n- 回归测试  覆盖正常、预期拒绝与故障输入，核对响应、业务码和依赖调用。")
	fmt.Fprintln(&b, "\n仅供内部审核。未执行修复或回归测试，未向外部系统提交工单。")
	return b.String()
}
