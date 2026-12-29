package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// One row per service/source; all paths below refer to its exact deployed tree.
type fleetChange struct {
	Rollout    fleetRollout      `json:"rollout"`
	Status     string            `json:"status"`
	Candidates []changeCandidate `json:"candidates"`
	Gaps       []string          `json:"gaps,omitempty"`
}
type changePosition struct {
	File string `json:"file"`
	Line int    `json:"line"`
}
type changeCandidate struct {
	changePosition
	Evidence []string         `json:"evidence"`
	Via      []changePosition `json:"via,omitempty"`
	Calls    string           `json:"calls,omitempty"`
	Diff     fleetDiff        `json:"diff"`
	History  fleetTouches     `json:"history"`
	Priority string           `json:"priority"`
	Next     string           `json:"next_check"`
}

const (
	maxChangeRoots     = 8
	maxChangePositions = 16
)

func (c *fleetChange) gap(reason string) {
	if !slices.Contains(c.Gaps, reason) {
		c.Gaps = append(c.Gaps, reason)
	}
}
func positionOrder(a, b changePosition) int {
	return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line))
}
func (c *fleetChange) roots(r fleetReport) map[changePosition]*changeCandidate {
	roots := map[changePosition]*changeCandidate{}
	add := func(file string, line int, kind string) {
		if !fleetGoPath.MatchString(file) || len(file) > 256 || line < 1 || line > 1_000_000 {
			c.gap("invalid_position")
			return
		}
		pos := changePosition{file, line}
		if roots[pos] == nil {
			roots[pos] = &changeCandidate{changePosition: pos}
		}
		a := roots[pos]
		if !slices.Contains(a.Evidence, kind) {
			a.Evidence = append(a.Evidence, kind)
		}
	}
	for _, l := range r.Locations {
		if l.Service != c.Rollout.Service {
			continue
		}
		if l.Status != "revision_matched" || l.Revision != c.Rollout.Head {
			c.gap("unverified_frame")
			continue
		}
		add(l.File, l.Line, "frame")
	}
	for _, s := range r.Sites {
		if s.Service != c.Rollout.Service {
			continue
		}
		if s.Status != "candidate" || s.Revision != c.Rollout.Head {
			c.gap("incomplete_sites")
			continue
		}
		add(s.File, s.Line, "site")
	}
	return roots
}

// Order by strength of overlap first. A frame is a more direct observation
// than a possible response site or a statically reachable function.
func (a changeCandidate) order() int {
	tier := 3
	switch a.Diff.Status {
	case "line_changed":
		tier = 0
	case "function_changed", "file_added":
		tier = 1
	case "file_changed":
		tier = 2
	}
	kind := 2
	if slices.Contains(a.Evidence, "frame") {
		kind = 0
	} else if slices.Contains(a.Evidence, "site") {
		kind = 1
	}
	return tier*3 + kind
}
func (a *changeCandidate) classify(timing string) {
	a.Priority = "context"
	switch a.Diff.Status {
	case "unavailable":
		a.Next = "verify_source"
	case "unchanged":
		a.Next = "inspect_dependencies"
	case "file_changed":
		a.Next = "inspect_other_functions"
	default:
		a.Priority = "review"
		a.Next = "confirm_execution"
		if slices.Contains(a.Evidence, "frame") {
			a.Next = "replay_both_builds"
			if timing == "aligned" {
				a.Priority = "first"
			}
		}
		if timing == "preexisting" || timing == "no_onset" {
			a.Priority = "context"
			a.Next = "compare_prior_failures"
		}
	}
}

func correlateFleetChanges(ctx context.Context, r fleetReport, path, repo string) ([]fleetChange, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	items, err := loadFleetRollouts(r, path)
	if err != nil {
		return nil, err
	}
	budget, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	out := make([]fleetChange, 0, len(items))
	for _, row := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c := fleetChange{Rollout: row, Status: row.Status, Candidates: []changeCandidate{}}
		if row.Status == "ready" {
			c.Status = fleetRangeStatus(budget, repo, row.Base, row.Head)
			if c.Status == "verified" {
				c.collect(budget, r, repo)
			}
			if budget.Err() != nil {
				c.Status = "partial"
				c.gap("time_limit")
			}
		}
		out = append(out, c)
	}
	return out, ctx.Err()
}

func (c *fleetChange) collect(ctx context.Context, r fleetReport, repo string) {
	byPos := c.roots(r)
	if len(byPos) == 0 {
		c.Status = "no_anchor"
		return
	}
	positions := make([]changePosition, 0, len(byPos))
	for p := range byPos {
		positions = append(positions, p)
	}
	slices.SortFunc(positions, func(a, b changePosition) int {
		return cmp.Or(cmp.Compare(byPos[a].order(), byPos[b].order()), positionOrder(a, b))
	})
	if len(positions) > maxChangeRoots {
		for _, p := range positions[maxChangeRoots:] {
			delete(byPos, p)
		}
		positions = positions[:maxChangeRoots]
		c.gap("anchor_limit")
	}
	base, head := c.Rollout.Base, c.Rollout.Head
	// Append only one level. A callee that is itself a frame retains both links.
	for _, p := range positions {
		if ctx.Err() != nil {
			break
		}
		calls := findFleetCallees(ctx, repo, head, p.File, p.Line)
		byPos[p].Calls = calls.Status
		if calls.Status != "matched" && calls.Status != "no_calls" {
			c.gap("calls_" + calls.Status)
		}
		for _, fn := range calls.Targets {
			pos := changePosition{fn.File, fn.Line}
			if pos == p {
				continue
			}
			a := byPos[pos]
			if a == nil {
				if len(byPos) >= maxChangePositions {
					c.gap("position_limit")
					continue
				}
				a = &changeCandidate{changePosition: pos}
				byPos[pos] = a
				positions = append(positions, pos)
			}
			if !slices.Contains(a.Evidence, "callee") {
				a.Evidence = append(a.Evidence, "callee")
			}
			if !slices.Contains(a.Via, p) {
				a.Via = append(a.Via, p)
			}
		}
	}
	history := map[string]fleetTouches{}
	for _, p := range positions {
		if ctx.Err() != nil {
			break
		}
		a := byPos[p]
		a.Diff = compareFleetAnchor(ctx, repo, base, head, p.File, p.Line)
		a.History = fleetTouches{Status: "not_applicable"}
		switch a.Diff.Status {
		case "unavailable":
			c.gap("diff_unavailable")
		case "unchanged":
		default:
			if _, ok := history[p.File]; !ok {
				history[p.File] = fleetFileTouches(ctx, repo, base, head, p.File)
			}
			a.History = history[p.File]
			if a.History.Status != "complete" {
				c.gap("history_" + a.History.Status)
			}
		}
		a.classify(c.Rollout.Timing)
		c.Candidates = append(c.Candidates, *a)
	}
	slices.SortFunc(c.Candidates, func(a, b changeCandidate) int {
		return cmp.Or(cmp.Compare(changePriority(a.Priority), changePriority(b.Priority)), cmp.Compare(a.order(), b.order()), positionOrder(a.changePosition, b.changePosition))
	})
	c.Status = "compared"
	if len(c.Gaps) > 0 {
		c.Status = "partial"
		slices.Sort(c.Gaps)
	}
}
func changePriority(s string) int {
	switch s {
	case "first":
		return 0
	case "review":
		return 1
	default:
		return 2
	}
}

func (r fleetReport) hasChangeCandidates(service string) bool {
	return slices.ContainsFunc(r.Changes, func(c fleetChange) bool { return c.Rollout.Service == service && len(c.Candidates) > 0 })
}
func changeAdvice(next string) string {
	switch next {
	case "replay_both_builds":
		return "用相同的失败样本和成功对照分别回放两个版本。"
	case "confirm_execution":
		return "从同一请求的调用链确认是否经过这里，再对照两个版本。"
	case "compare_prior_failures":
		return "先比较上线前已有的错误类型和受影响请求，核对异常何时开始。"
	case "inspect_other_functions":
		return "该函数文本未变，检查文件内其他函数与调用关系。"
	case "inspect_dependencies":
		return "对照下游调用、配置与依赖版本。"
	default:
		return "补齐版本和源码证据，再核对位置。"
	}
}

func (r fleetReport) writeChanges(b *strings.Builder, markdown bool) {
	if len(r.Changes) == 0 {
		return
	}
	if markdown {
		b.WriteString("\n## 代码变更关联\n\n")
	}
	b.WriteString("文件提交只表示区间内触及该路径。静态分支和直接调用仍需验证，根因待确认。\n")
	for _, c := range r.Changes {
		v := c.Rollout
		fmt.Fprintf(b, "\n%s / %s · %s · %s · %s  %s → %s\n", v.Service, v.Source, v.DeployedAt.Format(time.RFC3339), v.Timing, c.Status, v.Base, v.Head)
		if v.Before != nil && v.After != nil {
			fmt.Fprintf(b, "\n发布前后相邻窗口的错误行 / 总行数为 %d/%d → %d/%d。\n", v.Before.Errors, v.Before.Lines, v.After.Errors, v.After.Lines)
		}
		if len(c.Gaps) > 0 {
			fmt.Fprintf(b, "\n证据缺口 %s\n", strings.Join(c.Gaps, ", "))
		}
		if len(c.Candidates) == 0 {
			fmt.Fprintln(b, "请核对部署摘要、版本历史和同一版本的代码位置。")
			continue
		}
		for _, a := range c.Candidates {
			fmt.Fprintf(b, "\n- %s  %s:%d  %s  %s  %s  核查 %s。%s\n", a.Priority, a.File, a.Line, a.Diff.Function, strings.Join(a.Evidence, "+"), a.Diff.Status, a.Next, changeAdvice(a.Next))
			for _, from := range a.Via {
				fmt.Fprintf(b, "  - 静态调用位置 %s:%d\n", from.File, from.Line)
			}
			if len(a.History.Commits) > 0 {
				fmt.Fprintf(b, "  - 文件提交（%s） %s\n", a.History.Status, strings.Join(a.History.Commits, ", "))
			}
		}
	}
}
