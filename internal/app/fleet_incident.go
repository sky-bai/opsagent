package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Each possible model decision is bound to a local observation and a fixed
// verification step. No free-form completion is rendered or executed.
type incidentOption struct {
	Hypothesis string `json:"hypothesis"`
	Check      string `json:"check"`
}
type fleetIncidentReview struct {
	Grades   []incidentGrade `json:"grades"`
	Focus    string          `json:"focus,omitempty"`
	Source   string          `json:"source"`
	Choice   *incidentOption `json:"choice,omitempty"`
	Summary  string          `json:"summary,omitempty"`
	Preview  json.RawMessage `json:"preview,omitempty"`
	Fallback string          `json:"fallback,omitempty"`
	Requests int             `json:"request_attempts"`
	Usage    *cloudUsage     `json:"usage,omitempty"`
}
type incidentSignal struct {
	Scope     string               `json:"scope"`
	Previous  bool                 `json:"previous_attempts,omitempty"`
	Sample    *terminalSample      `json:"sample,omitempty"`
	RPC       *terminalRPCSummary  `json:"rpc,omitempty"`
	Codes     *terminalCodeSummary `json:"codes,omitempty"`
	Lifecycle *terminalLifecycle   `json:"lifecycle,omitempty"`
}
type incidentPrompt struct {
	MatchedConstants int              `json:"service_revision_constants,omitempty"`
	CandidateSites   int              `json:"service_candidate_sites,omitempty"`
	Signal           string           `json:"signal"`
	Observations     []incidentSignal `json:"observations"`
	Options          []incidentOption `json:"options"`
}

var incidentAdvice = map[string]string{
	"handler_error":    "业务处理分支可能返回异常码。核对对应分支、发布版本和对照请求。",
	"dependency_error": "可能存在下游异常。核对同请求依赖耗时、错误和重试，排除本地处理失败。",
	"transport_error":  "传输链路可能异常。对齐两端的连接和超时记录。",
	"execution_error":  "执行步骤可能失败。核对失败回执、尝试顺序和后续重试。",
	"deadline":         "执行可能超过截止时间。对比排队、处理和回执耗时。",
	"delayed_receipt":  "回执可能延后。核对下一窗和接收端时钟，暂不判失败。",
	"ambiguous_call":   "可能存在并发调用或重复回复。补齐方法和调用跨度后重新配对。",
	"missing_context":  "证据可能不完整。先核对采集覆盖、关联键和窗口边界。",
	"mapping_gap":      "结果口径可能不一致。核对该方法当前版本的返回码约定。",
	"insufficient":     "暂时无法确认根因。采集独立的对照样本后再判断。",
}

func optionsForIncident(reason string) []incidentOption {
	var opts []incidentOption
	add := func(h, c string) { opts = append(opts, incidentOption{h, c}) }
	switch reason {
	case "system_fault":
		add("handler_error", "compare_return_paths")
		add("dependency_error", "inspect_dependency")
	case "transport_failed":
		add("transport_error", "compare_endpoints")
	case "device_failed", "job_failed":
		add("execution_error", "inspect_attempt")
	case "explicit_timeout", "overdue", "late":
		add("deadline", "compare_latency")
		add("delayed_receipt", "inspect_next_window")
	case "rpc_unresolved", "conflict":
		add("ambiguous_call", "inspect_spans")
		add("missing_context", "verify_coverage")
	case "code_unknown":
		add("mapping_gap", "verify_contract")
	default:
		add("missing_context", "verify_coverage")
	}
	return append(opts, incidentOption{"insufficient", "collect_control"})
}

func (r fleetReport) reviewIncident(ctx context.Context, mode string, items []terminalReport, carry []terminalCarry, query fleetQuery) *fleetIncidentReview {
	items = separateCohorts(items, carry)
	v := &fleetIncidentReview{Grades: r.gradeIncidents(items, carry), Source: "rules"}
	// Only services with explicit business evidence qualify for paid analysis.
	// Service names, source aliases, method IDs and timestamps stay local.
	for _, g := range v.Grades {
		if g.Level == "info" {
			continue
		}
		if g.Reason == "latency_burst" {
			v.Focus = g.Service
			v.Choice = &incidentOption{"downstream_latency", "compare_latency"}
			v.Summary = "可能存在下游延迟，核对各层耗时和超时设置。"
			if finding := r.Burst.databaseFinding(); finding != "" {
				v.Choice = &incidentOption{"database_latency", "compare_request_traces"}
				v.Summary = finding + "。尚不能确认其为接口延迟的根因。"
			} else if name := r.Burst.databaseCandidate(); name != "" {
				v.Choice = &incidentOption{"database_latency", "inspect_database_waits"}
				v.Summary = name + " 同期有慢查询，未确认具体原因。"
			}
			return v
		}
		p := incidentPrompt{Signal: g.Reason, Options: optionsForIncident(g.Reason)}
		for _, x := range items {
			if x.Service == g.Service && (x.RPC != nil || x.Lifecycle != nil && x.Lifecycle.Attempts > 0) {
				p.Observations = append(p.Observations, incidentSignal{Scope: x.Scope, Sample: x.Sample, RPC: x.RPC, Codes: x.Codes, Lifecycle: x.Lifecycle})
			}
		}
		for _, x := range carry {
			if x.Service == g.Service && x.Lifecycle.Attempts > 0 {
				life := x.Lifecycle
				p.Observations = append(p.Observations, incidentSignal{Scope: x.Scope, Previous: true, Lifecycle: &life})
			}
		}
		if len(p.Observations) == 0 {
			continue
		}
		// Separate, same-service code evidence. A candidate return site
		// is not proof that this invocation traversed that branch.
		for _, b := range r.Business {
			if b.Service == g.Service {
				for _, l := range b.Locations {
					if l.Status == "revision_matched" {
						p.MatchedConstants++
					}
				}
			}
		}
		for _, site := range r.Sites {
			if site.Service == g.Service && site.Status == "candidate" && site.Line > 0 {
				p.CandidateSites++
			}
		}
		v.Focus = g.Service
		v.Choice = &p.Options[0]
		v.Summary = incidentAdvice[v.Choice.Hypothesis]
		if mode == "rules" {
			return v
		}
		raw, _ := json.Marshal(p)
		if mode == "preview" {
			v.Preview = raw
			return v
		}
		if mode != "ollama-cloud" || ctx.Err() != nil {
			return v
		}
		codeCaveat := ""
		if p.MatchedConstants+p.CandidateSites > 0 {
			codeCaveat = " Service-level code counts are independent hints. Never infer the executed path from them."
		}
		messages := []chatMessage{
			{Role: "system", Content: "Select the most informative falsifiable hypothesis and next check for these observations. Return exactly one complete object from options as JSON, with only hypothesis and check. A system fault code does not prove a cause. Previous attempts are shown separately. Do not infer causality from timing. A timing-only match, acceptance or pending receipt does not prove failure. Prefer insufficient if unsupported." + codeCaveat},
			{Role: "user", Content: string(raw)},
		}
		reply, usage, reason := query(ctx, messages)
		v.Usage = usage
		v.Requests = 1
		if reason != "" {
			if reason == "auth" && !validRankKey(os.Getenv(ollamaCloud.keyEnv)) {
				v.Requests = 0
			}
			v.Fallback = reason
			return v
		}
		var chosen incidentOption
		if len(reply) <= 1024 && decodePolicy([]byte(reply), &chosen) == nil {
			for _, option := range p.Options {
				if chosen == option {
					v.Source = "model"
					v.Choice = &chosen
					v.Summary = incidentAdvice[chosen.Hypothesis]
					return v
				}
			}
		}
		v.Fallback = "invalid"
		return v
	}
	return v
}

func (r fleetReport) writeIncident(b *strings.Builder) {
	if c := r.Collection; c != nil {
		fmt.Fprintf(b, "自动补查 %s · 调用 %d 次，返回 %d/%d，跳过 %d。\n", c.Status, c.Calls, c.Returned, c.Requested, c.Skipped)
	}
	if len(r.Carry) > 0 {
		b.WriteString("跨窗跟踪（与末窗可能重叠，不相加）\n")
		for _, c := range r.Carry {
			writeTerminalReports(b, []terminalReport{{Service: c.Service, Scope: c.Scope, Lifecycle: &c.Lifecycle}})
		}
	}
	if v := r.Incident; v != nil {
		for _, g := range v.Grades {
			fmt.Fprintf(b, "[%s] %s · %s\n", g.Level, g.Service, g.Summary)
		}
		if v.Choice != nil {
			fmt.Fprintf(b, "待验证假设 %s [%s] · %s\n", v.Focus, v.Source, v.Summary)
		}
		if v.Fallback != "" {
			fmt.Fprintf(b, "模型回退 %s\n", v.Fallback)
		}
		if len(v.Preview) > 0 {
			fmt.Fprintf(b, "脱敏预览 %s\n", v.Preview)
		}
	}
}
