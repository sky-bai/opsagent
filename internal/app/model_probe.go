package app

import (
	"context"
	"strconv"
)

// A nil joint means not measured, never a zero intersection.
type httpJoint struct{ ThresholdMS, Slow, Failed int }

func (h *discoveryHistogram) mergeHTTP(delta *discoveryHistogram) {
	if h.Requests == delta.Requests {
		h.HTTPJoint = delta.HTTPJoint
		return
	}
	a, b := h.HTTPJoint, delta.HTTPJoint
	if a == nil || b == nil || a.ThresholdMS != b.ThresholdMS {
		h.HTTPJoint = nil
		return
	}
	a.Slow += b.Slow
	a.Failed += b.Failed
}

type modelProbe struct {
	Route      string       `json:"route_id"`
	Tool       string       `json:"tool,omitempty"`
	Evidence   string       `json:"evidence,omitempty"`
	Check      *probeResult `json:"check,omitempty"`
	Stop       string       `json:"stop_reason"`
	FirstUsage *cloudUsage  `json:"first_usage,omitempty"`
}

type probeResult struct {
	Scope     string `json:"scope"`
	Threshold int    `json:"threshold_ms"`
	Slow      int    `json:"slow"`
	Matched   int    `json:"matched"`
	Unknown   int    `json:"unknown"`
}

const probePrompt = `你是只读排障规划员。选择最有价值的一个本地工具，核对哪种异常与慢请求发生在同一请求。没有合适工具则选 stop。当前只能看到汇总，不能认定根因。` + discoveryRankPrompt
const reassessPrompt = `你已执行一次核查。checked_ 前缀表示已核查的方向。checked_slow 是慢请求数，checked_matched 是其中同时出现该异常的条数，checked_unknown 是其中未知数。checked_samples_only 为 1 时仅为有限样本，不能推断整窗。根据结果重新选择排查方向，可改判。latency 表示需继续拆解慢请求。证据不足时选 stop。` + discoveryRankPrompt

func stopCandidate() hypothesis {
	return hypothesis{ID: "stop", Question: "证据不足，停止推断？", Support: []string{"requests"}}
}

// The planner sees marginal counts only. Never include joint results,
// per-request values, route identifiers or case narratives in this phase.
func probeOptions(row discoveryRow, in rcaInput) rcaInput {
	p := rcaInput{Entry: "probe", Facts: map[string]string{}}
	if in.Facts["p95_ms"] == "" || row.Policy == nil || row.Policy.overlapThreshold() <= 0 {
		return p
	}
	for _, name := range []string{"requests", "p95_ms", "baseline_ms", "business_known"} {
		if v, ok := in.Facts[name]; ok {
			p.Facts[name] = v
		}
	}
	for _, c := range in.Candidates {
		switch c.ID {
		case "http":
			if row.httpOverlap == nil {
				continue
			}
		case "business":
			if row.Overlap == nil {
				continue
			}
		case "application", "mysql", "redis", "rabbitmq":
			if len(row.RCA.Application) != len(row.RCA.Samples) {
				continue
			}
		default:
			continue
		}
		for _, ref := range c.Support {
			p.Facts[ref] = in.Facts[ref]
		}
		p.Candidates = append(p.Candidates, hypothesis{ID: c.ID, Support: c.Support, Question: c.Question, Limit: "只核对与慢请求的交集。"})
	}
	p.Candidates = append(p.Candidates, stopCandidate())
	return p
}

// No new network read. Both window counts and sampled observations were
// derived from the same route and window, before calling the model.
func checkProbe(row discoveryRow, kind string) *probeResult {
	r := &probeResult{Scope: "window", Threshold: row.Policy.overlapThreshold()}
	switch kind {
	case "http":
		h := row.httpOverlap
		if h == nil || h.ThresholdMS != r.Threshold {
			return nil
		}
		r.Slow, r.Matched = h.Slow, h.Failed
	case "business":
		o := row.Overlap
		if o == nil || o.ThresholdMS != r.Threshold {
			return nil
		}
		r.Slow, r.Matched, r.Unknown = o.Slow, o.SlowFailed, o.SlowUnknown
	case "application", "mysql", "redis", "rabbitmq":
		r.Scope = "samples"
		if len(row.RCA.Application) != len(row.RCA.Samples) {
			return nil
		}
		for i, s := range row.RCA.Samples {
			if s.DurationMS < r.Threshold {
				continue
			}
			r.Slow++
			l := row.RCA.Application[i]
			if l.State != "matched" {
				r.Unknown++
				continue
			}
			if kind == "application" {
				if l.Errors > 0 {
					r.Matched++
				}
				continue
			}
			if l.Dependencies == nil {
				r.Unknown++
				continue
			}
			op := l.Dependencies.ByKind[kind]
			if op == nil || op.MaxMS == nil && op.MaxWaitMS == nil {
				r.Unknown++
				continue
			}
			if op.MaxMS != nil && *op.MaxMS >= dependencySlowMS || op.MaxWaitMS != nil && *op.MaxWaitMS >= dependencySlowMS {
				r.Matched++
			}
		}
	default:
		return nil
	}
	if r.Slow <= 0 || r.Slow > row.Requests || r.Matched < 0 || r.Unknown < 0 || r.Matched > r.Slow || r.Unknown >= r.Slow || r.Matched > r.Slow-r.Unknown {
		return nil
	}
	return r
}

func reassessInput(in rcaInput, kind string, r *probeResult) rcaInput {
	next := rcaInput{Entry: "reassess", Facts: map[string]string{
		"requests": in.Facts["requests"], "p95_ms": in.Facts["p95_ms"],
	}}
	if v, ok := in.Facts["baseline_ms"]; ok {
		next.Facts["baseline_ms"] = v
	}
	next.Facts["checked_"+kind] = "1"
	next.Facts["checked_slow"] = strconv.Itoa(r.Slow)
	next.Facts["checked_matched"] = strconv.Itoa(r.Matched)
	next.Facts["checked_unknown"] = strconv.Itoa(r.Unknown)
	next.Facts["checked_threshold_ms"] = strconv.Itoa(r.Threshold)
	next.Facts["checked_samples_only"] = "0"
	if r.Scope == "samples" {
		next.Facts["checked_samples_only"] = "1"
	}
	for _, c := range in.Candidates {
		switch c.ID {
		case "latency":
			c.Limit = "需继续拆解慢请求，不能推断具体原因。"
		case kind:
			// A negative or inconclusive check cannot support a positive
			// attribution. Do not promote any untested alternative either.
			if r.Matched == 0 {
				continue
			}
			for _, ref := range c.Counter {
				next.Facts[ref] = in.Facts[ref]
			}
			c.Support = []string{"checked_matched"}
			c.Limit = "仅表示已核查范围内的重合，不能证明因果。"
		default:
			continue
		}
		next.Candidates = append(next.Candidates, c)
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
	p.Check = checkProbe(row, p.Tool)
	if p.Check == nil {
		return abstain("insufficient_overlap")
	}
	p.Stop = "reassessment_unavailable"
	follow := reassessInput(in, p.Tool, p.Check)
	e.AIStatus = "fallback"
	first := e.Usage
	choice, ok = m.rankPhase(ctx, e, follow, "reassess:"+e.ID, false)
	if e.AIAttempts != nil && *e.AIAttempts == 2 {
		p.FirstUsage = first
	}
	if !ok {
		return rcaChoice{}, false
	}
	if choice.Primary == "stop" {
		return abstain("model_abstained")
	}
	p.Stop = "hypothesis_selected"
	return choice, true
}
