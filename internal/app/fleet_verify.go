package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

type verifyPoint struct {
	Service, Source string
	Start           time.Time
	Minutes         int
	Window          *fleetWindow
}

type verification struct {
	Service       string              `json:"service"`
	Source        string              `json:"source"`
	End           time.Time           `json:"forecast_at"`
	Signal        string              `json:"signal"`
	Related       string              `json:"related_signal,omitempty"`
	Prediction    string              `json:"prediction"`
	Verdict       string              `json:"verdict"`
	Reason        string              `json:"reason"`
	Investigation verifyInvestigation `json:"investigation"`
	Memory        []incidentMatch     `json:"memory,omitempty"`
}

type verifyQuality struct {
	Reviews        int            `json:"reviews"`
	Duplicates     int            `json:"duplicate_reviews"`
	Gates          map[string]int `json:"gates"`
	Reservations   int            `json:"reservations"`
	ModelRuns      int            `json:"model_runs"`
	Valid          int            `json:"valid_responses"`
	Fallbacks      int            `json:"fallbacks"`
	UnknownUsage   int            `json:"unknown_usage"`
	Prompt         int64          `json:"prompt_tokens"`
	Completion     int64          `json:"completion_tokens"`
	Tokens         int64          `json:"known_tokens"`
	Predictions    int            `json:"predictions"`
	Verified       int            `json:"verified"`
	Supported      int            `json:"supported"`
	Contradicted   int            `json:"contradicted"`
	Unknown        int            `json:"unknown"`
	Reflections    int            `json:"reflections"`
	SupportRate    *float64       `json:"support_rate"`
	ValidRate      *float64       `json:"valid_response_rate"`
	ReflectionRate *float64       `json:"reflection_rate"`
}

func (q *verifyQuality) record(p fleetProposal) {
	q.Reviews++
	q.Gates[p.Gate]++
	if p.Gate == "reserved" {
		q.Reservations++
	}
	if p.Gate != "reserved" && p.Gate != "manual" {
		return
	}
	q.ModelRuns++
	if p.Source == "model" {
		q.Valid++
	} else {
		q.Fallbacks++
	}
	if p.Usage == nil {
		q.UnknownUsage++
		return
	}
	q.Prompt += int64(p.Usage.Prompt)
	q.Completion += int64(p.Usage.Completion)
	q.Tokens += int64(p.Usage.Total)
}

func verifyRatio(n, d int) *float64 {
	if d == 0 {
		return nil
	}
	x := float64(n) / float64(d)
	return &x
}

type verificationReport struct {
	Quality   verifyQuality   `json:"quality"`
	Results   []verification  `json:"results"`
	Incidents []fleetIncident `json:"incidents"`
	RootCause string          `json:"root_cause"`
}
type verifyOptions struct {
	dir, reviews, observations, checks, memory, environment string
	limit                                                   int
}

func (o verifyOptions) run(ctx context.Context) (verificationReport, error) {
	r := verificationReport{RootCause: "unknown", Results: []verification{}}
	t, items, dups, err := verifyInputs(ctx, o.dir, o.reviews)
	if err != nil {
		return r, err
	}
	points, err := t.points()
	if err != nil {
		return r, err
	}
	obs, err := readObservations(o.observations)
	if err != nil {
		return r, err
	}
	checks, err := loadVerifyChecks(o.checks)
	if err != nil {
		return r, err
	}
	memory, err := loadIncidentMemory(o.memory, o.environment)
	if err != nil {
		return r, err
	}
	r.Incidents = buildFleetIncidents(points)
	q := &r.Quality
	q.Gates = map[string]int{}
	q.Duplicates = dups
	for _, v := range items {
		if err := ctx.Err(); err != nil {
			return r, err
		}
		p := v.proposal
		q.record(p)
		if p.Prediction == "" {
			continue
		}
		a := v.before
		next := verifyPoint{a.Service, a.Source, v.end, t.minutes, t.data[verifyKey{a.Service, a.Source, v.end}]}
		current := t.data[verifyKey{a.Service, a.Source, a.Start}]
		verdict, reason := "unknown", "missing_origin"
		if a.Minutes == t.minutes && current != nil {
			if *current != *a.Window {
				return r, errDailyOverlap
			}
			verdict, reason = obs.verdict(v, next)
		}
		x := checks.investigate(a, next, p, verdict, o.limit)
		result := verification{Service: a.Service, Source: a.Source, End: v.end, Signal: p.Signal, Related: v.related, Prediction: p.Prediction, Verdict: verdict, Reason: reason, Investigation: x, Memory: memory.recall(a.Service, a.Source, p.Signal, v.end)}
		r.Results = append(r.Results, result)
		switch verdict {
		case "supported":
			q.Supported++
		case "contradicted":
			q.Contradicted++
		default:
			q.Unknown++
		}
		if x.Reflected {
			q.Reflections++
		}
	}
	q.Predictions = len(r.Results)
	q.Verified = q.Supported + q.Contradicted
	q.ValidRate = verifyRatio(q.Valid, q.ModelRuns)
	q.SupportRate = verifyRatio(q.Supported, q.Verified)
	q.ReflectionRate = verifyRatio(q.Reflections, q.Contradicted)
	return r, ctx.Err()
}

func fleetVerifyCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("fleet verify", flag.ContinueOnError)
	var o verifyOptions
	format := "json"
	singleString(fs, &o.dir, "dir", "同一环境的固定 fleet 窗口导出目录")
	singleString(fs, &o.reviews, "reviews", "一条复核流的完整 fleet JSON 报告目录")
	singleString(fs, &o.observations, "observations", "可选，独立信号与交集观测 JSON")
	singleString(fs, &o.checks, "checks", "可选，去重请求与重试汇总 JSON")
	singleString(fs, &o.memory, "memory", "可选，历史核实记录 JSON")
	singleString(fs, &o.environment, "environment", "历史记录的适用环境")
	steps := "3"
	singleString(fs, &steps, "max-steps", "单条预测的本地补查上限，1–3")
	singleString(fs, &format, "format", "json 或 markdown")
	if err := parseLocal(ctx, fs, args, out); err != nil {
		return err
	}
	if o.dir == "" || (steps != "1" && steps != "2" && steps != "3") || (format != "json" && format != "markdown") {
		return errors.New("请指定 fleet verify --dir，--max-steps 1–3，--format json 或 markdown")
	}
	o.limit = int(steps[0] - '0')
	r, err := o.run(ctx)
	if err != nil {
		return err
	}
	if format == "json" {
		return json.NewEncoder(out).Encode(r)
	}
	return r.markdown(out)
}

func verifyFraction(n, d int) string {
	if d == 0 {
		return "暂无样本"
	}
	return fmt.Sprintf("%d/%d", n, d)
}

func (r verificationReport) markdown(out io.Writer) error {
	var b strings.Builder
	q := r.Quality
	fmt.Fprintf(&b, "# 排查复盘 · 根因待确认\n\n复核 %d 份，重复 %d 份。预占 %d 次，模型有效返回 %s，回退 %d 次。已知用量 %d 词元（输入 %d，输出 %d），缺用量 %d 次。\n\n", q.Reviews, q.Duplicates, q.Reservations, verifyFraction(q.Valid, q.ModelRuns), q.Fallbacks, q.Tokens, q.Prompt, q.Completion, q.UnknownUsage)
	fmt.Fprintf(&b, "预测 %d 条，获支持 %s，反证 %d 条，无法判断 %d 条。提出替代假设 %s。\n", q.Predictions, verifyFraction(q.Supported, q.Verified), q.Contradicted, q.Unknown, verifyFraction(q.Reflections, q.Contradicted))
	for _, v := range r.Results {
		x := v.Investigation
		fmt.Fprintf(&b, "\n## %s / %s · %s\n\n%s %s → %s (%s)\n\n原假设 %s，停止原因 %s。\n", v.Service, v.Source, v.End.Format(time.RFC3339), v.Signal, v.Prediction, v.Verdict, v.Reason, x.Original, x.Stop)
		if x.Reflected {
			fmt.Fprintf(&b, "\n替代假设 %s，核查 %s，反证 %s。\n", x.Hypothesis, x.Check, x.Refute)
		}
		for _, step := range x.Steps {
			fmt.Fprintf(&b, "\n- %s → %s (%s)", step.Tool, step.Observation, step.Detail)
		}
		for _, m := range v.Memory {
			fmt.Fprintf(&b, "\n- 历史参考 %s v%d · %s / %s，核查 %s", m.ID, m.Revision, m.PastCause, m.Resolution, m.Check)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n## 错误行时间线\n")
	for _, s := range r.Incidents {
		fmt.Fprintf(&b, "\n- %s / %s · %s，恢复 %d 次，复发 %d 次", s.Service, s.Source, s.State, s.Recoveries, s.Recurrences)
		for _, e := range s.Timeline {
			fmt.Fprintf(&b, "\n  - %s %s", e.At.Format(time.RFC3339), e.State)
		}
	}
	_, err := io.WriteString(out, b.String()+"\n")
	return err
}
