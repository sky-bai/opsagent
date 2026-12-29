package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

const fleetFollowBudget = 32

var errFleetFollow = errors.New("请检查递归补查的末窗、失败请求、已核对服务关系、计数及采集器，深度 1–4，每份响应上限 256 KiB")

type fleetFollow struct {
	Steps             []fleetFollowStep `json:"steps"`
	Stop              string            `json:"stop"`
	Calls             int               `json:"collector_calls"`
	Cycles            int               `json:"cycle_edges"`
	Repeated          int               `json:"repeated"`
	UnvisitedFailures int               `json:"unvisited_failure_services"`
}

type fleetFollowStep struct {
	Service  string `json:"service"`
	Depth    int    `json:"depth"`
	From     string `json:"from,omitempty"`
	Via      string `json:"via"`
	HintOnly bool   `json:"hint_only,omitempty"`
	Status   string `json:"status"`
	Errors   *int   `json:"errors,omitempty"`
}

func (v *fleetFollow) writeText(b *strings.Builder) {
	if v == nil {
		return
	}
	fmt.Fprintf(b, "递归补查 %s  服务 %d/%d  采集 %d 次  循环边 %d  重复 %d  未查失败服务 %d\n", v.Stop, len(v.Steps), fleetFollowBudget, v.Calls, v.Cycles, v.Repeated, v.UnvisitedFailures)
	for _, s := range v.Steps {
		fmt.Fprintf(b, "  第 %d 层 %s  %s  %s", s.Depth, s.Service, s.Via, s.Status)
		if s.From != "" {
			fmt.Fprintf(b, "  来源 %s", s.From)
		}
		if s.Errors != nil {
			fmt.Fprintf(b, "  错误行 %d", *s.Errors)
		}
		if s.HintOnly {
			b.WriteString("  路径含同编号线索，不能证明调用关系")
		}
		b.WriteByte('\n')
	}
}

// Edges are scoped to a source service. A response can narrow the two lists
// independently. It cannot invent a new peer or promote a sighting.
type fleetFollowEdges struct {
	Related []string `json:"related_services,omitempty"`
	Peers   []string `json:"observed_peers,omitempty"`
}

type fleetFollowRow struct {
	Service string `json:"service"`
	Errors  *int   `json:"errors"`
	fleetFollowEdges
}

type fleetFollowScope struct {
	windows map[string]*fleetWindow
	edges   map[string]fleetFollowEdges
	failed  map[string]bool
}

// Start from upstream failed services. A closed component gets one stable
// starting point. Revisits are handled separately during the actual search.
func newFleetFollowScope(r fleetReport) (fleetFollowScope, []string) {
	s := fleetFollowScope{map[string]*fleetWindow{}, map[string]fleetFollowEdges{}, map[string]bool{}}
	for _, v := range r.Services {
		if len(v.Windows) > 0 {
			s.windows[v.Service] = v.Windows[len(v.Windows)-1]
		}
	}
	for _, o := range r.Outcomes {
		if o.Failed > 0 {
			s.failed[o.Service] = true
		}
	}
	for _, t := range r.Traces {
		// Each trace review was produced from one verified failed request.
		s.failed[t.Service] = true
		e := s.edges[t.Service]
		e.Related = append(e.Related, t.RelatedServices...)
		e.Peers = append(e.Peers, t.ObservedPeers...)
		s.edges[t.Service] = e
	}
	var names []string
	incoming := map[string]bool{}
	for source := range s.failed {
		names = append(names, source)
		e := s.edges[source]
		slices.Sort(e.Related)
		slices.Sort(e.Peers)
		e.Related, e.Peers = slices.Compact(e.Related), slices.Compact(e.Peers)
		s.edges[source] = e
		for _, targets := range [][]string{e.Related, e.Peers} {
			for _, target := range targets {
				incoming[target] = true
				if _, ok := s.edges[target]; !ok {
					s.edges[target] = fleetFollowEdges{}
				}
			}
		}
	}
	slices.Sort(names)
	covered := map[string]bool{}
	var cover func(string)
	cover = func(name string) {
		if covered[name] {
			return
		}
		covered[name] = true
		e := s.edges[name]
		for _, target := range e.Related {
			cover(target)
		}
		for _, target := range e.Peers {
			cover(target)
		}
	}
	var roots []string
	for _, fallback := range []bool{false, true} {
		for _, name := range names {
			if !covered[name] && (fallback || !incoming[name]) {
				roots = append(roots, name)
				cover(name)
			}
		}
	}
	return s, roots
}

func (s fleetFollowScope) read(src io.Reader, req fleetEvidenceRequest) (map[string]fleetFollowRow, error) {
	var d struct {
		Schema int              `json:"schema"`
		Start  time.Time        `json:"start"`
		End    time.Time        `json:"end"`
		Rows   []fleetFollowRow `json:"rows"`
	}
	raw, err := io.ReadAll(io.LimitReader(src, fleetMaxBytes+1))
	if err != nil || len(raw) > fleetMaxBytes || decodePolicy(raw, &d) != nil || d.Schema != 1 || !d.Start.Equal(req.Start) || !d.End.Equal(req.End) || d.Rows == nil || len(d.Rows) > 256 {
		return nil, errFleetFollow
	}
	rows := map[string]fleetFollowRow{}
	for _, v := range d.Rows {
		allowed, ok := s.edges[v.Service]
		if !ok || rows[v.Service].Errors != nil || v.Errors == nil || *v.Errors < 0 || *v.Errors > 1_000_000_000 ||
			req.Services != nil && !slices.Contains(req.Services, v.Service) {
			return nil, errFleetFollow
		}
		restrict := func(targets *[]string, known []string) bool {
			if *targets == nil {
				*targets = known
				return true
			}
			if len(*targets) > len(known) {
				return false
			}
			slices.Sort(*targets)
			for i, name := range *targets {
				if !slices.Contains(known, name) || i > 0 && (*targets)[i-1] == name {
					return false
				}
			}
			return true
		}
		if !restrict(&v.Related, allowed.Related) || !restrict(&v.Peers, allowed.Peers) {
			return nil, errFleetFollow
		}
		rows[v.Service] = v
	}
	return rows, nil
}

// Execute at most one approved collector batch per depth. Do not query any
// descendants of missing or inconsistent observations by that route.
func followFleet(ctx context.Context, r fleetReport, path, collector string, depth int, preview bool) (*fleetFollow, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if depth < 1 || depth > 4 || (path == "") == (collector == "") || collector != "" && !validFleetCollector(collector) {
		return nil, errFleetFollow
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	scope, roots := newFleetFollowScope(r)
	for name := range scope.edges {
		if _, known := scope.windows[name]; !known || !servicePattern.MatchString(name) {
			return nil, errFleetFollow
		}
	}
	req := fleetEvidenceRequest{Schema: 1, Start: r.End.UTC().Add(-time.Duration(r.Minutes) * time.Minute), End: r.End.UTC()}
	var rows map[string]fleetFollowRow
	if path != "" {
		var err error
		rows, err = readExport(path, func(src io.Reader) (map[string]fleetFollowRow, error) { return scope.read(src, req) })
		if err != nil {
			return nil, err
		}
	}
	result := &fleetFollow{Steps: []fleetFollowStep{}, Stop: "no_failures", UnvisitedFailures: len(scope.failed)}
	var layer []fleetFollowStep
	for _, name := range roots {
		layer = append(layer, fleetFollowStep{Service: name, Via: "failed_request", Depth: 1})
	}
	visited := map[string]bool{}
	edges := map[string][]string{}
	for len(layer) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		remaining := fleetFollowBudget - len(visited)
		truncated := len(layer) > remaining
		layer = layer[:min(remaining, len(layer))]
		req.Services = nil
		for _, v := range layer {
			visited[v.Service] = true
			req.Services = append(req.Services, v.Service)
		}
		if collector != "" {
			if preview {
				for _, v := range layer {
					v.Status = "preview"
					result.Steps = append(result.Steps, v)
				}
				result.Stop = "preview"
				break
			}
			raw, err := runFleetCollector(ctx, collector, req)
			if err != nil {
				return nil, err
			}
			result.Calls++
			rows, err = scope.read(bytes.NewReader(raw), req)
			if err != nil {
				return nil, err
			}
		}
		next := map[string]fleetFollowStep{}
		for _, step := range layer {
			row := rows[step.Service]
			step.Errors = row.Errors
			window := scope.windows[step.Service]
			switch {
			case row.Errors == nil || window == nil:
				step.Status = "missing"
			case *row.Errors != window.Errors:
				step.Status = "mismatch"
			default:
				step.Status = "observed"
				edges[step.Service] = result.schedule(step, row.fleetFollowEdges, visited, next)
			}
			result.Steps = append(result.Steps, step)
		}
		if truncated || len(next) > 0 && len(visited) == fleetFollowBudget {
			result.Stop = "node_limit"
			break
		}
		if len(next) == 0 {
			result.Stop = "exhausted"
			break
		}
		if layer[0].Depth == depth {
			result.Stop = "depth_limit"
			break
		}
		layer = nil
		for _, v := range next {
			layer = append(layer, v)
		}
		slices.SortFunc(layer, func(a, b fleetFollowStep) int {
			if a.HintOnly != b.HintOnly {
				if a.HintOnly {
					return 1
				}
				return -1
			}
			return strings.Compare(a.Service, b.Service)
		})
	}
	// Count only DFS back edges. Two branches reaching the same service
	// create a repeated visit, not necessarily a cycle.
	state := map[string]int{}
	var walk func(string)
	walk = func(source string) {
		state[source] = 1
		for _, target := range edges[source] {
			if state[target] == 1 {
				result.Cycles++
			}
			if state[target] == 0 {
				walk(target)
			}
		}
		state[source] = 2
	}
	for _, step := range result.Steps {
		if state[step.Service] == 0 {
			walk(step.Service)
		}
		if scope.failed[step.Service] && step.Status != "preview" {
			result.UnvisitedFailures--
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// Prefer a verified path when multiple sources discover the same target in
// one layer. A path that passed through a sighting keeps its hint-only flag.
func (v *fleetFollow) schedule(step fleetFollowStep, row fleetFollowEdges, visited map[string]bool, next map[string]fleetFollowStep) []string {
	var targets []string
	add := func(target, via string) {
		targets = append(targets, target)
		child := fleetFollowStep{Service: target, From: step.Service, Via: via, Depth: step.Depth + 1, HintOnly: step.HintOnly || via == "observed_peer"}
		prior, seen := next[target]
		if visited[target] || seen {
			v.Repeated++
			if visited[target] || !prior.HintOnly || child.HintOnly {
				return
			}
		}
		next[target] = child
	}
	for _, target := range row.Related {
		add(target, "related_service")
	}
	for _, target := range row.Peers {
		if !slices.Contains(row.Related, target) {
			add(target, "observed_peer")
		}
	}
	return targets
}
