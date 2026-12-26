package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Observation 是单次只读工具调用的结果。缺失与零值分开表示。
type Observation struct {
	Tool    string         `json:"tool"`
	Values  map[string]int `json:"values,omitempty"`
	Missing bool           `json:"missing,omitempty"`
	Signals []string       `json:"signals,omitempty"`
}

// 决策逻辑只能看到入口、工具目录与指标组名，看不到未读指标值。
type Plan struct {
	Entry    string
	registry *Registry
	present  map[string]bool
}

func (s Snapshot) plan() Plan {
	p := Plan{Entry: s.Entry, registry: s.registry, present: make(map[string]bool, len(s.Signals))}
	for name := range s.Signals {
		p.present[name] = true
	}
	return p
}

// 基础组缺失时仍可查出 Missing。可选组缺失时跳过自动查询。
func (p Plan) tools() []string {
	var names []string
	for _, name := range p.registry.order {
		if !p.registry.byName[name].Optional || p.present[name] || name == p.Entry {
			names = append(names, name)
		}
	}
	return names
}

type History []Observation

func (h History) get(name string) Observation {
	for _, o := range h {
		if o.Tool == name {
			return o
		}
	}
	return Observation{}
}

func (h History) has(name, signal string) bool { return slices.Contains(h.get(name).Signals, signal) }

// 各种入口共用同一组规则。只有已经取回的证据才能触发下一步。
func (h History) candidates(plan Plan) []string {
	entry := plan.Entry
	if len(h) == 0 {
		return []string{entry}
	}
	var next []string
	ranks := make(map[string]int)
	for _, name := range plan.tools() {
		priority := plan.registry.byName[name].Priority
		if priority == nil || h.get(name).Tool != "" {
			continue
		}
		if rank := priority(plan, h); rank > 0 {
			ranks[name] = rank
			next = append(next, name)
		}
	}
	slices.SortStableFunc(next, func(a, b string) int { return cmp.Compare(ranks[a], ranks[b]) })
	return next
}

type Planner func(context.Context, History, []string) (string, error)
type Reader func(string) (Observation, error)

// diagnose 供命令行和 HTTP 共用。每次调用独立生成排查计划、历史和报告。
func diagnose(ctx context.Context, s Snapshot, choose Planner) (Report, error) {
	h, err := run(ctx, s.plan(), s.read, choose)
	if err != nil {
		return Report{}, err
	}
	r := report(s, h)
	r.Planner = "离线规则"
	if choose != nil {
		r.Planner = "本机模型选工具"
	}
	return r, nil
}

func run(ctx context.Context, plan Plan, read Reader, choose Planner) (History, error) {
	var h History
	if plan.registry == nil || !plan.registry.byName[plan.Entry].Entry {
		return nil, errors.New("不支持的排查入口")
	}
	tools := plan.tools()
	for {
		if err := ctx.Err(); err != nil {
			return h, err
		}
		options := h.candidates(plan)
		if len(options) == 0 && choose != nil && len(h) < len(tools) && len(h.get(plan.Entry).Signals) > 0 {
			// 基本排查结束。模型可以选择结束，或补查尚未取过的证据。
			options = append(options, "finish")
			for _, name := range tools {
				if h.get(name).Tool == "" {
					options = append(options, name)
				}
			}
		}
		if len(options) == 0 {
			return h, nil
		}
		if len(h) >= len(tools) {
			return h, errors.New("达到工具次数上限")
		}
		name := options[0]
		if choose != nil && len(options) > 1 {
			var err error
			name, err = choose(ctx, h, slices.Clone(options))
			if err != nil {
				return h, err
			}
			if !slices.Contains(options, name) {
				return h, errors.New("模型选择了候选范围外的工具")
			}
		}
		if err := ctx.Err(); err != nil {
			return h, err
		}
		if name == "finish" {
			return h, nil
		}
		o, err := read(name)
		if err != nil {
			return h, err
		}
		if o.Tool != name {
			return h, errors.New("返回的证据与请求不一致")
		}
		h = append(h, o)
	}
}

func (o Observation) text() string { return o.textWith(builtins) }

func (o Observation) textWith(reg *Registry) string {
	if o.Missing {
		return "缺少数据"
	}
	if o.Tool == "outcomes" {
		return outcomeCounts(o.Values)
	}
	var fields []string
	for _, f := range reg.byName[o.Tool].Fields {
		if o.Tool == "linux" && f.key == "load1_x100" {
			fields = append(fields, fmt.Sprintf("%s %.2f", f.label, float64(o.Values[f.key])/100))
			continue
		}
		fields = append(fields, fmt.Sprintf("%s %d%s", f.label, o.Values[f.key], f.unit))
	}
	if o.Tool == "api" {
		fields = append(fields, fmt.Sprintf("错误率 %.2f%%", 100*float64(o.Values["errors_5xx"])/float64(o.Values["requests"])))
	}
	if o.Tool == "mq" {
		fields = append(fields, fmt.Sprintf("积压变化 %+d 条", o.Values["lag"]-o.Values["previous_lag"]))
	}
	if len(o.Signals) > 0 && o.Tool != "logs" {
		fields = append(fields, strings.Join(o.Signals, "、"))
	}
	return strings.Join(fields, "，")
}
