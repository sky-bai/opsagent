package main

import (
	"encoding/json"
	"errors"
)

// B 仅用于显式的单步实验。普通命令与告警始终走 A。
const poolHint = "如果 logs 的 signals 包含“等待连接超时”且 db 在 allowed 中，优先选择 db 核对连接池。"

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func (reg *Registry) messages(variant string, h History, options []string) ([]chatMessage, error) {
	var hint string
	switch variant {
	case "A":
	case "B":
		hint = poolHint
	default:
		return nil, errors.New("提示词版本只能是 A 或 B")
	}
	descriptions, err := reg.describe(options)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(map[string]any{"observations": h, "allowed": options})
	if err != nil {
		return nil, err
	}
	system := `你是只读故障排查助手。根据已有证据，从 allowed 中选一个最有助于定位的动作。本轮动作有 ` + descriptions + `。只在证据提示具体方向时补查。` + hint + `仅输出 {"next":"动作名"}。`
	return []chatMessage{{Role: "system", Content: system}, {Role: "user", Content: string(data)}}, nil
}
