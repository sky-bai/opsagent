package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"testing"
)

func TestEvaluationOffline(t *testing.T) {
	var buf bytes.Buffer
	if err := cli(context.Background(), []string{"eval", "-check"}, &buf); err != nil {
		t.Fatal(err)
	}
	var s evalReport
	if err := json.Unmarshal(buf.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if len(s.Rows) != 8 || s.Total != 8 || s.Passed != 8 || s.Directional != 2 || s.DraftHits != 1 || s.FinalHits != 2 || s.Fixed != 1 || s.Regressed != 0 ||
		s.NeedEvidence != 3 || s.NeedPassed != 3 || s.Skip != 3 || s.SkipPassed != 3 || s.Requests != 0 || s.Tokens != 0 || s.Incomplete {
		t.Fatal(buf.String())
	}
	seen := map[string]bool{}
	for _, row := range s.Rows {
		key := row.Case + "/" + row.Probe
		if seen[key] || len(row.Failures) > 0 {
			t.Fatal(row)
		}
		seen[key] = true
		t.Log(key, row.Draft, row.Verdict, row.Final)
	}
}

// 故意让两组都返回 burst。即使总命中数不变，也要看到一例纠正和一例退步。
func TestEvaluationRegression(t *testing.T) {
	burst := reflectOutput(t, nil, "-probe", "burst")
	hold := reflectOutput(t, nil, "-probe", "hold")
	var s evalReport
	s.score(evalCase{"mysql-pool", "burst", "direction", "burst"}, burst)
	hold.Final, hold.Critique, hold.Next = burst.Final, burst.Critique, burst.Next
	s.score(evalCase{"mysql-pool", "hold", "direction", "hold"}, hold)
	if s.DraftHits != 1 || s.FinalHits != 1 || s.Fixed != 1 || s.Regressed != 1 || s.Passed != 1 || !slices.Contains(s.Rows[1].Failures, "wrong_priority") {
		t.Fatal(s)
	}
	var buf bytes.Buffer
	if s.write(&buf, true) == nil || !json.Valid(buf.Bytes()) || s.write(io.Discard, false) != nil {
		t.Fatal(buf.String())
	}
	t.Log("draft_hits", s.DraftHits, "final_hits", s.FinalHits, "fixed", s.Fixed, "regressed", s.Regressed)
}

func TestEvaluationChecksBeyondDirection(t *testing.T) {
	r := reflectOutput(t, nil, "-probe", "burst")
	r.Final.Incident = "incident-007"
	var s evalReport
	s.score(evalCase{"mysql-pool", "burst", "direction", "burst"}, r)
	mixed := reflectOutput(t, nil, "-probe", "mixed")
	mixed.Critique.Verdict = "keep"
	s.score(evalCase{"mysql-pool", "mixed", "need_evidence", ""}, mixed)
	q := reflectOutput(t, nil, "-case", "quiet")
	q.Final = r.Final
	s.score(evalCase{"quiet", "none", "skip", ""}, q)
	if s.Directional != 1 || s.FinalHits != 1 || s.Passed != 0 || s.NeedPassed != 0 || s.SkipPassed != 0 {
		t.Fatal(s)
	}
	for i, why := range []string{"invalid_reference", "wrong_verdict", "unexpected_priority"} {
		if !slices.Contains(s.Rows[i].Failures, why) {
			t.Fatal(s.Rows[i])
		}
	}
}

func TestEvaluationGateAndCLI(t *testing.T) {
	for _, s := range []evalReport{{}, {Passed: 1, Total: 1, Requests: 1}, {Passed: 1, Total: 1, Tokens: 1}, {Passed: 1, Total: 1, Incomplete: true}} {
		if s.write(io.Discard, true) == nil {
			t.Fatal(s)
		}
	}
	for _, arg := range []string{"-live", "-file", "extra"} {
		if cli(context.Background(), []string{"eval", arg}, io.Discard) == nil {
			t.Fatal(arg)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(cli(ctx, []string{"eval"}, io.Discard), context.Canceled) {
		t.Fatal("未响应取消")
	}
}
