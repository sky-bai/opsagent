package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/sky-bai/opsagent/examples"
	"github.com/sky-bai/opsagent/pkg/sdk"
)

// lab accepts only the walkthrough's locally generated messages. The host
// binds the snapshot. Neither a path nor a service can be chosen by a call.
type lab struct{ missing bool }

var metrics = []string{"wait_ms", "in_use", "capacity"}

func (l lab) exchange(ctx context.Context, raw []byte) ([]byte, error) {
	var q request
	if err := json.Unmarshal(raw, &q); err != nil {
		return nil, err
	}
	response := func(code int, msg string) ([]byte, error) {
		return json.Marshal(reply{JSONRPC: "2.0", ID: q.ID, Error: &rpcError{code, msg}})
	}
	result := object{
		"resultType": "complete",
		"_meta":      object{"io.modelcontextprotocol/serverInfo": object{"name": "opsagent-lab", "version": "1.0.0"}},
	}
	switch q.Method {
	case "server/discover":
		result["supportedVersions"] = []string{version}
		result["capabilities"] = object{"tools": object{}}
	case "tools/list":
		result["tools"] = []object{{
			"name":        poolTool,
			"description": "Read one database connection pool metric from a fixed fictional snapshot. wait_ms is acquisition P95 in milliseconds.",
			"inputSchema": object{"type": "object", "required": []string{"metric"}, "additionalProperties": false,
				"properties": object{"metric": object{"type": "string", "enum": metrics}}},
		}}
	case "tools/call":
		name, ok := q.Params["name"].(string)
		args, hasArgs := q.Params["arguments"].(map[string]any)
		if !ok || !hasArgs {
			return response(-32602, "Invalid call parameters")
		}
		if name != poolTool {
			return response(-32602, "Unknown tool")
		}
		metric, _ := args["metric"].(string)
		text, failed := "指标不在允许范围或存在额外参数", true
		if len(args) == 1 && slices.Contains(metrics, metric) {
			value, available, err := l.read(ctx, metric)
			if err != nil {
				return nil, err
			}
			text = "当前快照缺少连接池证据"
			if available {
				text, failed = fmt.Sprintf("%s=%d", metric, value), false
			}
		}
		result["isError"] = failed
		result["content"] = []object{{"type": "text", "text": text}}
	default:
		return response(-32601, "Method not found")
	}
	if q.Method != "tools/call" {
		result["ttlMs"] = 0
		result["cacheScope"] = "private"
	}
	return json.Marshal(object{"jsonrpc": "2.0", "id": q.ID, "result": result})
}

func (l lab) read(ctx context.Context, metric string) (int, bool, error) {
	file := "slow.json"
	if l.missing {
		file = "missing.json"
	}
	raw, err := examples.Snapshots().ReadFile(file)
	if err != nil {
		return 0, false, err
	}
	report, err := sdk.New().DiagnoseJSON(ctx, raw)
	if err != nil {
		return 0, false, err
	}
	for _, o := range report.Evidence {
		if o.Tool == "db" && !o.Missing {
			v, ok := o.Values[metric]
			return v, ok, nil
		}
	}
	return 0, false, nil
}
