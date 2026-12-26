package app

import (
	"encoding/json"
	"slices"
)

var openAIRank = cloudProvider{
	command: "openai", endpoint: "https://api.openai.com/v1/responses",
	keyEnv: "OPENAI_API_KEY", model: "gpt-5.4-mini",
}

// Restrict generated strings to identifiers assembled locally. parseChoice
// additionally checks evidence ownership and distinct alternatives for all
// providers. No generated prose is used as a finding or verification step.
func rankSchema(in rcaInput) map[string]any {
	ids := make([]string, 0, len(in.Candidates))
	var sources []string
	for _, c := range in.Candidates {
		ids = append(ids, c.ID)
		for _, s := range c.Support {
			if !slices.Contains(sources, s) {
				sources = append(sources, s)
			}
		}
	}
	alternative := ids
	if len(ids) == 1 {
		alternative = []string{""}
	}
	enum := func(values ...string) map[string]any { return map[string]any{"type": "string", "enum": values} }
	return map[string]any{
		"type": "object", "additionalProperties": false,
		"properties": map[string]any{
			"primary": enum(ids...), "evidence": enum(sources...), "counter": enum(""), "incident_id": enum(""), "alternative": enum(alternative...),
		},
		"required": []string{"primary", "evidence", "counter", "incident_id", "alternative"},
	}
}

func rankBody(p cloudProvider, in rcaInput, limit int, thinking string) ([]byte, error) {
	messages, err := draftRequest(in, true).messages()
	if err != nil {
		return nil, err
	}
	switch p.command {
	case openAIRank.command:
		return json.Marshal(map[string]any{
			"model": p.model, "store": false, "max_output_tokens": limit,
			"reasoning":    map[string]string{"effort": "none"},
			"instructions": messages[0].Content, "input": messages[1].Content,
			"text": map[string]any{"format": map[string]any{"type": "json_schema", "name": "monitor_priority", "strict": true, "schema": rankSchema(in)}},
		})
	case deepSeek.command:
		return deepSeekBody(p.model, messages, limit)
	case ollamaCloud.command:
		if thinking != "" && thinking != "off" {
			return ollamaRankBody(p.model, messages, limit, thinking)
		}
		return ollamaRankBody(p.model, messages, limit, false)
	default:
		return nil, errModelOutput
	}
}

func rankAnswer(p cloudProvider, raw []byte, run *cloudRun) (string, error) {
	if len(raw) > 65536 {
		return "", errModelOutput
	}
	switch p.command {
	case openAIRank.command:
		return openAIAnswer(raw, run)
	case deepSeek.command:
		text, _, err := decodeDeepSeek(raw, run)
		return text, err
	case ollamaCloud.command:
		reply, _, err := decodeOllama(raw, run)
		if err != nil || len(reply.Message.Calls) != 0 {
			return "", errModelOutput
		}
		return reply.Message.Content, nil
	default:
		return "", errModelOutput
	}
}

func openAIAnswer(raw []byte, run *cloudRun) (string, error) {
	var res struct {
		Status string
		Error  *json.RawMessage
		Output []struct {
			Type, Role, Status string
			Content            []struct{ Type, Text string }
		}
		Usage *struct {
			Input  *int `json:"input_tokens"`
			Output *int `json:"output_tokens"`
			Total  *int `json:"total_tokens"`
		}
	}
	if json.Unmarshal(raw, &res) != nil {
		return "", errModelOutput
	}
	// Count valid usage even if the provider refused or truncated the answer.
	if u := res.Usage; u != nil {
		run.Usage = verifiedUsage(u.Input, u.Output, u.Total)
	}
	if res.Status != "completed" || res.Error != nil || len(res.Output) != 1 {
		return "", errModelOutput
	}
	msg := res.Output[0]
	if msg.Type != "message" || msg.Role != "assistant" || msg.Status != "completed" || len(msg.Content) != 1 || msg.Content[0].Type != "output_text" {
		return "", errModelOutput
	}
	return msg.Content[0].Text, nil
}

func verifiedUsage(input, output, total *int) *cloudUsage {
	if input == nil || output == nil || total == nil || *input <= 0 || *output < 0 || *total < *input || *total-*input != *output {
		return nil
	}
	return &cloudUsage{Prompt: *input, Completion: *output, Total: *total}
}
