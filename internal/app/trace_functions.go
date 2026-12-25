package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

type traceFunction struct {
	Name      string            `json:"name"`
	Arguments map[string]string `json:"arguments"`
	Index     int               `json:"index,omitempty"`
}

func (a traceAction) wire() map[string]traceFunction {
	args := map[string]string{}
	if a.Target != "" {
		args["target"] = a.Target
	}
	return map[string]traceFunction{"function": {Name: a.Name, Arguments: args}}
}

func traceTools(menu []traceAction) []map[string]any {
	desc := map[string]string{
		"inspect_trace": "读取一笔候选请求的调用摘要",
		"db_timing":     "读取该数据库调用的分段计时",
		"attempt_error": "读取该失败尝试的错误类别",
		"finish":        "已有足够信息或无合适检查时停止",
	}
	targets := map[string][]string{}
	var names []string
	for _, a := range menu {
		if _, ok := targets[a.Name]; !ok {
			names = append(names, a.Name)
		}
		targets[a.Name] = append(targets[a.Name], a.Target)
	}
	var tools []map[string]any
	for _, name := range names {
		props := map[string]any{}
		params := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
		if name != "finish" {
			params["required"] = []string{"target"}
			props["target"] = map[string]any{"type": "string", "enum": targets[name]}
		}
		tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": name, "description": desc[name], "parameters": params}})
	}
	return tools
}

func (r *traceResult) traceBody(menu []traceAction) ([]byte, error) {
	reqs, err := json.Marshal(r.Candidates)
	if err != nil {
		return nil, err
	}
	messages := []map[string]any{
		{"role": "system", "content": "仅调用本轮提供的一个只读函数，不要解释。优先查最慢的候选请求，再核对长耗时数据库调用或失败尝试。不能核对时调用 finish。"},
		{"role": "user", "content": string(reqs)},
	}
	if len(r.Rounds) > 1 {
		first := r.Rounds[0]
		summary, err := json.Marshal(first.Nodes)
		if err != nil {
			return nil, err
		}
		messages = append(messages,
			map[string]any{"role": "assistant", "content": "", "tool_calls": []any{first.Call.wire()}},
			map[string]any{"role": "tool", "tool_name": first.Call.Name, "content": string(summary)})
	}
	return json.Marshal(map[string]any{"model": ollamaCloud.model, "messages": messages, "tools": traceTools(menu),
		"stream": false, "think": false, "options": map[string]int{"temperature": 0, "num_predict": 128}})
}

func parseTraceCall(raw []byte, run *cloudRun) (traceAction, string) {
	reply, _, err := decodeOllama(raw, run)
	var wire struct {
		Type     string        `json:"type"`
		ID       string        `json:"id"`
		Function traceFunction `json:"function"`
	}
	if err != nil || len(reply.Message.Calls) != 1 || strictJSON(reply.Message.Calls[0], &wire) != nil ||
		(wire.Type != "" && wire.Type != "function") || wire.Function.Index != 0 {
		return traceAction{}, "invalid_call"
	}
	f := wire.Function
	if f.Name == "finish" && f.Arguments != nil && len(f.Arguments) == 0 {
		return traceAction{Name: "finish"}, ""
	}
	if len(f.Arguments) != 1 || f.Arguments["target"] == "" {
		return traceAction{}, "invalid_call"
	}
	return traceAction{f.Name, f.Arguments["target"]}, ""
}

func (r *traceResult) chooseTrace(ctx context.Context, key string, menu []traceAction, transport http.RoundTripper) (traceAction, cloudRun, string) {
	var run cloudRun
	var raw []byte
	var err error
	if key == "" {
		// 离线策略只取排序后的第一项，也走相同的响应解析和白名单校验。
		raw, err = json.Marshal(map[string]any{"done": true, "done_reason": "stop",
			"message": map[string]any{"role": "assistant", "tool_calls": []any{menu[0].wire()}}})
	} else {
		var body []byte
		body, err = r.traceBody(menu)
		if err == nil {
			raw, err = postCloud(ctx, ollamaCloud, key, body, transport, &run)
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return traceAction{}, run, "timeout"
	}
	if err != nil {
		return traceAction{}, run, cloudFailure(run.Status)
	}
	action, stop := parseTraceCall(raw, &run)
	return action, run, stop
}
