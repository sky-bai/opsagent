package app

import (
	"cmp"
	"slices"
	"strings"
)

type incidentGrade struct {
	Service string `json:"service"`
	Level   string `json:"level"`
	Reason  string `json:"reason"`
	Summary string `json:"summary"`
}

// Earlier entries have precedence within a service. The templates are fixed:
// no collector output, evidence keys or external model text can enter them.
var incidentReasons = []struct{ level, reason, summary string }{
	{"urgent", "latency_burst", "短时间内请求集中变慢，优先检查依赖耗时。"},
	{"urgent", "system_fault", "业务码匹配系统异常规则，优先核查异常分支和依赖状态。"},
	{"urgent", "transport_failed", "已匹配的调用出现传输失败，优先核查上下游连接与超时。"},
	{"urgent", "device_failed", "设备回执明确失败，核对指令执行结果及重试记录。"},
	{"urgent", "job_failed", "任务尝试明确失败，核对执行步骤和后续重试。"},
	{"urgent", "explicit_timeout", "存在明确的超时事件，核对截止时间和后续结果。"},
	{"urgent", "critical_log", "出现严重错误记录，优先核查进程和依赖状态。"},
	{"review", "result_failure", "关联结果含业务失败或非零返回码，核对结果归属和业务约定。"},
	{"review", "conflict", "执行记录存在冲突，先核对尝试编号和事件顺序。"},
	{"review", "overdue", "已过截止时间且尚无确认结果，继续核对后续窗口。"},
	{"review", "orphan", "执行记录缺少起点，核对上一个窗口及采集完整性。"},
	{"review", "rpc_unresolved", "调用关联证据不足，核对方法、回复唯一性和时间覆盖。"},
	{"review", "code_unknown", "业务结果未能分类，核对传输状态、方法和返回码映射。"},
	{"review", "incomplete_sample", "错误样本覆盖不完整，补查缺失记录及级别标注。"},
	{"review", "unverified_errors", "错误行缺少对应业务结果，核对请求和下游响应。"},
	{"review", "cancelled", "执行被取消，核查取消来源和业务影响。"},
	{"review", "late", "执行结果迟到，核查截止时间及重复执行风险。"},
	{"info", "parameter", "存在参数错误，核对调用方输入和接口约束。"},
	{"info", "rejection", "存在规则已识别的业务拒绝，核对是否符合预期。"},
	{"info", "pending", "执行结果待确认，继续观察后续回执或任务状态。"},
	{"info", "success", "已核实的样本执行成功，继续观察其他证据。"},
}

// gradeIncidents prioritizes local review only. It does not feed the notice
// planner, mark incidents recovered, or authorize a downstream action.
func (r fleetReport) gradeIncidents(items []terminalReport, carried []terminalCarry) []incidentGrade {
	type signals struct {
		rpc        *terminalReport
		lifecycles []terminalReport
	}
	byService := map[string]*signals{}
	for _, s := range r.Services {
		byService[s.Service] = &signals{}
	}
	for i := range items {
		t := &items[i]
		if v := byService[t.Service]; v != nil {
			if t.Scope == "rpc" {
				v.rpc = t
			} else if t.Lifecycle != nil {
				v.lifecycles = append(v.lifecycles, *t)
			}
		}
	}
	for i := range carried {
		t := &carried[i]
		if v := byService[t.Service]; v != nil {
			v.lifecycles = append(v.lifecycles, terminalReport{Scope: t.Scope, Lifecycle: &t.Lifecycle})
		}
	}
	var out []incidentGrade
	for _, s := range r.Services {
		v := byService[s.Service]
		reasons := map[string]bool{"latency_burst": r.burstNotice(s.Service) != ""}
		var current *fleetWindow
		if n := len(s.Windows); n > 0 {
			current = s.Windows[n-1]
		}
		if t := v.rpc; t != nil {
			rpcReasons(reasons, current, t)
		} else if current != nil && current.Errors > 0 {
			// Device or job observations do not account for RPC error lines.
			reasons["unverified_errors"] = true
		}
		if d := r.checkFor(s.Service); d != nil {
			if d.critical {
				reasons["critical_log"] = true
			}
			if d.Reason == "business_nonzero" || d.Results != nil && d.Results.Failure > 0 {
				reasons["result_failure"] = true
			}
			if d.Results != nil && d.Results.TransportFailed > 0 {
				reasons["transport_failed"] = true
			}
		}
		// Evaluate each cohort independently. A previous attempt may also have a
		// receipt in the final window, so summing the cohorts would double-count.
		for _, t := range v.lifecycles {
			lifecycleReasons(reasons, t.Scope, *t.Lifecycle)
		}
		for _, rule := range incidentReasons {
			if reasons[rule.reason] {
				out = append(out, incidentGrade{Service: s.Service, Level: rule.level, Reason: rule.reason, Summary: rule.summary})
				break
			}
		}
	}
	priority := map[string]int{"urgent": 0, "review": 1, "info": 2}
	slices.SortFunc(out, func(a, b incidentGrade) int {
		return cmp.Or(cmp.Compare(priority[a.Level], priority[b.Level]), strings.Compare(a.Service, b.Service))
	})
	return out
}

func rpcReasons(reasons map[string]bool, current *fleetWindow, t *terminalReport) {
	if c := t.Codes; c != nil {
		reasons["system_fault"] = c.Fault > 0
		reasons["transport_failed"] = c.TransportFailed > 0
		reasons["code_unknown"] = c.Unknown+c.MissingCode+c.MissingMethod+c.TransportUnknown > 0
		reasons["parameter"] = c.Parameter > 0
		reasons["rejection"] = c.Rejection > 0
		reasons["success"] = c.Success > 0
	}
	a := t.RPC
	reasons["rpc_unresolved"] = a == nil || a.Groups == 0 || a.Matched != a.Groups ||
		a.TimeOnly+a.Missing+a.Ambiguous+a.MethodMismatch+a.TimeMismatch > 0
	if a != nil && (t.Codes == nil || t.Codes.Total != a.Matched) {
		reasons["code_unknown"] = true
	}
	sample := t.Sample
	reasons["incomplete_sample"] = current == nil || current.Labeled != current.Lines ||
		sample == nil || sample.WindowErrors != current.Errors || sample.ErrorRows != current.Errors
}

func lifecycleReasons(reasons map[string]bool, scope string, a terminalLifecycle) {
	if a.Failure > 0 {
		if scope == "device" {
			reasons["device_failed"] = true
		} else {
			reasons["job_failed"] = true
		}
	}
	if a.TimedOut > 0 {
		reasons["explicit_timeout"] = true
	}
	if a.Conflict > 0 {
		reasons["conflict"] = true
	}
	if a.Overdue > 0 {
		reasons["overdue"] = true
	}
	if a.Orphan > 0 {
		reasons["orphan"] = true
	}
	if a.Cancelled > 0 {
		reasons["cancelled"] = true
	}
	if a.Late > 0 {
		reasons["late"] = true
	}
	if a.Pending > 0 {
		reasons["pending"] = true
	}
	if a.Success > 0 {
		reasons["success"] = true
	}
}
