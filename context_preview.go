package main

import (
	"fmt"
	"strings"
)

// 已执行的工具给出观测，候选工具只给出能力说明。预览不依赖完整快照。
type contextPreview struct {
	Observations History          `json:"observations"`
	Tools        []toolDefinition `json:"available_tools"`
}

type toolDefinition struct {
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Returns     []outputField `json:"returns,omitempty"`
}

type outputField struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Unit  string `json:"unit,omitempty"`
}

// 沿用本轮候选顺序，避免重新遍历注册表引入尚未开放的工具。
func (reg *Registry) previewContext(h History, allowed []string) (contextPreview, error) {
	view := contextPreview{Observations: h, Tools: make([]toolDefinition, 0, len(allowed))}
	for _, name := range allowed {
		spec, ok := reg.byName[name]
		if !ok {
			return contextPreview{}, fmt.Errorf("未注册的候选工具 %q", name)
		}
		tool := toolDefinition{Name: name, Description: spec.Description}
		for _, f := range spec.Fields {
			tool.Returns = append(tool.Returns, outputField{Key: f.key, Label: f.label, Unit: strings.TrimSpace(f.unit)})
		}
		view.Tools = append(view.Tools, tool)
	}
	return view, nil
}
