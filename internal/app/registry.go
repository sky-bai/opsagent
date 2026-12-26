package app

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// Tool 是仓库内编译的只读工具。Execute 只接收通过校验的本组指标。
type Tool interface {
	Spec() ToolSpec
	Execute(values map[string]int) []string
}

type metric struct {
	key, label, unit string
	max              int
}

type ToolSpec struct {
	Name, Description string
	Fields            []metric
	Entry             bool                       // 可作为快照入口
	Optional          bool                       // 缺整组时不自动查询，仍允许用户明确单查
	Validate          func(map[string]int) error // 跨字段校验
	Priority          func(Plan, History) int    // 正数越小越先查，0 或 nil 表示不主动推荐
	Verify            string                     // 独立信号的验证建议。跨工具组合仍交给 report。
}

type registeredTool struct {
	ToolSpec
	execute func(map[string]int) []string
}

// Registry 构造完成后只读。按名称查找用 map，列举和同优先级排序遵循注册顺序。
type Registry struct {
	byName   map[string]registeredTool
	order    []string
	apiP95MS int
}

var identifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

func NewRegistry(tools ...Tool) (*Registry, error) {
	r := &Registry{byName: make(map[string]registeredTool, len(tools))}
	for _, t := range tools {
		if t == nil || (reflect.ValueOf(t).Kind() == reflect.Pointer && reflect.ValueOf(t).IsNil()) {
			return nil, errors.New("工具不能为空")
		}
		spec := t.Spec()
		if !identifier.MatchString(spec.Name) || spec.Name == "finish" || strings.TrimSpace(spec.Description) == "" || len(spec.Fields) == 0 {
			return nil, fmt.Errorf("无效工具定义 %q", spec.Name)
		}
		if _, ok := r.byName[spec.Name]; ok {
			return nil, fmt.Errorf("工具重复注册 %q", spec.Name)
		}
		seen := map[string]bool{}
		for _, f := range spec.Fields {
			if !identifier.MatchString(f.key) || seen[f.key] || strings.TrimSpace(f.label) == "" || f.max < 0 {
				return nil, fmt.Errorf("工具 %s 的字段无效或重复 %q", spec.Name, f.key)
			}
			seen[f.key] = true
		}
		spec.Fields = slices.Clone(spec.Fields)
		r.byName[spec.Name] = registeredTool{spec, t.Execute}
		r.order = append(r.order, spec.Name)
	}
	return r, nil
}

func (r *Registry) names() []string { return slices.Clone(r.order) }

func (r *Registry) entries() []string {
	var entries []string
	for _, name := range r.order {
		if r.byName[name].Entry {
			entries = append(entries, name)
		}
	}
	return entries
}

func (r *Registry) describe(options []string) (string, error) {
	var descriptions []string
	for _, name := range options {
		if name == "finish" {
			descriptions = append(descriptions, "finish 结束排查")
			continue
		}
		tool, ok := r.byName[name]
		if !ok {
			return "", fmt.Errorf("未注册的候选工具 %q", name)
		}
		descriptions = append(descriptions, name+" "+tool.Description)
	}
	return strings.Join(descriptions, "，"), nil
}

func (t registeredTool) validate(v map[string]int) error {
	if len(v) != len(t.Fields) {
		return fmt.Errorf("未知或不完整的指标组 %q", t.Name)
	}
	for _, f := range t.Fields {
		n, ok := v[f.key]
		if !ok || n < 0 || n > 1_000_000_000 || (f.max != 0 && n > f.max) {
			return fmt.Errorf("%s.%s 缺失或超出范围", t.Name, f.key)
		}
	}
	if t.Validate != nil {
		return t.Validate(maps.Clone(v))
	}
	return nil
}

func (s Snapshot) read(name string) (Observation, error) {
	t, ok := s.registry.byName[name]
	if !ok {
		return Observation{}, errors.New("不支持的只读工具")
	}
	values, present := s.Signals[name]
	if !present {
		return Observation{Tool: name, Missing: true}, nil
	}
	if err := t.validate(values); err != nil {
		return Observation{}, err
	}
	signals := t.execute(maps.Clone(values))
	if name == "api" {
		if label := absoluteLatency(values, s.registry.apiP95MS); label != "" {
			signals = append(signals, label)
		}
	}
	return Observation{Tool: name, Values: maps.Clone(values), Signals: signals}, nil
}
