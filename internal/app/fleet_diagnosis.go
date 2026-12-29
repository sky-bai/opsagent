package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// The model may prioritize two checks. It never supplies display text,
// service names, evidence, root causes or executable instructions.
type fleetCheck struct {
	ID       string   `json:"id"`
	Services []string `json:"services"`
	Action   string   `json:"action"`
}

type fleetDiagnosis struct {
	PriorOverlap []int         `json:"prior_overlap"`
	Summary      string        `json:"summary"`
	Checks       []fleetCheck  `json:"checks"`
	Source       string        `json:"source"`
	Model        string        `json:"model,omitempty"`
	Fallback     string        `json:"fallback,omitempty"`
	Usage        *cloudUsage   `json:"usage,omitempty"`
	Preview      []chatMessage `json:"preview,omitempty"`
}

// Count the intersection with each earlier window separately. Combining
// memberships across time could suggest that unrelated services failed together.
func (r fleetReport) priorOverlap() []int {
	last := len(r.Coverage) - 1
	counts := make([]int, last)
	for _, s := range r.Services {
		if s.latestErrors() == 0 {
			continue
		}
		for i, w := range s.Windows[:last] {
			if w != nil && w.Errors > 0 {
				counts[i]++
			}
		}
	}
	return counts
}

func (r fleetReport) localDiagnosis() fleetDiagnosis {
	n := len(r.Coverage)
	latest := r.Coverage[n-1]
	d := fleetDiagnosis{Source: "rules", PriorOverlap: r.priorOverlap(), Summary: fmt.Sprintf("第 %d 窗共 %d 个服务，%d 个观测到错误，%d 个缺少完整非空观测。", n, len(r.Services), latest.WithErrors, len(r.Services)-latest.Full)}
	add := func(id string, services []string, action string) {
		d.Checks = append(d.Checks, fleetCheck{id, services, action})
	}
	for _, g := range r.Correlations {
		if g.Window != n {
			continue
		}
		d.Summary += fmt.Sprintf("报错服务中有 %d 个从完整无错窗转为完整有错窗。同窗报错不能证明共同根因。", len(g.Started))
		for i, count := range d.PriorOverlap {
			if count >= 2 {
				d.Summary += fmt.Sprintf("第 %d 窗和末窗有 %d 个相同服务报错。", i+1, count)
			}
		}
		if len(g.Started) >= 2 {
			add("compare_changes", g.Started, "对齐变更时间和首次错误时间，若变更晚于错误，排除该次变更。")
		}
		add("compare_traces", g.Services, "抽取同窗失败请求，对照调用链、共享依赖和成功样本。若链路无交集，分开排查。")
	}
	if len(r.Ranking) > 0 && r.Ranking[0].Actionable > 0 {
		q := r.Ranking[0]
		d.Summary += fmt.Sprintf("优先核查 %s，样本 %d 条中 %d 条失败待核实。", q.Service, q.Sampled, q.Actionable)
		add("inspect_service", []string{q.Service}, "对照业务码含义和追踪完整性，先区分业务拒绝与异常。")
	} else if latest.WithErrors > 0 {
		p := r.Priorities[0]
		d.Summary += fmt.Sprintf("优先核查 %s，末窗 %d 行错误，连续 %d 窗观测到错误。", p.Service, p.LatestErrors, p.Streak)
		add("inspect_service", []string{p.Service}, "按请求去重，对照失败与成功请求的业务结果和耗时，核实影响范围。")
	}
	var gaps []string
	for _, s := range r.Services {
		w := s.Windows[n-1]
		if w == nil || w.Lines == 0 || w.Labeled < w.Lines || s.State == "volume_drop" {
			gaps = append(gaps, s.Service)
		}
	}
	if len(gaps) > 0 {
		add("verify_coverage", gaps, "核对上游流量、采集延迟和级别映射，防止把观测缺口当成恢复。")
	}
	if len(d.Checks) == 0 {
		add("check_baseline", []string{}, "末窗未见错误日志，继续对照业务成功率及延迟基线，不能据此确认恢复。")
	}
	return d
}

// Only bounded aggregate counts and fixed vocabulary cross the boundary.
// Build an independent projection so new report fields cannot leak by default.
func (r fleetReport) reviewMessages() []chatMessage {
	type option struct {
		ID    string `json:"id"`
		Count int    `json:"services"`
	}
	var options []option
	for _, c := range r.Diagnosis.Checks {
		options = append(options, option{c.ID, len(c.Services)})
	}
	counts := map[string]int{}
	for _, k := range fleetOrder {
		counts[k] = r.Counts[k]
	}
	p := r.Priorities[0]
	raw, _ := json.Marshal(struct {
		Total    int             `json:"service_count"`
		Coverage []fleetCoverage `json:"coverage"`
		States   map[string]int  `json:"latest_states"`
		Streak   int             `json:"leading_error_streak"`
		Overlap  []int           `json:"prior_overlap"`
		Options  []option        `json:"options"`
	}{len(r.Services), r.Coverage, counts, p.Streak, r.Diagnosis.PriorOverlap, options})
	return []chatMessage{
		{Role: "system", Content: `为多服务排障选择两个不同的核查方向。coverage 从旧到新，各值是服务数，发生错误与缺少完整标级可重叠。prior_overlap 是每个历史窗与末窗均有错误的相同服务数，缺窗不算证据。leading_error_streak 是优先服务末尾连续有错窗数。options.services 是各方向涉及的服务数。compare_changes 核对多个服务同窗从无错转为有错前的变更，compare_traces 检查同窗错误有无共享依赖，inspect_service 核对优先服务实际失败请求，verify_coverage 排查缺窗、标级或日志量骤降。选择最有区分度的第一步和一个补充核查。仅从 options 选择，不能据共现推断因果。只返回 {"first":"候选id","second":"另一候选id"}。`},
		{Role: "user", Content: string(raw)},
	}
}

type fleetQuery func(context.Context, []chatMessage) (string, *cloudUsage, string)

func (r *fleetReport) diagnose(ctx context.Context, mode string, query fleetQuery) error {
	r.Correlations = correlateFleet(*r)
	r.Priorities = prioritizeFleet(*r)
	r.Ranking = nil
	r.rankInvestigations()
	r.Diagnosis = r.localDiagnosis()
	d := &r.Diagnosis
	if mode != "preview" && mode != "ollama-cloud" {
		return nil
	}
	if len(d.Checks) < 2 {
		d.Fallback = "single_check"
		return nil
	}
	d.Model = fleetCloudModel
	messages := r.reviewMessages()
	if mode == "preview" {
		d.Preview = messages
		return nil
	}
	answer, usage, failure := query(ctx, messages)
	if err := ctx.Err(); err != nil {
		return err
	}
	d.Usage = usage
	if failure != "" {
		d.Fallback = failure
		return nil
	}
	var selection struct {
		First  string `json:"first"`
		Second string `json:"second"`
	}
	d.Fallback = "invalid"
	if decodePolicy([]byte(answer), &selection) != nil || selection.First == selection.Second {
		return nil
	}
	var ordered []fleetCheck
	for _, id := range []string{selection.First, selection.Second} {
		for _, c := range d.Checks {
			if c.ID == id {
				ordered = append(ordered, c)
			}
		}
	}
	if len(ordered) != 2 {
		return nil
	}
	for _, c := range d.Checks {
		if c.ID != selection.First && c.ID != selection.Second {
			ordered = append(ordered, c)
		}
	}
	d.Checks, d.Source, d.Fallback = ordered, "model", ""
	return nil
}

func (r fleetReport) writeDiagnosis(b *strings.Builder) {
	d := r.Diagnosis
	fmt.Fprintf(b, "%s\n核查顺序来源 %s", d.Summary, d.Source)
	if d.Model != "" {
		fmt.Fprintf(b, "  %s", d.Model)
	}
	if d.Fallback != "" {
		fmt.Fprintf(b, "  回退原因 %s", d.Fallback)
	}
	if d.Usage != nil {
		fmt.Fprintf(b, "  用量 %d tokens", d.Usage.Total)
	}
	b.WriteByte('\n')
	for i, c := range d.Checks {
		fmt.Fprintf(b, "%d. %s  %s  %s\n", i+1, c.ID, strings.Join(c.Services, ", "), c.Action)
	}
	for _, g := range r.Correlations {
		fmt.Fprintf(b, "第 %d 窗同窗报错 [%s]，从完整无错转为有错 [%s]。\n", g.Window, strings.Join(g.Services, ", "), strings.Join(g.Started, ", "))
	}
	b.WriteString("服务核查队列（不代表业务影响等级）\n")
	for i, p := range r.Priorities {
		if i < len(r.Ranking) {
			q := r.Ranking[i]
			fmt.Fprintf(b, "核查分 %d（失败率 %d，范围 %d，持续 %d，证据 %d）  ", q.Score, q.RatePoints, q.ReachPoints, q.DurationPoints, q.EvidencePoints)
		}
		fmt.Fprintf(b, "%d. %s [%s] 连续 %d 窗有错，依据 %s\n", i+1, p.Service, p.Level, p.Streak, strings.Join(p.Reasons, ", "))
	}
	if len(d.Preview) > 0 {
		for _, m := range d.Preview {
			fmt.Fprintf(b, "请求预览 %s  %s\n", m.Role, m.Content)
		}
	}
}
