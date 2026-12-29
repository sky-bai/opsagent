package app

import (
	"context"
	"encoding/json"
)

// A hypothesis selects a keyword family to test. No dependency identity,
// free-form model response or executable instruction crosses this boundary.
type fleetHypothesis struct {
	Kind     string        `json:"kind"`
	Source   string        `json:"source"`
	Model    string        `json:"model,omitempty"`
	Fallback string        `json:"fallback,omitempty"`
	Usage    *cloudUsage   `json:"usage,omitempty"`
	Preview  []chatMessage `json:"preview,omitempty"`
	Verdict  string        `json:"verdict"`
	Matched  int64         `json:"matched"`
	Limit    string        `json:"limit"`
}

func chooseFleetHypothesis(ctx context.Context, r fleetReport, deps []fleetDependency, mode string, query fleetQuery, missed ...string) (fleetHypothesis, error) {
	if err := ctx.Err(); err != nil {
		return fleetHypothesis{}, err
	}
	h := fleetHypothesis{Source: "rules", Kind: "stop", Verdict: "skipped", Limit: "末窗没有观测到错误，跳过关键词核查。"}
	if len(r.Coverage) == 0 || r.Coverage[len(r.Coverage)-1].WithErrors == 0 {
		return h, nil
	}

	// For each family, take the largest affected group on one configured
	// target. Summing across targets would double count some services.
	peak := map[string]int{"mysql": 0, "redis": 0, "mq": 0}
	for _, dep := range deps {
		if dep.Target == "unknown" {
			continue
		}
		if n, ok := peak[dep.Kind]; ok && len(dep.Affected) > n {
			peak[dep.Kind] = len(dep.Affected)
		}
	}
	for _, k := range missed {
		delete(peak, k)
	}
	var signals map[string]int
	if r.Investigation != nil {
		signals = r.Investigation.Signals
	}
	linked := r.linkedCounts()
	allowed := []string{}
	for _, k := range []string{"mysql", "redis", "mq"} {
		if _, ok := peak[k]; !ok {
			continue
		}
		allowed = append(allowed, k)
		preferSignal := signals[k] > signals[h.Kind] || signals[k] == signals[h.Kind] && peak[k] > peak[h.Kind]
		if h.Kind == "stop" || linked[k].FailedLinked > linked[h.Kind].FailedLinked || linked[k].FailedLinked == linked[h.Kind].FailedLinked && preferSignal {
			h.Kind = k
		}
	}
	if len(allowed) == 0 {
		return h, nil
	}
	h.Limit = "仅选出待核查的关键词方向，尚无补查结果。"
	if mode != "ollama-cloud" && mode != "preview" {
		return h, nil
	}
	h.Model = fleetCloudModel
	observations := r.observationCounts()
	raw, _ := json.Marshal(struct {
		Observations *fleetObservationCounts      `json:"observations,omitempty"`
		Services     int                          `json:"services"`
		Linked       map[string]fleetLinkedCounts `json:"request_sample,omitempty"`
		Signals      map[string]int               `json:"matched_services,omitempty"`
		Coverage     []fleetCoverage              `json:"coverage"`
		Peak         map[string]int               `json:"peak_affected"`
		Missed       []string                     `json:"no_match,omitempty"`
		Allowed      []string                     `json:"allowed"`
	}{observations, len(r.Services), linked, signals, r.Coverage, peak, missed, append(allowed, "stop")})
	messages := []chatMessage{
		{Role: "system", Content: `选择一个末窗报错日志的关键词核查方向。coverage 由旧到新，with_errors 是有错误的服务数。peak_affected 是每类依赖中同一个已配置目标所关联的末窗报错服务数最大值，0 表示缺少该类关联证据。优先核查覆盖较多报错服务的方向。no_match 是已经完整检查但没有命中关键词的类别，不能重复。没有配置时可探索尚未核查的类别，证据不足可 stop。仅从 allowed 选择一项。只输出 JSON 对象，唯一字段 kind，值为所选字符串。不要推断根因。`},
		{Role: "user", Content: string(raw)},
	}
	if signals != nil {
		messages[0].Content += " matched_services 是完整补证后各类关键词命中的服务数，优先核对实际命中的类别，命中并非根因证明。"
	}
	if linked != nil {
		messages[0].Content += " request_sample 是同请求区间的样本统计，按依赖类别分别对照 failed_linked/failed 与 successful_linked/successful。关联只含异常或慢调用，不含关键词。样本量为零表示缺观测，类别间不得相加，优先核查有关联的方向。"
	}
	if observations != nil {
		messages[0].Content += " observations 只包含汇总。ready 和 covered_any 按就绪身份去重，来源数不能当成服务数。sampled 和 business_failures_2xx 包括没有错误日志的请求样本，precision_limited 是因时间精度无法关联的事件数。same_id_only 仅有编号相同的线索，linked_requests 才有链路证据。gap_items 是缺口清单条数。event_groups 是事件模式组数，checked_services 中的 hint_services 仅是线索。预期拒绝、未分类和疑似故障需分开核查。这些计数不能证明依赖故障，零可能表示没有相应观测。"
	}
	if mode == "preview" {
		h.Preview = messages
		return h, nil
	}
	answer, usage, failure := query(ctx, messages)
	if err := ctx.Err(); err != nil {
		return fleetHypothesis{}, err
	}
	h.Usage = usage
	if failure != "" {
		h.Fallback = failure
		return h, nil
	}
	var selected struct {
		Kind string `json:"kind"`
	}
	if decodePolicy([]byte(answer), &selected) != nil {
		h.Fallback = "invalid"
		return h, nil
	}
	if _, ok := peak[selected.Kind]; !ok && selected.Kind != "stop" {
		h.Fallback = "invalid"
		return h, nil
	}
	h.Kind, h.Source = selected.Kind, "model"
	if h.Kind == "stop" {
		h.Limit = "模型选择停止，未核查依赖关键词。"
	}
	return h, nil
}

// Rows must already be scoped to the requested window and service set.
// A missing result is never evidence that a keyword was absent.
func verifyFleetHypothesis(h fleetHypothesis, rows []fleetEvidence, expected int) fleetHypothesis {
	h.Matched = 0
	if h.Kind == "stop" {
		h.Verdict = "skipped"
		return h
	}
	h.Verdict = "inconclusive"
	h.Limit = "补查缺少完整的错误日志统计，已见命中数仅代表已核实的部分。"
	seen := make(map[string]bool)
	for _, row := range rows {
		if seen[row.Service] || row.Errors <= 0 {
			return h
		}
		seen[row.Service] = true
		n := row.matches(h.Kind)
		if n < 0 || n > row.Errors {
			return h
		}
		h.Matched += int64(n)
	}
	if expected <= 0 || len(rows) != expected {
		return h
	}
	if h.Matched > 0 {
		h.Verdict = "observed"
		h.Limit = "错误日志中出现该类关键词，仍需逐请求验证依赖实例与耗时，不能据此确认共同根因。"
	} else {
		h.Verdict = "no_match"
		h.Limit = "所查错误日志未命中该类关键词，仍不能排除相关依赖故障。"
	}
	return h
}
