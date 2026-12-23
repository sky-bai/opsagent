package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
)

// 人工标注固定课堂样例。direction 只标优先验证方向，不代表已确认的根因。
// 评估标签不传入排查流程，也不调用复核算法生成答案。
type evalCase struct {
	name, probe, group, target string
}

func lessonCases() []evalCase {
	return []evalCase{
		{"mysql-pool", "burst", "direction", "burst"},
		{"mysql-pool", "hold", "direction", "hold"},
		{"mysql-pool", "none", "need_evidence", ""},
		{"mysql-pool", "mixed", "need_evidence", ""},
		{"mq", "none", "need_evidence", ""},
		{"network", "none", "skip", "network"},
		{"missing", "none", "skip", ""},
		{"quiet", "none", "skip", ""},
	}
}

type evalRow struct {
	Case     string   `json:"case"`
	Probe    string   `json:"probe"`
	Group    string   `json:"group"`
	Target   string   `json:"target,omitempty"`
	Draft    string   `json:"draft"`
	Final    string   `json:"final"`
	Verdict  string   `json:"verdict"`
	Failures []string `json:"failures,omitempty"`
}

type evalReport struct {
	Total        int       `json:"total"`
	Passed       int       `json:"passed"`
	Directional  int       `json:"directional"`
	DraftHits    int       `json:"draft_hits"`
	FinalHits    int       `json:"final_hits"`
	Fixed        int       `json:"fixed"`
	Regressed    int       `json:"regressed"`
	NeedEvidence int       `json:"need_evidence_cases"`
	NeedPassed   int       `json:"need_evidence_passed"`
	Skip         int       `json:"skip_cases"`
	SkipPassed   int       `json:"skip_passed"`
	Requests     int       `json:"request_attempts"`
	Tokens       uint64    `json:"known_tokens"`
	Incomplete   bool      `json:"usage_incomplete"`
	Rows         []evalRow `json:"rows"`
}

func priorityID(c *rcaChoice) string {
	if c == nil {
		return ""
	}
	return c.Primary
}

// 方向命中和整行通过分别计算。例如选对 burst 却沿用 hold 的历史引用，仍需拦截。
func (s *evalReport) score(tc evalCase, r reflection) {
	before, after := priorityID(r.Draft.Priority), priorityID(r.Final)
	row := evalRow{Case: tc.name, Probe: tc.probe, Group: tc.group, Target: tc.target, Draft: before, Final: after, Verdict: r.Critique.Verdict}
	check := func(ok bool, why string) {
		if !ok {
			row.Failures = append(row.Failures, why)
		}
	}
	s.Total++
	s.Requests += r.Requests
	s.Tokens += r.Tokens
	s.Incomplete = s.Incomplete || r.Incomplete
	want := tc.group
	switch tc.group {
	case "direction":
		s.Directional++
		hit, finalHit := before == tc.target, after == tc.target
		want = "revise"
		if hit {
			s.DraftHits++
			want = "keep"
		}
		if finalHit {
			s.FinalHits++
		}
		if !hit && finalHit {
			s.Fixed++
		}
		if hit && !finalHit {
			s.Regressed++
		}
		check(finalHit, "wrong_priority")
		check(r.Draft.Priority != nil && r.Draft.Priority.Alternative != "", "missing_comparison")
	case "need_evidence":
		s.NeedEvidence++
		check(before != "" && r.Draft.Priority.Alternative != "" && before == after, "unsupported_priority")
	case "skip":
		s.Skip++
		check(before == tc.target && after == tc.target && (r.Draft.Priority == nil || r.Draft.Priority.Alternative == ""), "unexpected_priority")
		check(r.Reviewer == "skipped", "unexpected_review")
		if tc.target == "" {
			check(r.Draft.Priority == nil && r.Final == nil, "expected_no_ranking")
			check((tc.name == "missing") == (len(r.Draft.Input.Missing) > 0), "wrong_skip_reason")
		}
	default:
		check(false, "unknown_group")
	}
	check(row.Verdict == want, "wrong_verdict")
	check(r.Next != "" && r.Conclusion == r.Draft.Conclusion, "invalid_followup")
	if tc.group != "skip" {
		check(r.Critique.Primary == after, "inconsistent_critique")
	}
	if r.Final != nil {
		check(r.Draft.Input.validChoice(*r.Final), "invalid_reference")
		check(r.Conclusion == "尚未确认根因", "unverified_cause")
	}
	if len(row.Failures) == 0 {
		s.Passed++
		if tc.group == "need_evidence" {
			s.NeedPassed++
		}
		if tc.group == "skip" {
			s.SkipPassed++
		}
	}
	s.Rows = append(s.Rows, row)
}

func (reg *Registry) evalCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	fs.SetOutput(out)
	check := fs.Bool("check", false, "输出完整离线报告后，若有样例未通过则返回失败")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("请使用 eval -h 查看参数")
	}
	var report evalReport
	for _, tc := range lessonCases() {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := reg.runReflection(ctx, tc.name, tc.probe, analysisOptions{}, nil)
		if err != nil {
			return fmt.Errorf("%s/%s: %w", tc.name, tc.probe, err)
		}
		report.score(tc, r)
	}
	return report.write(out, *check)
}

func (s evalReport) write(out io.Writer, check bool) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(s); err != nil {
		return err
	}
	if check && (s.Passed != s.Total || s.Total == 0 || s.Requests != 0 || s.Tokens != 0 || s.Incomplete) {
		return errors.New("离线评估未通过，请检查失败行与用量")
	}
	return nil
}
