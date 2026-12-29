package app

import "fmt"

// A local review checklist, never a patch or instructions for an executor.
// Service-level frames cannot identify which call failed in a given request.
type fleetRepair struct {
	Service      string `json:"service"`
	Kind         string `json:"kind"`
	Status       string `json:"status"`
	Evidence     string `json:"evidence"`
	Prerequisite string `json:"prerequisite"`
	Change       string `json:"change"`
	Test         string `json:"test"`
}

// Keep a checklist for each observed family. A model decision, an old case,
// a shared host or a coincident frame cannot promote one to a repair candidate.
func suggestFleetRepairs(r fleetReport) []fleetRepair {
	type key struct{ service, kind string }
	checks := map[key]fleetRequestCheck{}
	for _, c := range r.RequestChecks {
		checks[key{c.Service, c.Kind}] = c
	}
	rows := map[string]fleetEvidence{}
	if r.Investigation != nil {
		for _, row := range r.Investigation.Rows {
			rows[row.Service] = row
		}
	}

	var out []fleetRepair
	for _, s := range r.Services {
		if s.latestErrors() == 0 {
			continue
		}
		before := len(out)
		row := rows[s.Service]
		for _, kind := range []string{"mysql", "redis", "mq"} {
			c := checks[key{s.Service, kind}]
			lines := 0
			if row.Errors == s.latestErrors() {
				lines = row.matches(kind)
			}
			gaps := c.Unlinked + c.TimeMismatch + c.UnknownEvents + c.PrecisionLimitedInside
			if c.FailedMatched == 0 && c.SuccessfulMatched == 0 && c.Keywords == 0 && gaps == 0 && lines == 0 {
				continue
			}
			item := fleetRepair{Service: s.Service, Kind: kind, Status: "collect_evidence"}
			if c.Failed > 0 {
				item.Evidence = fmt.Sprintf("失败请求中关联 %d/%d，错误调用 %d 次，慢调用 %d 次。", c.FailedMatched, c.Failed, c.Errors, c.Slow)
			}
			if c.Successful > 0 {
				item.Evidence += fmt.Sprintf("成功请求中关联 %d/%d。", c.SuccessfulMatched, c.Successful)
			}
			if c.Keywords > 0 {
				item.Evidence += fmt.Sprintf("请求内关键词事件 %d 条。", c.Keywords)
			}
			if gaps > 0 {
				item.Evidence += fmt.Sprintf("另有 %d 条事件缺少请求、时间不符、精度不足或业务结果未知。", gaps)
			}
			if lines > 0 {
				item.Evidence += fmt.Sprintf("末窗 %d 行错误提及该依赖，日志行数不代表失败请求数。", lines)
			}
			if c.Failed > 0 && c.FailedMatched > 0 && c.Errors > 0 {
				item.Status = "candidate"
				item.Prerequisite = repairSourceCheck(r, s.Service)
				if c.Successful == 0 {
					item.Prerequisite += "补采同路由的成功请求作对照。"
				} else if c.SuccessfulMatched > 0 {
					item.Prerequisite += "成功请求也有关联，先核对失败路径是否缺少容错。"
				}
				item.Change, item.Test = repairPlan(kind)
			} else {
				item.Prerequisite = "尚未确认失败请求内的依赖异常，仅补证。"
				item.Change = "对该依赖记录请求内的调用区间、操作类型与返回类别，区分失败、慢调用和关键词。"
				item.Test = "在隔离环境回放一次成功和一次失败，验证同窗其他请求的错误不会被归入本请求。"
			}
			out = append(out, item)
		}
		app := checks[key{s.Service, "application"}]
		if before == len(out) || app.InRequest > 0 || app.PrecisionLimited > 0 {
			evidence := fmt.Sprintf("末窗 %d 行错误，缺少可归属的依赖异常。", s.latestErrors())
			if app.PrecisionLimited > 0 {
				evidence = fmt.Sprintf("应用错误中 %d 条受时间精度限制，先核对时间戳来源和采集精度。", app.PrecisionLimited)
			} else if app.InRequest > 0 {
				evidence = fmt.Sprintf("请求区间内有 %d 条应用错误事件，不能据此判定请求失败。", app.InRequest)
			}
			out = append(out, fleetRepair{
				Service: s.Service, Kind: "application", Status: "collect_evidence",
				Evidence:     evidence,
				Prerequisite: "先确认请求是否实际失败，暂不归因。",
				Change:       "对齐匿名请求标识、最终业务结果、请求起止及依赖调用区间，保留覆盖缺口。",
				Test:         "回放跨服务同名请求和缺失调用记录，确认不会串联或误报健康。",
			})
		}
	}
	// A quiet logger can still conceal a business failure. Keep the review
	// separate from dependency hypotheses, which require logged errors.
	for _, v := range r.Outcomes {
		if v.BusinessFailures2xx == 0 {
			continue
		}
		out = append(out, fleetRepair{Service: v.Service, Kind: "business", Status: "collect_evidence", Evidence: fmt.Sprintf("样本中 %d 次 HTTP 2xx 返回业务失败。", v.BusinessFailures2xx), Prerequisite: "确认成功码约定及是否属于预期业务拒绝。", Change: "用匿名请求编号核查业务分支，保留实际依赖结果。", Test: "回放成功、业务拒绝和缺失结果码三种响应，确认不会混淆。"})
	}
	return out
}

func repairSourceCheck(r fleetReport, service string) string {
	for _, v := range r.Versions {
		if v.Service != service || v.Status != "digest_matched" || v.Revision == "" {
			continue
		}
		for _, l := range r.Locations {
			if l.Service == service && l.Status == "revision_matched" && l.Revision == v.Revision {
				return "已有对应版本的服务帧，仍需逐请求复现并确认异常传播路径。"
			}
		}
	}
	return "先核对部署镜像摘要、构建提交和实际请求调用点，复现后再审查修改。"
}

// A failed dependency event does not tell us the operation's semantics.
// Make each change conditional and pair it with an observable regression test.
func repairPlan(kind string) (change, test string) {
	switch kind {
	case "mysql":
		return "若确认查询在请求取消后仍占用连接，将请求上下文传给 QueryContext，并在所有退出路径关闭结果集。", "在隔离库模拟慢查询并取消请求，验证错误返回、占用连接数回落和后续正常查询。"
	case "redis":
		return "若确认可回源的缓存读取把未命中当成服务错误，分开处理未命中、超时和连接失败，对回源设置并发上限。", "分别模拟命中、未命中和超时，验证返回值、回源次数及并发上限，确认不会将依赖故障当成空数据。"
	case "mq":
		return "若发布方等待确认超时并重复投递，复用业务幂等键，在消费端将去重记录和业务写入放进同一事务。", "在隔离队列模拟确认丢失和重复投递，验证业务只生效一次，失败回滚后仍可重试。"
	}
	return "", ""
}
