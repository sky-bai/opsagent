package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// 服务与单步回放使用同一个本机模型入口，空模型名表示离线。
func (reg *Registry) localPlanner(model string) (*alertPlanner, error) {
	return reg.replayPlanner(model, "A")
}

func (reg *Registry) replayPlanner(model, variant string) (*alertPlanner, error) {
	if model == "" {
		return nil, nil
	}
	if strings.TrimSpace(model) != model || strings.Contains(strings.ToLower(model), "cloud") {
		return nil, errors.New("请指定已安装的本地模型")
	}
	return newAlertPlanner(reg.queryWithPrompt(model, localChat, variant, &http.Transport{DisableKeepAlives: true})), nil
}

type replayStep struct {
	Observations History `json:"observations"`
	Decision
}

// 回放使用调用者给定的合法前缀，独立询问一次。不会执行建议、补查或生成诊断结论。
func replayNext(ctx context.Context, s Snapshot, prefix []string, planner *alertPlanner) (replayStep, error) {
	plan := s.plan()
	var h History
	for i, name := range prefix {
		if err := ctx.Err(); err != nil {
			return replayStep{}, err
		}
		allowed := h.candidates(plan)
		if !slices.Contains(allowed, name) {
			return replayStep{}, fmt.Errorf("第 %d 步不在候选内，允许的工具为 %v", i+1, allowed)
		}
		o, err := s.read(name)
		if err != nil {
			return replayStep{}, err
		}
		h = append(h, o)
	}
	if err := ctx.Err(); err != nil {
		return replayStep{}, err
	}
	allowed := h.candidates(plan)
	d := Decision{After: len(h), Allowed: allowed, Next: "finish", Source: "rules"}
	if len(allowed) == 0 {
		d.Allowed = []string{}
	} else if len(allowed) == 1 || planner == nil {
		d.Next = allowed[0]
	} else {
		d = planner.decide(ctx, h, allowed)
		if err := ctx.Err(); err != nil {
			return replayStep{}, err
		}
	}
	return replayStep{Observations: h, Decision: d}, nil
}
