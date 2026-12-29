package app

import (
	"context"
	"slices"
	"strconv"
)

// Review is a suggestion attached to one local diagnosis. Only validated
// references and a check from the local catalogue reach the journal.
type discoveryReview struct {
	Assessment  reviewAssessment `json:"assessment"`
	Primary     string           `json:"primary"`
	Evidence    string           `json:"evidence"`
	Counter     string           `json:"counter,omitempty"`
	Alternative string           `json:"alternative"`
	NextCheck   string           `json:"next_check"`
}

func (m *monitor) reviewDiscovery(ctx context.Context, e *incident, prior map[string]int, pending bool) {
	// Only review newly opened routes. A deferred notification already recorded
	// the open set, so re-evaluate the current evidence when it becomes due.
	e.AIReason = "evidence"
	for _, row := range e.Discovery.Routes {
		if _, alreadyOpen := prior[row.ID]; alreadyOpen && !pending {
			continue
		}
		data := discoveryEvidence(row)
		if len(data.Candidates) < 2 {
			continue
		}
		var refs map[string]*caseReference
		if m.cfg.aiCaseReferences {
			refs = attachCaseReferences(&data, row.RCA.Recall)
			if len(refs) == 0 {
				continue
			}
		}
		e.AIReason = ""
		var choice rcaChoice
		var ok bool
		if m.cfg.aiInvestigate {
			plan := probeOptions(row, data)
			if len(plan.Candidates) < 2 {
				e.AIReason = "evidence"
				continue
			}
			choice, ok = m.investigateCause(ctx, e, row, data, plan)
		} else {
			choice, ok = m.rankInput(ctx, e, data)
		}
		if !ok {
			return
		}
		// rankInput has validated evidence and citation ownership together.
		if ref := refs[choice.Incident]; ref != nil {
			ref.Cited = true
		}
		for _, c := range data.Candidates {
			if c.ID == choice.Primary {
				row.RCA.Review = &discoveryReview{
					Assessment: assessReview(row, data, c.ID),
					Primary:    c.ID, Evidence: choice.Evidence, Counter: choice.Counter,
					Alternative: choice.Alternative, NextCheck: c.Verify,
				}
				break
			}
		}
		return // Review one route per transition, including any correction.
	}
}

// Build a fresh projection. Never serialize the report, policy, sample,
// findings or map keys supplied by a data source. Facts are decimal aggregates.
func discoveryEvidence(row discoveryRow) rcaInput {
	r := row.RCA
	if row.Status != "alert" || r == nil || len(r.Samples) == 0 || row.Policy == nil ||
		row.Requests < max(5, row.Policy.MinRequests) {
		return rcaInput{}
	}
	in := rcaInput{Entry: "discovery", Facts: map[string]string{"requests": strconv.Itoa(row.Requests)}}
	add := func(id, question, ref string, count int, check string) {
		in.Facts[ref] = strconv.Itoa(count)
		in.Candidates = append(in.Candidates, hypothesis{
			ID: id, Question: question, Support: []string{ref}, Verify: check,
			Limit: "聚合信号和有限样本只能提供排查方向，不能证明因果。",
		})
	}
	if row.P95MS > 0 && (slices.Contains(row.Reasons, "absolute_p95") || slices.Contains(row.Reasons, "relative_p95")) {
		add("latency", "请求尾部耗时是否集中在某一处理阶段？", "p95_ms", row.P95MS, "对比慢请求与正常请求各阶段耗时，核对未覆盖区间。")
		if row.BaselineMS != nil {
			in.Facts["baseline_ms"] = strconv.Itoa(*row.BaselineMS)
		}
	}
	if row.Errors5xx > 0 && slices.Contains(row.Reasons, "http_5xx") {
		add("http", "网关或应用是否返回异常响应？", "errors_5xx", row.Errors5xx, "对照网关和应用的状态码，核实 5xx 的返回位置。")
	}
	if row.BusinessFailures > 0 && slices.Contains(row.Reasons, "business_failure") {
		add("business", "是否进入业务失败分支？", "business_failures", row.BusinessFailures, "核实业务码规则，检查失败分支和 HTTP 200 下的业务失败。")
		in.Facts["business_known"] = strconv.Itoa(row.BusinessKnown)
	}
	if o := row.Overlap; o != nil && in.Facts["p95_ms"] != "" && in.Facts["business_failures"] != "" {
		// These are joint counts for this route and closed window, never
		// inferred from marginal rates or from the retained examples.
		in.Facts["slow_threshold_ms"] = strconv.Itoa(o.ThresholdMS)
		in.Facts["slow_requests"] = strconv.Itoa(o.Slow)
		in.Facts["slow_failed"] = strconv.Itoa(o.SlowFailed)
		in.Facts["slow_unknown"] = strconv.Itoa(o.SlowUnknown)
		for i, c := range in.Candidates {
			switch c.ID {
			case "latency":
				in.Candidates[i].Limit = "优先排查能解释多数慢请求的方向。slow_requests 为达到阈值的请求数，slow_unknown 是其中业务结果未知数。"
			case "business":
				in.Candidates[i].Limit = "slow_failed 是慢请求中已知业务失败数。两种异常同时存在不表示发生在同一请求，重合也不能证明因果。"
			}
		}
	}
	if len(r.Application) != len(r.Samples) {
		return in
	}
	errorSamples := 0
	for _, link := range r.Application {
		if link.State == "matched" && link.Errors > 0 {
			errorSamples++
		}
	}
	if errorSamples > 0 {
		add("application", "关联样本是否出现应用错误？", "samples_with_errors", errorSamples, "核对请求内错误发生位置和响应时间，排除已处理的异常。")
	}
	// No service-window metric can create a request-level candidate.
	for _, kind := range dependencyKinds {
		slow, conflicts := 0, 0
		for _, link := range r.Application {
			if link.State != "matched" || link.Dependencies == nil {
				continue
			}
			dep := link.Dependencies.ByKind[kind]
			if dep == nil || dep.State != "elevated" ||
				(dep.MaxMS == nil || *dep.MaxMS < dependencySlowMS) && (dep.MaxWaitMS == nil || *dep.MaxWaitMS < dependencySlowMS) {
				continue
			}
			slow++
			if slices.Contains(link.Dependencies.Disagreement, kind) {
				conflicts++
			}
		}
		if slow == 0 {
			continue
		}
		add(kind, kind+" 调用或等待是否拖慢请求？", kind+"_slow_samples", slow, "核对同一请求内 "+kind+" 调用与等待的起止时间，排除重叠并对照窗口资源信号。")
		if conflicts > 0 {
			ref := kind + "_window_disagreement"
			in.Facts[ref] = strconv.Itoa(conflicts)
			in.Candidates[len(in.Candidates)-1].Counter = []string{ref}
		}
	}
	return in
}
