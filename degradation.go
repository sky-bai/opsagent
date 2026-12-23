package main

import "context"

// ToolGap 只暴露规范错误码与补查方法，不回显原始错误或未读指标。
type ToolGap struct {
	Tool   string `json:"tool"`
	Reason string `json:"reason"`
	Verify string `json:"verify"`
}

func mayDegrade(code string, retry bool, attempt int) bool {
	switch code {
	case "circuit_open":
		return true
	case "diagnosis_timeout", "dependency_unavailable", "rate_limited":
		// 仍有重试机会时优先走原来的退避调度。
		return !retry || attempt >= maxAttempts
	default:
		return false
	}
}

func gapVerification(name string, reg *Registry) string {
	switch name {
	case "sql":
		return "补查同一时间窗的慢 SQL 数量、指纹和执行耗时，与慢请求的追踪编号对齐。"
	case "db":
		return "补查同一时间窗的连接池占用、上限与获取连接 P95，核对请求等待时间。"
	case "logs":
		return "按服务和时间窗补查脱敏错误日志，核对异常请求的追踪编号。"
	default:
		return "恢复取证后补查同一服务、同一时间窗的" + reg.byName[name].Description + "，再复核排查结论。"
	}
}

// 只对告警路径降级。每次尝试独立收集证据，不拼接上一次尝试的结果。
func diagnoseAlert(ctx context.Context, s Snapshot, attempt int, read Reader) (Report, error) {
	return diagnosePlannedAlert(ctx, s, attempt, read, nil)
}

func diagnosePlannedAlert(ctx context.Context, s Snapshot, attempt int, read Reader, planner *alertPlanner) (Report, error) {
	var decisions []Decision
	var gaps []ToolGap
	unavailable := make(map[string]bool)
	h, err := run(ctx, s.plan(), func(name string) (Observation, error) {
		o, err := observedRead(ctx, read, name)
		if err == nil {
			return o, nil
		}
		if ctx.Err() != nil {
			return Observation{}, ctx.Err()
		}
		code, retry, _ := classify(err)
		if name == s.Entry || !mayDegrade(code, retry, attempt) {
			return Observation{}, err
		}
		gaps = append(gaps, ToolGap{name, code, gapVerification(name, s.registry)})
		unavailable[name] = true
		// 只让调度循环知道已尝试过此工具。占位项没有值和信号，不触发基于指标的规则。
		return Observation{Tool: name, Missing: true}, nil
	}, planner.session(attempt, &decisions))
	if err != nil {
		return Report{}, err
	}
	// 先移除占位项，防止把工具故障写成输入缺失或引用为证据。
	evidence := h[:0]
	for _, o := range h {
		if !unavailable[o.Tool] {
			evidence = append(evidence, o)
		}
	}
	r := report(s, evidence)
	r.Planner = "离线规则"
	r.Decisions = decisions
	if len(decisions) > 0 {
		r.Planner = "本机模型与规则"
		if decisions[0].Fallback != "" {
			r.Planner = "模型回退到规则"
		}
	}
	if len(gaps) > 0 {
		r.Unavailable = gaps
		r.Status = "部分工具不可用，以下线索仅依据已取得的证据，根因尚未确认"
	}
	return r, nil
}
