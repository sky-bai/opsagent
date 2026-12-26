package app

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
	return deepSeekBody(model, messages, deepSeekMaxOutput)
}

func deepSeekBody(model string, messages []chatMessage, limit int) ([]byte, error) {
	return json.Marshal(map[string]any{
		"model": model, "messages": messages, "stream": false,
		"thinking":        map[string]string{"type": "disabled"},
		"response_format": map[string]string{"type": "json_object"},
		"max_tokens":      limit, "temperature": 0,
	})
}

func parseDeepSeek(raw []byte, run *cloudRun) (modelChoice, error) {
	text, choice, err := decodeDeepSeek(raw, run)
	if err != nil {
		return choice, err
	}
	return cloudAction(text, choice)
}

func decodeDeepSeek(raw []byte, run *cloudRun) (string, modelChoice, error) {
	var reply struct {
		Error   *json.RawMessage
		Choices []struct {
			Finish  string `json:"finish_reason"`
			Message struct {
				Role, Content string
				Calls         []json.RawMessage `json:"tool_calls"`
				Refusal       *string
			}
		}
		Usage *struct {
			Prompt     *int `json:"prompt_tokens"`
			Completion *int `json:"completion_tokens"`
			Total      *int `json:"total_tokens"`
		}
	}
	if len(raw) > 65536 || json.Unmarshal(raw, &reply) != nil {
		return "", modelChoice{}, errModelOutput
	}
	choice := modelChoice{}
	// 已消费的用量与动作是否可用分开记录。缺失时不推算为零。
	if u := reply.Usage; u != nil {
		run.Usage = verifiedUsage(u.Prompt, u.Completion, u.Total)
		if run.Usage != nil {
			choice.Prompt, choice.Output = run.Usage.Prompt, run.Usage.Completion
		}
	}
	if reply.Error != nil || len(reply.Choices) != 1 {
		return "", choice, errModelOutput
	}
	c := reply.Choices[0]
	if c.Finish != "stop" || c.Message.Role != "assistant" || len(c.Message.Calls) != 0 || c.Message.Refusal != nil {
		return "", choice, errModelOutput
	}
	return c.Message.Content, choice, nil
}
