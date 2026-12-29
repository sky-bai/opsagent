package app

import (
	"context"
	"strconv"
	"strings"
)

const maxProbeChecks = 3

const followupPrompt = `你在做有次数上限的只读核查。checked_工具名_slow 是慢请求数，matched 是其中的异常数，unknown 是其中未知数，samples_only 为 1 表示仅覆盖有限样本，不能外推。候选 check_工具名 代表继续核查一个新方向，不是结论。如果重合很少且有其他可能解释慢请求的信号，优先继续核查。证据足够时选择已核查的方向；latency 表示继续拆解耗时；证据不足可 stop。优先使用已核查的统计，勿推断因果。` + discoveryRankPrompt

// Rebuild from approved observations, not prior model text. A check action
// can never be a final finding. A tool is removed as soon as it runs.
func followupInput(in, plan rcaInput, steps []probeStep, limit int) rcaInput {
	next := rcaInput{Entry: "followup", Facts: map[string]string{}}
	for _, key := range []string{"requests", "p95_ms", "baseline_ms"} {
		if v, ok := in.Facts[key]; ok {
			next.Facts[key] = v
		}
	}
	seen := map[string]*probeResult{}
	for _, s := range steps {
		r := s.Check
		seen[s.Tool] = r
		prefix := "checked_" + s.Tool + "_"
		next.Facts[prefix+"slow"] = strconv.Itoa(r.Slow)
		next.Facts[prefix+"matched"] = strconv.Itoa(r.Matched)
		next.Facts[prefix+"unknown"] = strconv.Itoa(r.Unknown)
		next.Facts[prefix+"threshold_ms"] = strconv.Itoa(r.Threshold)
		next.Facts[prefix+"samples_only"] = "0"
		if r.Scope == "samples" {
			next.Facts[prefix+"samples_only"] = "1"
		}
	}
	for _, c := range in.Candidates {
		if c.ID == "latency" {
			c.Limit = "需继续拆解耗时，不能推断具体原因。"
		} else {
			r := seen[c.ID]
			if r == nil || r.Matched == 0 {
				continue
			}
			c.Support = []string{"checked_" + c.ID + "_matched"}
			c.Limit = "只表示核查范围内的重合，不能证明因果。"
			for _, ref := range c.Counter {
				next.Facts[ref] = in.Facts[ref]
			}
		}
		next.Candidates = append(next.Candidates, c)
	}
	if len(steps) < limit {
		for _, c := range plan.Candidates {
			if c.ID == "stop" || seen[c.ID] != nil {
				continue
			}
			for _, ref := range c.Support {
				next.Facts[ref] = plan.Facts[ref]
			}
			if c.ID == "business" {
				next.Facts["business_known"] = plan.Facts["business_known"]
			}
			c.ID = "check_" + c.ID
			c.Limit = "继续检查该异常与慢请求的交集。"
			next.Candidates = append(next.Candidates, c)
		}
	}
	next.Candidates = append(next.Candidates, stopCandidate())
	return next
}

func (m *monitor) investigateCause(ctx context.Context, e *incident, row discoveryRow, in, plan rcaInput) (rcaChoice, bool) {
	p := &modelProbe{Route: row.ID, Stop: "plan_unavailable"}
	e.AIProbe = p
	choice, ok := m.rankPhase(ctx, e, plan, e.ID, false)
	if !ok {
		return rcaChoice{}, false
	}
	p.Tool, p.Evidence = choice.Primary, choice.Evidence
	abstain := func(reason string) (rcaChoice, bool) {
		p.Stop = reason
		e.AIStatus, e.AIReason = "skipped", reason
		return rcaChoice{}, false
	}
	if p.Tool == "stop" {
		return abstain("model_stop")
	}
	limit := min(max(m.cfg.aiMaxChecks, 1), maxProbeChecks)
	steps := make([]probeStep, 0, limit)
	tool := p.Tool
	for len(steps) < limit {
		step := probeStep{Tool: tool, Evidence: choice.Evidence, Check: checkProbe(row, tool)}
		steps = append(steps, step)
		p.Check = steps[0].Check
		p.Additional = steps[1:]
		if step.Check == nil {
			return abstain("insufficient_overlap")
		}
		p.Stop = "reassessment_unavailable"
		var next rcaInput
		if limit == 1 {
			next = reassessInput(in, tool, step.Check)
		} else {
			next = followupInput(in, plan, steps, limit)
		}
		e.AIStatus = "fallback"
		previous := e.Usage
		key := "reassess:" + strconv.Itoa(len(steps)) + ":" + e.ID
		choice, ok = m.rankPhase(ctx, e, next, key, false)
		// An admission refusal leaves the last actual request's usage at top level.
		if e.AIAttempts != nil && *e.AIAttempts == len(steps)+1 {
			if len(steps) == 1 {
				p.FirstUsage = previous
			} else {
				p.IntermediateUsage = append(p.IntermediateUsage, previous)
			}
		}
		if !ok {
			return rcaChoice{}, false
		}
		if choice.Primary == "stop" {
			return abstain("model_abstained")
		}
		if name, more := strings.CutPrefix(choice.Primary, "check_"); more {
			tool = name
			continue
		}
		p.Stop = "hypothesis_selected"
		return choice, true
	}
	// No check candidates exist at the cap. Fail closed if this invariant changes.
	return abstain("model_abstained")
}
