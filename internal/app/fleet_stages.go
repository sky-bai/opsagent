package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"go/token"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type stageSpec struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	File     string `json:"file"`
	Function string `json:"function"`
	Line     int    `json:"line"`
}

type stageResult struct {
	Label  string      `json:"label"`
	Timing stageMetric `json:"timing"`
	Source stageSource `json:"source"`
}

type stageReport struct {
	EntrySource     string           `json:"entry_status,omitempty"`
	EntryFunction   string           `json:"entry_function,omitempty"`
	EntryPurpose    string           `json:"entry_purpose_zh,omitempty"`
	SecondOperation string           `json:"second_operation,omitempty"`
	Comparison      *stageComparison `json:"comparison,omitempty"`
	Status          string           `json:"status"`
	Cohort          int              `json:"cohort"`
	Complete        int              `json:"complete"`
	Longest         string           `json:"longest,omitempty"`
	EntryMedian     float64          `json:"entry_median_ms,omitempty"`
	Dominant        int              `json:"rpc_at_least_90pct"`
	Timed           int              `json:"rpc_pairs"`
	Results         []stageResult    `json:"stages,omitempty"`
	Follow          string           `json:"follow_up,omitempty"`
	CommitSamples   int              `json:"commit_error_samples,omitempty"`
	CommitMax       float64          `json:"commit_error_max_ms,omitempty"`
	specs           []stageSpec
}

var stageLabel = regexp.MustCompile(`^[\p{Han}A-Za-z0-9 （）-]{1,40}$`)

func (c burstConfig) validStages() bool {
	if len(c.Stages) == 0 {
		return true
	}
	if c.Chain == nil || len(c.Stages) < 2 || len(c.Stages) > 8 {
		return false
	}
	seen := map[string]bool{}
	for _, s := range c.Stages {
		if stageChange(s.ID) == "" || seen[s.ID] || !stageLabel.MatchString(s.Label) || !purposeChinese.MatchString(s.Label) ||
			!fleetGoPath.MatchString(s.File) || len(s.File) > 256 || s.Line < 1 || s.Line > 999999 || !token.IsIdentifier(s.Function) || len(s.Function) > 128 {
			return false
		}
		seen[s.ID] = true
	}
	return true
}

// Construct the cohort from the same log predicates as the paired probe.
// Do not collect identifiers even when a stage is missing. A comparison
// requires exactly one slow entry and one error at each approved site.
func (p deadlineChain) stageBase(entry, extra string) string {
	e := "service:=" + strconv.Quote(entry)
	slow := e + " AND latency_ms:range[1500,86400000]"
	target := slow + " AND uri:~" + strconv.Quote("^"+regexp.QuoteMeta(p.Path)+"(?:[?#]|$)")
	site := func(f string) string { return e + " AND caller:=" + strconv.Quote(f) + " AND " + callerDeadline }
	a, b := site(p.First), site(p.Second)
	return `traceid:~"^[a-zA-Z0-9_.-]{8,128}$" AND NOT traceid:~"^[0_.-]+$" AND ((` + slow + ") OR (" + a + ") OR (" + b + ") OR (" + extra + ")) | stats by (traceid) " +
		fmt.Sprintf("count() if (%s) as sc, count() if (%s) as target, count() if (%s) as ac, count() if (%s) as bc", slow, target, a, b)
}

const uniqueChain = " | filter sc:=1 AND target:=1 AND ac:=1 AND bc:=1"

// Compare actual per-request durations inside the store. Quantiles are
// descriptive only. No subtraction of independent medians or host clocks.
func (c burstConfig) stageQuery() string {
	p := c.Chain
	server := "service:=" + strconv.Quote(p.RPCService)
	method := "method:=" + strconv.Quote(p.Method)
	var aggs, conditions, math, final []string
	q := p.stageBase(c.Service, server+" AND "+method)
	rpc := server + " AND " + method
	aggs = append(aggs, `max(latency_ms) if (service:=`+strconv.Quote(c.Service)+" AND latency_ms:range[1500,86400000]) as totalms",
		"count() if ("+rpc+` AND _msg:="GRPC request") as starts`,
		"count() if ("+rpc+` AND _msg:="GRPC response") as ends`,
		"max(duration) if ("+rpc+` AND _msg:="GRPC response") as dur`)
	math = append(math, "dur - totalms * 0.9 as margin")
	measured := "starts:=1 AND ends:=1 AND dur:range[0,86400000]"
	final = append(final, "count() as cohort", "quantile(0.5,totalms) as total", "count() if ("+measured+") as timed", "count() if ("+measured+" AND margin:>=0) as dominant")
	for i, s := range c.Stages {
		pred := rpc + " AND business_stage:=" + strconv.Quote(s.ID)
		aggs = append(aggs, fmt.Sprintf("count() if (%s) as n%d, max(stage_ms) if (%s) as v%d", pred, i, pred, i))
		valid := fmt.Sprintf("n%d:=1 AND v%d:range[0,86400000]", i, i)
		conditions = append(conditions, valid)
		final = append(final, fmt.Sprintf("count() if (%s) as samples%d, quantile(0.5,v%d) if (%s) as median%d, quantile(0.95,v%d) if (%s) as p95%d", measured+" AND "+valid, i, i, measured+" AND "+valid, i, i, measured+" AND "+valid, i))
	}
	complete := measured + " AND " + strings.Join(conditions, " AND ")
	final = append(final, "count() if ("+complete+") as complete")
	for i := range c.Stages {
		wins := []string{complete}
		for j := range c.Stages {
			if i == j {
				continue
			}
			if i < j {
				math = append(math, fmt.Sprintf("v%d - v%d as diff%d%d", i, j, i, j))
				wins = append(wins, fmt.Sprintf("diff%d%d:>0", i, j))
			} else {
				wins = append(wins, fmt.Sprintf("diff%d%d:<0", j, i))
			}
		}
		final = append(final, fmt.Sprintf("count() if (%s) as wins%d", strings.Join(wins, " AND "), i))
	}
	return q + ", " + strings.Join(aggs, ", ") + uniqueChain + " | math " + strings.Join(math, ", ") + " | stats " + strings.Join(final, ", ")
}

// A failed COMMIT statement is a narrower observation than a full commit
// stage. It cannot fill a missing stage or participate in the ranking.
func (p deadlineChain) commitQuery(entry string) string {
	pred := "service:=" + strconv.Quote(p.RPCService) + ` AND _msg:="query error" AND sql:~"(?i)^commit" AND error:~"(?i)timeout|deadline exceeded"`
	return p.stageBase(entry, pred) + ", count() if (" + pred + ") as commits, max(elapsed) if (" + pred + ") as ms" + uniqueChain +
		" | stats count() as cohort, count() if (commits:>0) as errors, count() if (commits:=1 AND ms:range[0,86400000]) as measured, max(ms) if (commits:=1 AND ms:range[0,86400000]) as longest"
}

func stageValues(raw []byte) map[string]string {
	var row map[string]string
	if len(raw) > 4096 || bytes.Count(raw, []byte("\n")) != 1 || !bytes.HasSuffix(raw, []byte("\n")) || decodePolicy(raw, &row) != nil {
		return nil
	}
	return row
}
func takeStageValue(row map[string]string, key string) string {
	val := row[key]
	delete(row, key)
	return val
}
func stageMillis(s string, n int) (float64, bool) {
	if n == 0 {
		return 0, s == "" || s == "NaN"
	}
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil && burstDecimal.MatchString(s) && v <= 86400000
}
func decodeStages(raw []byte, specs []stageSpec, chain *chainReport) (*stageReport, bool) {
	row := stageValues(raw)
	size := chain.Pair.Unique
	n, ok := callerCount(takeStageValue(row, "cohort"), size)
	if !ok || n != size || n == 0 {
		return nil, false
	}
	timed, ok := callerCount(takeStageValue(row, "timed"), n)
	if !ok || timed != chain.RPC.Measured {
		return nil, false
	}
	dominant, ok := callerCount(takeStageValue(row, "dominant"), timed)
	if !ok {
		return nil, false
	}
	total, ok := stageMillis(takeStageValue(row, "total"), n)
	if !ok || total < 1500 {
		return nil, false
	}
	complete := takeStageValue(row, "complete")
	common, ok := callerCount(complete, n)
	if !ok {
		return nil, false
	}
	var normalized bytes.Buffer
	enc := json.NewEncoder(&normalized)
	for i, s := range specs {
		fields := map[string]string{"id": s.ID, "complete": complete}
		for _, k := range []string{"samples", "median", "p95", "wins"} {
			fields[k] = takeStageValue(row, k+strconv.Itoa(i))
		}
		if fields["samples"] == "0" {
			_, m := stageMillis(fields["median"], 0)
			_, q := stageMillis(fields["p95"], 0)
			if !m || !q || fields["wins"] != "0" || common != 0 {
				return nil, false
			}
			continue
		}
		if enc.Encode(fields) != nil {
			return nil, false
		}
	}
	if len(row) != 0 {
		return nil, false
	}
	metrics, matched, winner, ok := parseStageMetrics(normalized.Bytes(), specs, timed)
	if !ok || matched != common {
		return nil, false
	}
	r := &stageReport{Status: "insufficient", Cohort: n, Complete: matched, Longest: winner, Timed: timed, Dominant: dominant, EntryMedian: total, specs: specs}
	if winner != "" {
		r.Status = "candidate"
	} else if matched >= 5 {
		r.Status = "no_majority"
	}
	for i, m := range metrics {
		r.Results = append(r.Results, stageResult{Label: specs[i].Label, Timing: m})
	}
	return r, true
}

func (b *burstReport) probeStages(ctx context.Context, c burstConfig, read burstRead) bool {
	if len(c.Stages) == 0 {
		return true
	}
	d := b.Chain
	budget, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	fetch := func(kind, q string) []byte {
		if budget.Err() != nil {
			return nil
		}
		key := fmt.Sprintf("chain_%s_%x", kind, sha256.Sum256([]byte(fmt.Sprintf("%v %s", *c.Chain, q))))
		b.Reads++
		d.Steps = append(d.Steps, kind)
		raw, err := read(budget, probeRequest{c.Source, key, b.Peak.Start, b.Peak.End, 2, q})
		if err != nil || budget.Err() != nil {
			return nil
		}
		return raw
	}
	report, ok := decodeStages(fetch("stages", c.stageQuery()), c.Stages, d)
	if !ok {
		d.Stages = &stageReport{Status: "unavailable"}
		return false
	}
	d.Stages = report
	if report.Longest != "" && d.RPC.Control > 0 {
		report.Follow = "partial"
		row := stageValues(fetch("details", c.Chain.comparisonQuery(c.Service, report.Longest)))
		n, ok := callerCount(takeStageValue(row, "samples"), d.RPC.Control)
		if !ok || takeStageValue(row, "controls") != strconv.Itoa(d.RPC.Control) {
			return false
		}
		median, ok := stageMillis(takeStageValue(row, "median"), n)
		if !ok || len(row) != 0 {
			return false
		}
		report.Comparison = &stageComparison{n, median}
		report.Follow = "compare_winner"
		return true
	}
	if report.Longest != "" || d.DB.CommitTimeout == 0 {
		return true
	}
	report.Follow = "partial"
	row := stageValues(fetch("details", c.Chain.commitQuery(c.Service)))
	if takeStageValue(row, "cohort") != strconv.Itoa(report.Cohort) || takeStageValue(row, "errors") != strconv.Itoa(d.DB.CommitTimeout) {
		return false
	}
	n, ok := callerCount(takeStageValue(row, "measured"), d.DB.CommitTimeout)
	if !ok {
		return false
	}
	ms, ok := stageMillis(takeStageValue(row, "longest"), n)
	if !ok || len(row) > 0 {
		return false
	}
	report.CommitSamples, report.CommitMax, report.Follow = n, ms, "commit_errors"
	return true
}

type stageComparison struct {
	Samples int     `json:"samples"`
	Median  float64 `json:"median_ms"`
}

// Only compare the winning stage with slow requests that timed out at the
// second site alone. This control is not a healthy baseline.
func (p deadlineChain) comparisonQuery(entry, id string) string {
	rpc := "service:=" + strconv.Quote(p.RPCService) + " AND method:=" + strconv.Quote(p.Method)
	stage := rpc + " AND business_stage:=" + strconv.Quote(id)
	return p.stageBase(entry, rpc) +
		", count() if (" + rpc + ` AND _msg:="GRPC request") as starts, count() if (` + rpc + ` AND _msg:="GRPC response") as ends, max(duration) if (` + rpc + ` AND _msg:="GRPC response") as dur` +
		", count() if (" + stage + ") as n, max(stage_ms) if (" + stage + ") as ms" +
		" | filter sc:=1 AND target:=1 AND ac:=0 AND bc:=1 AND starts:=1 AND ends:=1 AND dur:range[0,86400000]" +
		" | stats count() as controls, count() if (n:=1 AND ms:range[0,86400000]) as samples, quantile(0.5,ms) if (n:=1 AND ms:range[0,86400000]) as median"
}

func (d *chainReport) resolveStages(ctx context.Context, repo string, versions []fleetVersion, entry string, code *burstCallers) {
	if d == nil || d.Stages == nil || len(d.Stages.specs) == 0 {
		return
	}
	if code != nil {
		for _, site := range code.Sites {
			if site.Caller != d.Second || site.Location.Service != entry {
				continue
			}
			for _, m := range site.Matches {
				if m.Path == d.Path && m.Signal == "deadline" {
					d.Stages.EntrySource = site.Location.Status
					d.Stages.EntryFunction = site.Location.Function
					d.Stages.EntryPurpose = site.Purpose
					d.Stages.SecondOperation = site.Operation
					break
				}
			}
		}
	}
	for i, v := range resolveStageSources(ctx, repo, versions, d.Service, d.Stages.specs) {
		d.Stages.Results[i].Source = v
	}
}

func (d *chainReport) stageText() string {
	r := d.Stages
	if r == nil {
		return ""
	}
	if r.Status == "unavailable" {
		return "业务分段计时不可用，无法判断最慢环节。\n"
	}
	var out strings.Builder
	fmt.Fprintf(&out, "业务链路 · %s", d.Path)
	if r.EntryFunction != "" {
		if r.EntrySource == "tag_candidate" {
			out.WriteString(" · 候选函数 ")
		} else {
			out.WriteString(" · ")
		}
		out.WriteString(r.EntryFunction)
	}
	if r.EntryPurpose != "" {
		fmt.Fprintf(&out, "（%s）", r.EntryPurpose)
	}
	fmt.Fprintf(&out, " · %d 个请求，入口耗时中位数 %.2f 毫秒\n", r.Cohort, r.EntryMedian)
	fmt.Fprintf(&out, "├─ 第一步 %s · 服务端中位数 %.2f 毫秒，%d/%d 个占入口用时至少 90%%\n", d.Method, d.RPC.Median, r.Dominant, r.Timed)
	for i, s := range r.Results {
		t := s.Timing
		branch := "├─"
		if i == len(r.Results)-1 {
			branch = "└─"
		}
		fmt.Fprintf(&out, "│  %s %s · ", branch, s.Label)
		if t.Samples > 0 {
			fmt.Fprintf(&out, "中位数 %.2f 毫秒，P95 %.2f 毫秒（%d 个）", t.Median, t.P95, t.Samples)
		} else {
			out.WriteString("缺少独立计时")
		}
		if v := s.Source; v.Function != "" {
			fmt.Fprintf(&out, " · %s:%d %s [%s]", v.File, v.Line, v.Function, v.Status)
		}
		out.WriteByte('\n')
	}
	out.WriteString("└─ 第二步")
	if r.SecondOperation != "" {
		fmt.Fprintf(&out, " %s", r.SecondOperation)
	}
	out.WriteString(" · 入口记录超时，未取得独立服务端用时\n")
	if r.Longest == "" {
		fmt.Fprintf(&out, "完整分段 %d/%d，无法确认内部最慢环节。\n", r.Complete, r.Cohort)
	}
	if r.Follow == "commit_errors" {
		fmt.Fprintf(&out, "另查提交超时报错，%d 个有语句耗时", r.CommitSamples)
		if r.CommitSamples > 0 {
			fmt.Fprintf(&out, "，最长 %.2f 毫秒", r.CommitMax)
		}
		out.WriteString("。不代表完整提交阶段。\n")
	} else if r.Follow == "partial" {
		out.WriteString("进一步补查未完成。\n")
	}
	for _, s := range r.Results {
		if r.Longest != "" {
			if s.Timing.ID != r.Longest {
				continue
			}
			fmt.Fprintf(&out, "最慢环节候选 · %s（%d/%d 个完整请求中唯一最长）\n", s.Label, s.Timing.Wins, r.Complete)
			if v := r.Comparison; v != nil {
				if v.Samples > 0 {
					fmt.Fprintf(&out, "仅第二处超时的慢请求中，该环节中位数 %.2f 毫秒（%d 个）。\n", v.Median, v.Samples)
				} else {
					out.WriteString("对照组未取得同环节计时。\n")
				}
			}
		}
		if s.Source.Change != "" {
			fmt.Fprintf(&out, "建议 · %s · %s\n", s.Label, s.Source.Change)
		}
	}
	return out.String()
}
