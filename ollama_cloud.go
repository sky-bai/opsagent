package main

import (
	"encoding/json"
	"math"
)

var ollamaCloud = cloudProvider{
	command: "ollama-cloud", endpoint: "https://ollama.com/api/chat",
	keyEnv: "OLLAMA_API_KEY", model: "deepseek-v4.1-flash",
	encode: encodeOllamaCloud, parse: parseOllamaCloud,
}

func encodeOllamaCloud(model string, messages []chatMessage) ([]byte, error) {
	// 托管接口暂不支持本地 Ollama 的 format 约束。收到响应后由 Go 校验。
	return json.Marshal(map[string]any{
		"model": model, "messages": messages, "stream": false, "think": false,
		"options": map[string]any{"temperature": 0, "num_predict": 128},
	})
}

type ollamaReply struct {
	Done    bool   `json:"done"`
	Reason  string `json:"done_reason"`
	Error   string `json:"error"`
	Message struct {
		Role, Content string
		Calls         []json.RawMessage `json:"tool_calls"`
	}
	Prompt *int `json:"prompt_eval_count"`
	Output *int `json:"eval_count"`
}

func decodeOllama(raw []byte, run *cloudRun) (ollamaReply, modelChoice, error) {
	var reply ollamaReply
	if len(raw) > 65536 || json.Unmarshal(raw, &reply) != nil || reply.Error != "" {
		return reply, modelChoice{}, errModelOutput
	}
	choice := modelChoice{}
	if p, o := reply.Prompt, reply.Output; p != nil && o != nil && *p > 0 && *o >= 0 && *p <= math.MaxInt-*o {
		choice.Prompt, choice.Output = *p, *o
		run.Usage = &cloudUsage{Prompt: *p, Completion: *o, Total: *p + *o}
	}
	if !reply.Done || reply.Reason != "stop" || reply.Message.Role != "assistant" {
		return reply, choice, errModelOutput
	}
	return reply, choice, nil
}

func parseOllamaCloud(raw []byte, run *cloudRun) (modelChoice, error) {
	reply, choice, err := decodeOllama(raw, run)
	if err != nil || len(reply.Message.Calls) != 0 {
		return choice, errModelOutput
	}
	return cloudAction(reply.Message.Content, choice)
}
