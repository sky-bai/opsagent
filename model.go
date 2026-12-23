package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

const localChat = "http://127.0.0.1:11434/api/chat"

// 可选的本机 Ollama 适配器。只向模型传递已读指标和 Go 允许的动作。
func ollama(model, endpoint string) Planner {
	return builtins.ollama(model, endpoint)
}

func (reg *Registry) ollama(model, endpoint string) Planner {
	query := reg.ollamaQuery(model, endpoint)
	return func(ctx context.Context, h History, options []string) (string, error) {
		choice, err := query(ctx, h, options)
		return choice.Next, err
	}
}

func (reg *Registry) ollamaQuery(model, endpoint string) modelQuery {
	return reg.queryWithPrompt(model, endpoint, "A", &http.Transport{DisableKeepAlives: true})
}

func (reg *Registry) queryWithPrompt(model, endpoint, variant string, transport http.RoundTripper) modelQuery {
	client := &http.Client{
		Timeout:       30 * time.Second,
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(ctx context.Context, h History, options []string) (modelChoice, error) {
		messages, err := reg.messages(variant, h, options)
		if err != nil {
			return modelChoice{}, err
		}
		body, err := json.Marshal(map[string]any{
			"model": model, "stream": false,
			"options":  map[string]any{"temperature": 0, "num_predict": 64},
			"messages": messages,
			"format": map[string]any{"type": "object", "required": []string{"next"}, "additionalProperties": false,
				"properties": map[string]any{"next": map[string]any{"type": "string", "enum": options}}},
		})
		if err != nil {
			return modelChoice{}, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return modelChoice{}, err
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return modelChoice{}, fmt.Errorf("本机模型请求失败，请检查 Ollama 服务：%w", err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return modelChoice{}, fmt.Errorf("本机模型返回 HTTP %d", res.StatusCode)
		}
		b, err := io.ReadAll(io.LimitReader(res.Body, 65537))
		if err != nil {
			return modelChoice{}, err
		}
		var reply struct {
			Message struct{ Content string }
			Prompt  int `json:"prompt_eval_count"`
			Output  int `json:"eval_count"`
			Error   string
			Done    *bool
		}
		if len(b) > 65536 || json.Unmarshal(b, &reply) != nil || reply.Error != "" || (reply.Done != nil && !*reply.Done) || reply.Prompt < 0 || reply.Output < 0 {
			return modelChoice{}, errModelOutput
		}
		var action struct {
			Next string `json:"next"`
		}
		choice := modelChoice{Prompt: reply.Prompt, Output: reply.Output}
		if err := strictJSON([]byte(reply.Message.Content), &action); err != nil {
			return choice, errModelOutput
		}
		choice.Next = action.Next
		return choice, nil
	}
}
