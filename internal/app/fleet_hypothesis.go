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

func chooseFleetHypothesis(ctx context.Context, r fleetReport, deps []fleetDependency, mode string, query fleetQuery) (fleetHypothesis, error) {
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
	h.Kind = "mysql"
	for _, kind := range []string{"redis", "mq"} {
		if peak[kind] > peak[h.Kind] {
			h.Kind = kind
		}
	}
	h.Limit = "仅选出待核查的关键词方向，尚无补查结果。"
	if mode != "ollama-cloud" && mode != "preview" {
		return h, nil
	}
	h.Model = fleetCloudModel
	raw, _ := json.Marshal(struct {
		Services int             `json:"services"`
		Coverage []fleetCoverage `json:"coverage"`
		Peak     map[string]int  `json:"peak_affected"`
	}{len(r.Services), r.Coverage, peak})
	messages := []chatMessage{
		{Role: "system", Content: `选择一个末窗报错日志的关键词核查方向。coverage 由旧到新，with_errors 是有错误的服务数。peak_affected 是每类依赖中同一个已配置目标所关联的末窗报错服务数最大值，0 表示缺少该类关联证据。优先核查覆盖较多报错服务的方向。没有配置时也可选一个探索方向。无法选择时可 stop。仅输出 {"kind":"mysql"}，kind 可选 mysql、redis、mq、stop。不要推断根因。`},
		{Role: "user", Content: string(raw)},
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
