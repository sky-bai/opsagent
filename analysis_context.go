package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"slices"
)

type analysisOptions struct {
	live, compact bool
}

// 模型负责排序，验证步骤由 Go 按最终方向查回。只改请求副本，报告仍有完整步骤。
func (in rcaInput) forModel(compact bool) rcaInput {
	if compact {
		in.Candidates = slices.Clone(in.Candidates)
		for i := range in.Candidates {
			in.Candidates[i].Verify = ""
		}
	}
	return in
}

// 预览和云端共用同一套序列化逻辑。每轮独立携带系统指令和判断依据。
type analysisRequest struct {
	prompt string
	input  any
}

func draftRequest(in rcaInput, compact bool) analysisRequest {
	return analysisRequest{rcaPrompt, in.forModel(compact)}
}

func reviewRequest(d rcaReport, p *poolProbe, compact bool) analysisRequest {
	return analysisRequest{reviewPrompt, map[string]any{
		"analysis": d.Input.forModel(compact), "draft": d.Priority,
		"synthetic_probe": p, "challenges": challenges(d),
	}}
}

func (req analysisRequest) messages() ([]chatMessage, error) {
	data, err := json.Marshal(req.input)
	if err != nil {
		return nil, err
	}
	return []chatMessage{{Role: "system", Content: req.prompt}, {Role: "user", Content: string(data)}}, nil
}

type contextPair struct {
	Case         string        `json:"case"`
	Probe        string        `json:"probe"`
	Stage        string        `json:"stage"`
	FullBytes    int           `json:"full_bytes"`
	CompactBytes int           `json:"compact_bytes"`
	Full         []chatMessage `json:"full,omitempty"`
	Compact      []chatMessage `json:"compact,omitempty"`
}

type contextComparison struct {
	Cases        int           `json:"cases"`
	Skipped      int           `json:"no_draft_cases"`
	FullBytes    int           `json:"full_bytes"`
	CompactBytes int           `json:"compact_bytes"`
	Saved        int           `json:"saved_bytes"`
	Rows         []contextPair `json:"rows"`
}

func (c *contextComparison) add(tc evalCase, stage string, original, reduced analysisRequest, show bool) error {
	full, err := original.messages()
	if err != nil {
		return err
	}
	short, err := reduced.messages()
	if err != nil {
		return err
	}
	row := contextPair{Case: tc.name, Probe: tc.probe, Stage: stage}
	for _, m := range full {
		row.FullBytes += len(m.Content)
	}
	for _, m := range short {
		row.CompactBytes += len(m.Content)
	}
	if show {
		row.Full, row.Compact = full, short
	}
	c.FullBytes += row.FullBytes
	c.CompactBytes += row.CompactBytes
	c.Saved += row.FullBytes - row.CompactBytes
	c.Rows = append(c.Rows, row)
	return nil
}

// 仅预览具备候选的请求。复核以离线初稿构造，线上预算、回退与模型选择可能改变路径。
func (reg *Registry) contextCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("context", flag.ContinueOnError)
	fs.SetOutput(out)
	show := fs.Bool("messages", false, "同时输出两版内置样例消息正文，供离线分词")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("请使用 context -h 查看参数")
	}
	var c contextComparison
	for _, tc := range lessonCases() {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := reg.runReflection(ctx, tc.name, tc.probe, analysisOptions{}, nil)
		if err != nil {
			return err
		}
		c.Cases++
		d := r.Draft
		if d.Priority == nil {
			c.Skipped++
			continue
		}
		if err := c.add(tc, "draft", draftRequest(d.Input, false), draftRequest(d.Input, true), *show); err != nil {
			return err
		}
		if d.Priority.Alternative != "" {
			if err := c.add(tc, "review", reviewRequest(d, r.Probe, false), reviewRequest(d, r.Probe, true), *show); err != nil {
				return err
			}
		}
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(c)
}
