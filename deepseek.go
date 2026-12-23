package main

import "encoding/json"

const (
	deepSeekEndpoint  = "https://api.deepseek.com/chat/completions"
	deepSeekModel     = "deepseek-flash"
	deepSeekMaxOutput = 64
)

var deepSeek = cloudProvider{
	command: "deepseek", endpoint: deepSeekEndpoint, keyEnv: "DEEPSEEK_API_KEY", model: deepSeekModel,
	encode: encodeDeepSeek, parse: parseDeepSeek,
}

func encodeDeepSeek(model string, messages []chatMessage) ([]byte, error) {
	return json.Marshal(map[string]any{
		"model": model, "messages": messages, "stream": false,
		"thinking":        map[string]string{"type": "disabled"},
		"response_format": map[string]string{"type": "json_object"},
		"max_tokens":      deepSeekMaxOutput, "temperature": 0,
	})
}

func parseDeepSeek(raw []byte, run *cloudRun) (modelChoice, error) {
	var reply struct {
		Choices []struct {
			Finish  string `json:"finish_reason"`
			Message struct{ Role, Content string }
		}
		Usage *struct {
			Prompt     *int `json:"prompt_tokens"`
			Completion *int `json:"completion_tokens"`
			Total      *int `json:"total_tokens"`
		}
	}
	if len(raw) > 65536 || json.Unmarshal(raw, &reply) != nil {
		return modelChoice{}, errModelOutput
	}
	choice := modelChoice{}
	// 已消费的用量与动作是否可用分开记录。缺失时不推算为零。
	if u := reply.Usage; u != nil && u.Prompt != nil && u.Completion != nil && u.Total != nil &&
		*u.Prompt > 0 && *u.Completion >= 0 && *u.Total >= *u.Prompt && *u.Total-*u.Prompt == *u.Completion {
		run.Usage = &cloudUsage{Prompt: *u.Prompt, Completion: *u.Completion, Total: *u.Total}
		choice.Prompt, choice.Output = *u.Prompt, *u.Completion
	}
	if len(reply.Choices) != 1 {
		return choice, errModelOutput
	}
	c := reply.Choices[0]
	if c.Finish != "stop" || c.Message.Role != "assistant" {
		return choice, errModelOutput
	}
	return cloudAction(c.Message.Content, choice)
}
