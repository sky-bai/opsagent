package main

import (
	"encoding/json"
	"fmt"
	"slices"
)

// 只计算 context 本身，不把外层实验统计或排版计入预算。
type budgetResult struct {
	Original int             `json:"original_bytes"`
	Limit    int             `json:"budget_bytes"`
	Used     int             `json:"used_bytes"`
	Level    string          `json:"level"`
	Context  json.RawMessage `json:"context"`
}

// 摘要只存在于预览中。原始 History 始终用于重算候选和生成报告。
type previewObservation struct {
	Observation
	Summary string `json:"summary,omitempty"`
}

func fitContext(view contextPreview, limit int) (budgetResult, error) {
	payload := struct {
		Observations []previewObservation `json:"observations"`
		Tools        []toolDefinition     `json:"available_tools"`
	}{Tools: slices.Clone(view.Tools)}
	for _, o := range view.Observations {
		payload.Observations = append(payload.Observations, previewObservation{Observation: o})
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return budgetResult{}, err
	}
	result := budgetResult{Original: len(data), Limit: limit, Level: "full"}

	// 先去掉候选的返回字段，仍然保留每个工具的名称、用途和顺序。
	if len(data) > limit {
		for i := range payload.Tools {
			payload.Tools[i].Returns = nil
		}
		data, err = json.Marshal(payload)
		if err != nil {
			return budgetResult{}, err
		}
		result.Level = "brief_tools"
	}

	// 从最早的普通观测开始逐条摘要。保留入口、最近一步、异常、缺失和日志中的零值。
	for i := 1; i < len(payload.Observations)-1 && len(data) > limit; i++ {
		o := &payload.Observations[i]
		if o.Missing || len(o.Signals) > 0 || o.Tool == "logs" {
			continue
		}
		before := *o
		o.Values = nil
		o.Summary = "no_signal"
		next, err := json.Marshal(payload)
		if err != nil {
			return budgetResult{}, err
		}
		if len(next) >= len(data) {
			*o = before
			continue
		}
		data = next
		result.Level = "summary"
	}
	if len(data) > limit {
		return budgetResult{}, fmt.Errorf("保留关键证据和候选后至少需要 %d 字节，当前预算 %d 字节", len(data), limit)
	}
	result.Used, result.Context = len(data), data
	return result, nil
}
