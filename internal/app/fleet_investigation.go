package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

type fleetInvestigation struct {
	Signals      map[string]int     `json:"matched_services,omitempty"`
	Followups    []fleetHypothesis  `json:"followups,omitempty"`
	Stop         string             `json:"stop,omitempty"`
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

type fleetInputs struct {
	signals, state                            string
	trends, propose, auto, adaptive           bool
	sites, confidence, bug                    bool
	events, followFile, followCollector       string
	depth                                     int
	traces                                    string
	inventory                                 string
	changes, deployments, requests            string
	repair                                    bool
	evidenceFirst                             bool
	topology, file, collector                 string
	metadata, frames, repo, book, environment string
	rounds                                    int
}

func (r *fleetReport) investigate(ctx context.Context, in fleetInputs, mode string, query fleetQuery) error {
	var edges []fleetEdge
	var err error
	if in.topology != "" {
		edges, err = readExport(in.topology, readFleetTopology)
		if err != nil {
			return err
		}
	}
	if in.metadata != "" {
		r.Discovered, err = discoverFleet(in.metadata, *r)
		if err != nil {
			return err
		}
		edges = combineFleetEdges(edges, r.Discovered)
	}
	r.Topology, err = fleetTopologyFor(*r, edges)
	if err != nil {
		return err
	}
	if in.inventory != "" {
		r.Inventory, err = inspectFleetInventory(*r, in.inventory)
		if err != nil {
			return err
		}
	}
	if r.Inventory != nil {
		r.Gaps = discoverFleetGaps(*r)
	}
	if in.requests != "" {
		var sample fleetRequestExport
		r.RequestChecks, err = loadFleetSamples(*r, in.requests, &r.Outcomes, &sample)
		if err != nil {
			return err
		}
		r.Business, err = inspectFleetBusiness(ctx, sample, in.repo)
		if err != nil {
			return err
		}
		if in.traces != "" {
			r.Traces, err = inspectFleetTraces(*r, sample, in.traces)
		}
		if err != nil {
			return err
		}
	}
	if in.deployments != "" {
		r.Versions, err = resolveFleetVersions(ctx, *r, in.deployments, in.repo)
		if err != nil {
			return err
		}
	}
	if in.frames != "" {
		if in.deployments != "" {
			r.Locations, err = locateVersionedFleetCode(ctx, *r, in.frames, in.repo, r.Versions)
		} else {
			r.Locations, err = locateFleetCode(ctx, *r, in.frames, in.repo)
		}
		if err != nil {
			return err
		}
	}
	var book *casebook
	if in.book != "" {
		if !alertLabel.MatchString(in.environment) {
			return errCasebook
		}
		book, err = readCasebook(in.book)
		if err != nil {
			return err
		}
	}
	if in.events != "" {
		r.Clusters, err = clusterFleet(*r, in.events)
		if err != nil {
			return err
		}
	}
	if in.sites {
		r.Sites, err = locateFleetSites(ctx, *r, in.repo)
		if err != nil {
			return err
		}
	}
	if in.changes != "" {
		r.Changes, err = correlateFleetChanges(ctx, *r, in.changes, in.repo)
		if err != nil {
			return err
		}
	}
	if in.depth > 0 {
		r.Follow, err = followFleet(ctx, *r, in.followFile, in.followCollector, in.depth, mode == "preview")
		if err != nil {
			return err
		}
	}
	if in.signals != "" {
		r.Patterns, err = analyzeFleetPatterns(*r, in.signals)
		if err != nil {
			return err
		}
	}
	if in.trends || in.propose {
		r.Trends = analyzeFleetTrends(*r)
	}
	checksMode := mode
	// One paid path per invocation. Preserve preview semantics for collectors.
	if in.propose {
		if mode == "preview" && in.collector != "" {
			return errors.New("预览业务假设时请使用本地 --evidence 文件")
		}
		checksMode = "off"
	}
	if err := r.runFleetChecks(ctx, in, checksMode, query); err != nil {
		return err
	}
	if in.propose && (r.Burst == nil || r.Burst.Peak == nil) {
		r.Proposal, err = proposeFleet(ctx, *r, in, mode, query, time.Now().UTC())
		if err != nil {
			return err
		}
	}
	if book != nil {
		r.History = matchFleetCases(*r, book, in.environment)
	}
	if in.repair || in.bug {
		r.Repairs = suggestFleetRepairs(*r)
	}
	if in.confidence || in.bug {
		r.Confidence = assessFleet(*r)
	}
	if in.bug {
		r.BugReport = renderFleetBug(*r)
	}
	return ctx.Err()
}

func (r *fleetReport) runFleetChecks(ctx context.Context, in fleetInputs, mode string, query fleetQuery) error {
	// With an evidence source we plan a
	// hypothesis instead of paying separately to re-order generic checks.
	if in.file == "" && in.collector == "" {
		return r.diagnose(ctx, mode, query)
	}
	if err := r.diagnose(ctx, "off", nil); err != nil {
		return err
	}
	firstMode := mode
	if in.evidenceFirst && mode != "preview" {
		firstMode = "off"
	}
	h, err := chooseFleetHypothesis(ctx, *r, r.Topology, firstMode, query)
	if err != nil {
		return err
	}
	a := &fleetInvestigation{Status: "skipped", Hypothesis: h, Requested: []string{}, Rows: []fleetEvidence{}}
	r.Investigation = a
	if h.Kind == "stop" {
		a.Stop = "no_errors"
		if h.Source == "model" {
			a.Stop = "model_stop"
		}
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
		a.Stop = "preview"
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
		a.Stop = "unavailable"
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
	if in.evidenceFirst && a.Status == "complete" {
		a.Signals = map[string]int{"mysql": 0, "redis": 0, "mq": 0}
		for _, v := range a.Rows {
			for kind := range a.Signals {
				if v.matches(kind) > 0 {
					a.Signals[kind]++
				}
			}
		}
		h, err = chooseFleetHypothesis(ctx, *r, r.Topology, mode, query)
		if err != nil {
			return err
		}
		if h.Kind == "stop" {
			h.Limit = "补证已完成，模型未选择核查方向。保留各类别的本地观测。"
		}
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
	return r.followFleet(ctx, in.rounds, mode, query)
}

func (r fleetReport) writeInvestigation(b *strings.Builder) {
	r.writeChanges(b, false)
	for _, e := range r.Discovered {
		fmt.Fprintf(b, "发现 %s  %s/%s\n", e.Service, e.Kind, e.Target)
	}
	for _, l := range r.Locations {
		fmt.Fprintf(b, "代码候选 %s  %s:%d  %s  %s  %s\n", l.Service, l.File, l.Line, l.Status, l.Function, l.Commit)
	}
	for _, c := range r.History {
		fmt.Fprintf(b, "历史线索 %s  %s  %s\n", c.Service, c.ID, c.NextCheck)
	}
	for _, d := range r.Topology {
		fmt.Fprintf(b, "依赖 %s/%s  服务 %v  末窗报错 %v\n", d.Kind, d.Target, d.Services, d.Affected)
	}
	a := r.Investigation
	if a == nil {
		return
	}
	h := a.Hypothesis
	if len(a.Signals) > 0 {
		fmt.Fprintf(b, "关键词命中服务数 mysql=%d redis=%d mq=%d，不能确认实例故障。\n", a.Signals["mysql"], a.Signals["redis"], a.Signals["mq"])
	}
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
	for i, next := range a.Followups {
		fmt.Fprintf(b, "第 %d 轮 %s  %s  %s  命中 %d 行  %s\n", i+2, next.Source, next.Kind, next.Verdict, next.Matched, next.Limit)
		if next.Fallback != "" {
			fmt.Fprintf(b, "模型回退 %s\n", next.Fallback)
		}
		if next.Usage != nil {
			fmt.Fprintf(b, "模型用量 %d tokens\n", next.Usage.Total)
		}
		for _, m := range next.Preview {
			fmt.Fprintf(b, "后续预览 %s  %s\n", m.Role, m.Content)
		}
	}
	fmt.Fprintf(b, "停止原因 %s\n", a.Stop)
	for _, alt := range a.Alternatives {
		fmt.Fprintf(b, "对照 %s  %s  命中 %d 行\n", alt.Kind, alt.Verdict, alt.Matched)
	}
	for _, t := range a.Targets {
		fmt.Fprintf(b, "共享 %s/%s  同类关键词命中 %v  未命中 %v  未核实 %v。关键词不能定位实例。\n", t.Kind, t.Target, t.WithSignal, t.WithoutSignal, t.Unknown)
	}
}
