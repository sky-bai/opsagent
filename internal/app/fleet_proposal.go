package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Services are joined to the answer locally, by a per-report evidence number.
// The model can compose a hypothesis and an independent refutation test.
// Nothing in its response is executed or copied as prose.
type fleetProposal struct {
	Source     string        `json:"source"`
	Gate       string        `json:"gate"`
	Service    string        `json:"service,omitempty"`
	Related    int           `json:"related,omitempty"`
	Prediction string        `json:"prediction,omitempty"`
	Evidence   int           `json:"evidence,omitempty"`
	Signal     string        `json:"signal,omitempty"`
	Count      int           `json:"count,omitempty"`
	Hypothesis string        `json:"hypothesis,omitempty"`
	Check      string        `json:"check,omitempty"`
	Refute     string        `json:"refute,omitempty"`
	Note       string        `json:"note,omitempty"`
	Model      string        `json:"model,omitempty"`
	Fallback   string        `json:"fallback,omitempty"`
	Usage      *cloudUsage   `json:"usage,omitempty"`
	Preview    []chatMessage `json:"preview,omitempty"`
}

type proposalOption struct {
	Hypothesis string `json:"hypothesis"`
	Check      string `json:"check"`
	Refute     string `json:"refute"`
	note       string
}

func proposalOptions(kind string) []proposalOption {
	switch kind {
	case "invalid_input":
		return []proposalOption{
			{"contract_mismatch", "compare_schema", "valid_payloads", "调用方与服务端的参数约定可能不一致。对比字段和版本，用符合约定的输入做对照。"},
			{"batch_input", "group_by_batch", "non_batch_requests", "可能有批次携带异常参数。核对任务批次与失败时间，比较非批次请求。"},
		}
	case "timeout":
		return []proposalOption{
			{"deadline_budget", "compare_deadlines", "within_budget", "超时预算可能不足。核对各层截止时间，检查失败样本是否仍在预算内。"},
			{"downstream_latency", "check_spans", "fast_downstream", "下游可能变慢。对齐失败区间内的调用耗时，检查快速返回时是否也失败。"},
		}
	case "rejected":
		return []proposalOption{{"policy_rejection", "check_policy", "authorized_controls", "可能是预期拒绝。核对策略，用已授权的正常输入做对照。"}}
	case "job_anomaly":
		return []proposalOption{
			{"schedule_gap", "compare_runs", "all_started", "可能漏调度。对比计划与实际启动记录，若全部已启动则检查执行阶段。"},
			{"execution_failure", "inspect_job_results", "all_succeeded", "可能存在任务执行失败。对齐执行结果，核实已启动任务是否全部成功。"},
		}
	case "retry_storm":
		return []proposalOption{{"retry_amplification", "inspect_attempts", "unique_operations", "重试可能放大故障。按独立操作核对尝试次数与退避，排除新增独立操作。"}}
	case "burst", "error_lines":
		return []proposalOption{
			{"repeated_logging", "compare_request_counts", "distinct_failures", "同一失败可能重复打印。核对按请求去重的失败数，排除独立失败同步增长。"},
			{"workload_change", "compare_traffic", "stable_traffic", "可能是流量结构变化。对比调用量、失败比例与稳定流量时段。"},
		}
	}
	return nil
}

type proposalFact struct {
	Related  []int            `json:"related,omitempty"`
	ID       int              `json:"id"`
	Signal   string           `json:"signal"`
	Count    int              `json:"count"`
	Errors   int              `json:"errors"`
	Trend    string           `json:"trend"`
	Options  []proposalOption `json:"options"`
	service  string
	eligible bool
}

// A single report can consume at most one reservation. Do not add overlapping
// trend and pattern counts together. Earlier windows only inform the trend.
func proposalFacts(r fleetReport, auto bool) []proposalFact {
	var facts []proposalFact
	for _, t := range r.Trends {
		if t.Current == nil {
			continue
		}
		add := func(v fleetPattern, trigger bool) {
			signal, n := v.Kind, v.Count
			options := proposalOptions(signal)
			if signal == "job_anomaly" {
				options = slices.DeleteFunc(options, func(o proposalOption) bool {
					return o.Hypothesis == "schedule_gap" && v.Missed == 0 || o.Hypothesis == "execution_failure" && v.Failed == 0
				})
			}
			if n == 0 || len(options) == 0 || auto && !trigger {
				return
			}
			facts = append(facts, proposalFact{Signal: signal, Count: n, Errors: t.Latest, Trend: t.Kind, Options: options, service: t.Service, eligible: trigger})
		}
		specific := false
		for _, v := range r.Patterns {
			if v.Service != t.Service || v.Window != len(r.Coverage) || v.Count <= 0 || v.Kind == "unclassified" {
				continue
			}
			strong := v.Kind == "job_anomaly" || v.Kind == "retry_storm" || v.Kind == "burst" || v.Count >= 5
			add(v, strong)
			specific = specific || strong
		}
		if !specific {
			add(fleetPattern{Kind: "error_lines", Count: t.Latest}, t.Kind == "spike" || t.Kind == "sustained" || t.Latest >= 20)
		}
	}
	priority := func(f proposalFact) int {
		if !f.eligible {
			return 0
		}
		switch f.Signal {
		case "job_anomaly", "retry_storm":
			return 3
		case "burst", "error_lines":
			return 1
		}
		return 2
	}
	slices.SortFunc(facts, func(a, b proposalFact) int {
		return cmp.Or(cmp.Compare(priority(b), priority(a)), cmp.Compare(b.Count, a.Count), strings.Compare(a.service, b.service), strings.Compare(a.Signal, b.Signal))
	})
	facts = facts[:min(len(facts), 8)]
	for i := range facts {
		facts[i].ID = i + 1
		for j := range facts {
			if i != j && facts[i].service == facts[j].service {
				facts[i].Related = append(facts[i].Related, j+1)
			}
		}
	}
	return facts
}

func (p *fleetProposal) apply(f proposalFact, o proposalOption) {
	p.Service, p.Evidence, p.Signal, p.Count = f.service, f.ID, f.Signal, f.Count
	p.Hypothesis, p.Check, p.Refute, p.Note = o.Hypothesis, o.Check, o.Refute, o.note
}

// A linked hypothesis predicts a relationship to test, never a measured
// intersection. Only the same service and same window may supply both facts.
func (p *fleetProposal) predict(facts []proposalFact, id int, prediction string) {
	p.Related, p.Prediction = id, prediction
	if id > 0 {
		second := facts[id-1]
		p.Note += fmt.Sprintf(" 同窗另见 %s（%d）。", second.Signal, second.Count)
		if prediction == "coincident" {
			p.Note += "假设两种信号集中在相同操作。按操作和时间核对交集，若分离则否定关联。"
		} else {
			p.Note += "假设两类信号来自不同操作。分组复核，若稳定重合则否定独立假设。"
		}
	} else if prediction == "persists" {
		p.Note += "预测相同负载下下一窗仍有该信号。若完整观测中消失则重审。"
	} else {
		p.Note += "预测该信号随当前窗口结束。若下一完整窗口仍出现则重审。"
	}
}

func proposalMessages(facts []proposalFact) []chatMessage {
	b, _ := json.Marshal(facts)
	return []chatMessage{
		{Role: "system", Content: `你是只读排障助手。输入为末窗匿名证据。count 是该类观测数，errors 是错误行数，trend 是跨窗趋势。不可将行数当请求数，不可把未提供的任务或重试信息当作事实。综合证据选择最值得验证的业务假设、下一步核查与反证。只输出一个 JSON 对象，evidence 是对应 id 的整数，hypothesis、check、refute 三个字符串必须来自该条证据同一 options 元素。另生成 related 和 prediction 两个字段构造可证伪预测。若联立同一服务的第二条证据，related 必须取自该条的 related 数组，prediction 为 coincident（预测操作重合）或 independent（预测操作分离）。没有第二条或不联立时 related 为 0，prediction 为 persists（持续）或 transient（短暂）。不可把同窗当作已重合。禁止添加其他字段、解释、代码或断言根因。证据不足可只输出 {"evidence":0}。`},
		{Role: "user", Content: string(b)},
	}
}

func proposeFleet(ctx context.Context, r fleetReport, in fleetInputs, mode string, query fleetQuery, now time.Time) (*fleetProposal, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	facts := proposalFacts(r, in.auto)
	p := &fleetProposal{Source: "rules", Gate: "no_signal"}
	if len(facts) == 0 {
		if in.auto {
			p.Gate = "below_threshold"
		}
		return p, nil
	}
	p.apply(facts[0], facts[0].Options[0])
	p.Gate = "offline"
	if mode == "off" {
		return p, nil
	}
	messages := proposalMessages(facts)
	if mode == "preview" {
		p.Gate = "preview"
		p.Preview = messages
		return p, nil
	}
	p.Gate = "manual"
	if in.auto {
		var gate string
		var err error
		if in.adaptive {
			gate, err = reserveFleetReviewSlot(in.state, r.End, now, adaptiveFleetCadence(r, facts))
		} else {
			gate, err = reserveFleetReview(in.state, r.End, now)
		}
		if err != nil {
			return nil, err
		}
		p.Gate = gate
		if gate != "reserved" {
			return p, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.Model = fleetCloudModel
	answer, usage, failure := query(ctx, messages)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.Usage = usage
	if failure != "" {
		p.Fallback = failure
		return p, nil
	}
	var result struct {
		Related    *int    `json:"related"`
		Prediction *string `json:"prediction"`
		Evidence   *int    `json:"evidence"`
		Hypothesis *string `json:"hypothesis"`
		Check      *string `json:"check"`
		Refute     *string `json:"refute"`
	}
	p.Fallback = "invalid"
	if len(answer) > 4096 || decodePolicy([]byte(answer), &result) != nil || result.Evidence == nil {
		return p, nil
	}
	id := *result.Evidence
	if id == 0 && result.Related == nil && result.Prediction == nil && result.Hypothesis == nil && result.Check == nil && result.Refute == nil {
		return &fleetProposal{Source: "model", Gate: p.Gate, Model: p.Model, Usage: usage, Hypothesis: "stop", Note: "模型建议停止，仍需人工核对证据缺口。"}, nil
	}
	if id < 1 || id > len(facts) || result.Hypothesis == nil || result.Check == nil || result.Refute == nil {
		return p, nil
	}
	f := facts[id-1]
	if result.Related == nil || result.Prediction == nil {
		return p, nil
	}
	related, prediction := *result.Related, *result.Prediction
	if related == 0 {
		if prediction != "persists" && prediction != "transient" {
			return p, nil
		}
	} else if !slices.Contains(f.Related, related) || prediction != "coincident" && prediction != "independent" {
		return p, nil
	}
	for _, o := range f.Options {
		if *result.Hypothesis == o.Hypothesis && *result.Check == o.Check && *result.Refute == o.Refute {
			p.apply(f, o)
			p.predict(facts, related, prediction)
			p.Source, p.Fallback = "model", ""
			break
		}
	}
	return p, nil
}

func (r fleetReport) writeBusinessAnalysis(b *strings.Builder) {
	for _, v := range r.Patterns {
		v.writeText(b)
	}
	for _, v := range r.Trends {
		v.writeText(b)
	}
	if p := r.Proposal; p != nil {
		fmt.Fprintf(b, "\n业务假设 [%s / %s] %s %s %s，观测数 %d。%s\n", p.Source, p.Gate, p.Service, p.Signal, p.Hypothesis, p.Count, p.Note)
		if p.Fallback != "" {
			fmt.Fprintf(b, "回退原因 %s\n", p.Fallback)
		}
		for _, v := range p.Preview {
			fmt.Fprintln(b, v.Content)
		}
	}
}
