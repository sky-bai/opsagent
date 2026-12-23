package main

import (
	"context"
	"errors"
	"slices"
	"time"
)

const (
	maxModelCalls   = 2
	decisionTimeout = 1100 * time.Millisecond
)

var errModelOutput = errors.New("模型没有返回合法的单一动作")

type modelChoice struct {
	Next           string
	Prompt, Output int
}
type modelQuery func(context.Context, History, []string) (modelChoice, error)

// 只保存决策的可核对部分，不记录原始模型回复、提示词和未校验的动作。
type Decision struct {
	After        int      `json:"after_reads"`
	Allowed      []string `json:"allowed"`
	Next         string   `json:"next"`
	Source       string   `json:"source"`
	Fallback     string   `json:"fallback,omitempty"`
	PromptTokens int      `json:"prompt_tokens,omitempty"`
	OutputTokens int      `json:"output_tokens,omitempty"`
}

// 服务仅保留一个本机推理槽。抢不到时，其他工作协程可立即使用规则。
type alertPlanner struct {
	query   modelQuery
	slot    chan struct{}
	timeout time.Duration
}

func newAlertPlanner(query modelQuery) *alertPlanner {
	return &alertPlanner{query: query, slot: make(chan struct{}, 1), timeout: decisionTimeout}
}

func (p *alertPlanner) decide(ctx context.Context, h History, options []string) Decision {
	d := Decision{After: len(h), Allowed: slices.Clone(options), Next: options[0], Source: "rules"}
	select {
	case p.slot <- struct{}{}:
		defer func() { <-p.slot }()
	default:
		d.Fallback = "busy"
		return d
	}
	budget := p.timeout
	if deadline, ok := ctx.Deadline(); ok {
		// 给原有工具和报告处理保留时间，避免模型独占剩余排查预算。
		budget = min(budget, time.Until(deadline)-300*time.Millisecond)
		if budget <= 0 {
			d.Fallback = "budget"
			return d
		}
	}
	call, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	result, err := p.query(call, h, options)
	d.PromptTokens, d.OutputTokens = result.Prompt, result.Output
	switch {
	case call.Err() != nil || errors.Is(err, context.DeadlineExceeded):
		d.Fallback = "timeout"
	case errors.Is(err, errModelOutput):
		d.Fallback = "invalid"
	case err != nil:
		d.Fallback = "unavailable"
	case !slices.Contains(d.Allowed, result.Next):
		d.Fallback = "invalid"
	default:
		d.Next, d.Source = result.Next, "model"
	}
	return d
}

// 每次排查各自保存决策。只在首次执行的基本候选里排序，不开放额外补查。
func (p *alertPlanner) session(number int, decisions *[]Decision) Planner {
	if p == nil || number != 1 {
		return nil
	}
	disabled := false
	return func(ctx context.Context, h History, options []string) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if options[0] == "finish" || disabled || len(*decisions) >= maxModelCalls {
			return options[0], nil
		}
		start := time.Now()
		d := p.decide(ctx, h, options)
		if err := ctx.Err(); err != nil {
			return "", err
		}
		*decisions = append(*decisions, d)
		result := "model"
		if d.Fallback != "" {
			disabled = true
			result = d.Fallback
		}
		if events, _ := ctx.Value(observationKey{}).(*attemptEvents); events != nil {
			events.list = append(events.list, taskEvent{At: events.now(), Event: "decision", Tool: d.Next, Result: result, Seconds: time.Since(start).Seconds()})
		}
		return d.Next, nil
	}
}
