package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

type fleetInvestigation struct {
	Status       string             `json:"status"`
	Requested    []string           `json:"requested"`
	Rows         []fleetEvidence    `json:"rows"`
	Missing      []string           `json:"missing,omitempty"`
	Mismatch     []string           `json:"mismatch,omitempty"`
	Hypothesis   fleetHypothesis    `json:"hypothesis"`
	Alternatives []fleetHypothesis  `json:"alternatives,omitempty"`
	Targets      []fleetTargetCheck `json:"shared_targets,omitempty"`
}

// A keyword is scoped to a service, not a dependency instance. Surface
// counterexamples and missing evidence for each shared target separately.
type fleetTargetCheck struct {
	Kind          string   `json:"kind"`
	Target        string   `json:"target"`
	WithSignal    []string `json:"with_signal"`
	WithoutSignal []string `json:"without_signal"`
	Unknown       []string `json:"unknown"`
}

func compareFleetTargets(deps []fleetDependency, rows []fleetEvidence) []fleetTargetCheck {
	seen := map[string]fleetEvidence{}
	for _, v := range rows {
		seen[v.Service] = v
	}
	var checks []fleetTargetCheck
	for _, d := range deps {
		if len(d.Affected) < 2 {
			continue
		}
		c := fleetTargetCheck{d.Kind, d.Target, []string{}, []string{}, []string{}}
		for _, name := range d.Affected {
			v, ok := seen[name]
			switch {
			case !ok:
				c.Unknown = append(c.Unknown, name)
			case v.matches(d.Kind) > 0:
				c.WithSignal = append(c.WithSignal, name)
			default:
				c.WithoutSignal = append(c.WithoutSignal, name)
			}
		}
		checks = append(checks, c)
	}
	return checks
}

func (v fleetEvidence) matches(kind string) int {
	switch kind {
	case "mysql":
		return v.MySQL
	case "redis":
		return v.Redis
	case "mq":
		return v.MQ
	default:
		return -1
	}
}

type fleetInputs struct{ topology, file, collector string }

func (r *fleetReport) investigate(ctx context.Context, in fleetInputs, mode string, query fleetQuery) error {
	if in.topology != "" {
		edges, err := readExport(in.topology, readFleetTopology)
		if err != nil {
			return err
		}
		r.Topology, err = fleetTopologyFor(*r, edges)
		if err != nil {
			return err
		}
	}
	// Spend at most one model call. With an evidence source we plan a
	// hypothesis instead of paying separately to re-order generic checks.
	if in.file == "" && in.collector == "" {
		return r.diagnose(ctx, mode, query)
	}
	if err := r.diagnose(ctx, "off", nil); err != nil {
		return err
	}
	h, err := chooseFleetHypothesis(ctx, *r, r.Topology, mode, query)
	if err != nil {
		return err
	}
	a := &fleetInvestigation{Status: "skipped", Hypothesis: h, Requested: []string{}, Rows: []fleetEvidence{}}
	r.Investigation = a
	if h.Kind == "stop" {
		return nil
	}
	counts := map[string]int{}
	for _, s := range r.Services {
		if n := s.latestErrors(); n > 0 {
			a.Requested = append(a.Requested, s.Service)
			counts[s.Service] = n
		}
	}
	slices.Sort(a.Requested)
	if mode == "preview" && in.collector != "" {
		a.Status = "preview"
		return nil
	}
	req := fleetEvidenceRequest{1, r.End.Add(-time.Duration(r.Minutes) * time.Minute), r.End, a.Requested}
	rows, err := loadFleetEvidence(ctx, req, in.file, in.collector)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if in.file != "" {
			return err
		}
		a.Status = "unavailable"
		a.Hypothesis = verifyFleetHypothesis(h, nil, len(counts))
		a.Missing = slices.Clone(a.Requested)
		return nil
	}
	// Late writes, changed filters and mismatched exports may all change
	// the denominator. Never use such a row as a negative observation.
	for _, v := range rows {
		if counts[v.Service] == v.Errors {
			a.Rows = append(a.Rows, v)
		} else {
			a.Mismatch = append(a.Mismatch, v.Service)
		}
		delete(counts, v.Service)
	}
	for name := range counts {
		a.Missing = append(a.Missing, name)
	}
	slices.Sort(a.Missing)
	a.Status = "complete"
	if len(a.Rows) != len(a.Requested) {
		a.Status = "partial"
	}
	a.Hypothesis = verifyFleetHypothesis(h, a.Rows, len(a.Requested))
	// One bounded collection also tests competing explanations without
	// additional HTTP requests or repeated scans of the same log window.
	for _, k := range []string{"mysql", "redis", "mq"} {
		if k != h.Kind {
			alt := verifyFleetHypothesis(fleetHypothesis{Kind: k, Source: "rules"}, a.Rows, len(a.Requested))
			a.Alternatives = append(a.Alternatives, alt)
		}
	}
	a.Targets = compareFleetTargets(r.Topology, a.Rows)
	return nil
}

func (r fleetReport) writeInvestigation(b *strings.Builder) {
	for _, d := range r.Topology {
		fmt.Fprintf(b, "依赖 %s/%s  服务 %v  末窗报错 %v\n", d.Kind, d.Target, d.Services, d.Affected)
	}
	a := r.Investigation
	if a == nil {
		return
	}
	h := a.Hypothesis
	fmt.Fprintf(b, "补证 %s  错误总数一致 %d/%d  假设来源 %s  首查 %s\n", a.Status, len(a.Rows), len(a.Requested), h.Source, h.Kind)
	if len(a.Missing)+len(a.Mismatch) > 0 {
		fmt.Fprintf(b, "未取得 %v  错误总数不符 %v\n", a.Missing, a.Mismatch)
	}
	if h.Fallback != "" {
		fmt.Fprintf(b, "模型回退 %s\n", h.Fallback)
	}
	if h.Usage != nil {
		fmt.Fprintf(b, "模型用量 %d tokens\n", h.Usage.Total)
	}
	for _, m := range h.Preview {
		fmt.Fprintf(b, "假设预览 %s  %s\n", m.Role, m.Content)
	}
	fmt.Fprintf(b, "%s  %s  命中 %d 行  %s\n", h.Kind, h.Verdict, h.Matched, h.Limit)
	for _, alt := range a.Alternatives {
		fmt.Fprintf(b, "对照 %s  %s  命中 %d 行\n", alt.Kind, alt.Verdict, alt.Matched)
	}
	for _, t := range a.Targets {
		fmt.Fprintf(b, "共享 %s/%s  同类关键词命中 %v  未命中 %v  未核实 %v。关键词不能定位实例。\n", t.Kind, t.Target, t.WithSignal, t.WithoutSignal, t.Unknown)
	}
}
