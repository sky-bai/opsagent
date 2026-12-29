package app

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
)

var errBlast = errors.New("请核对影响范围的服务别名、入口请求和调用记录，最多 2048 行请求、2048 行调用和 256 个服务")

// Incident-local aliases only. The same entry outcome can be observed by
// multiple services. No request or call identifier appears in blastReport.
type blastEvidence struct {
	Requests   []blastRequest `json:"requests,omitempty"`
	Calls      []blastCall    `json:"calls,omitempty"`
	Coincident []string       `json:"coincident,omitempty"`
	Total      *int           `json:"total,omitempty"`
}

type blastRequest struct {
	ID      int    `json:"id"`
	Entry   string `json:"entry"`
	Route   string `json:"route"`
	Outcome string `json:"outcome"`
}

type blastCall struct {
	Request int    `json:"request"`
	ID      int    `json:"id"`
	From    string `json:"from"`
	To      string `json:"to"`
	Signal  string `json:"signal"`
}

type blastEdge struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Calls   int    `json:"calls"`
	Failed  int    `json:"failed"`
	Unknown int    `json:"unknown"`
}

type failedEndpoint struct {
	Entry    string `json:"entry"`
	Endpoint string `json:"endpoint_key"`
	Failed   int    `json:"failed"`
}

// Gaps counts requests with incomplete evidence. Disconnected counts calls.
type blastReport struct {
	Affected      []failedEndpoint `json:"affected,omitempty"`
	Requests      int              `json:"requests"`
	Failed        int              `json:"failed"`
	Success       int              `json:"success"`
	Unknown       int              `json:"unknown"`
	Conflicts     int              `json:"conflicts"`
	Services      int              `json:"services"`
	FailedEntries int              `json:"failed_entries"`
	Routes        int              `json:"routes"`
	FailedRoutes  int              `json:"failed_routes"`
	FailureRate   *float64         `json:"failure_rate"`
	Calls         int              `json:"calls"`
	Candidates    []string         `json:"candidates,omitempty"`
	Gaps          int              `json:"gaps"`
	Edges         []blastEdge      `json:"edges,omitempty"`
	Upstream      []string         `json:"upstream,omitempty"`
	Downstream    []string         `json:"downstream,omitempty"`
	Coincident    []string         `json:"coincident,omitempty"`
	Cycles        int              `json:"cycles"`
	Ambiguous     int              `json:"ambiguous"`
	Disconnected  int              `json:"disconnected"`
}

// A request alias is unique across its incident. Intermediaries may repeat
// the original entry result; downstream RPC statuses are separate evidence.
type blastTrace struct {
	entry    blastRequest
	calls    map[int]blastCall
	conflict bool
}

type blastNames map[string]bool

func (names blastNames) sorted() []string {
	var out []string
	for name := range names {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// Scope paths to one request, never stitching A→B in one request to B→C in
// another. A service cycle (including retries that revisit a service) leaves
// the direction ambiguous. The input describes calls, not causal assertions.
type blastGraph map[string][]string

func (g blastGraph) reach(start string) (blastNames, bool) {
	seen, stack := blastNames{}, blastNames{}
	cycle := false
	var visit func(string)
	visit = func(name string) {
		if stack[name] {
			cycle = true
			return
		}
		if seen[name] {
			return
		}
		seen[name], stack[name] = true, true
		for _, next := range g[name] {
			visit(next)
		}
		delete(stack, name)
	}
	visit(start)
	return seen, cycle
}

func indexBlast(data blastEvidence, known blastNames) (map[int]*blastTrace, error) {
	traces := map[int]*blastTrace{}
	validID := func(n int) bool { return n > 0 && n <= 1_000_000_000 }
	for _, v := range data.Requests {
		if !validID(v.ID) || !servicePattern.MatchString(v.Entry) || !servicePattern.MatchString(v.Route) ||
			(v.Outcome != "success" && v.Outcome != "failure" && v.Outcome != "unknown") {
			return nil, errBlast
		}
		known[v.Entry] = true
		if t := traces[v.ID]; t == nil {
			traces[v.ID] = &blastTrace{entry: v, calls: map[int]blastCall{}}
		} else if v != t.entry {
			// Reused aliases across two entries are structurally unsafe. Do not
			// attach either call graph to the wrong business request.
			if v.Entry != t.entry.Entry || v.Route != t.entry.Route {
				return nil, errBlast
			}
			t.conflict = true
		}
	}
	for _, v := range data.Calls {
		t := traces[v.Request]
		if t == nil || !validID(v.ID) || !servicePattern.MatchString(v.From) || !servicePattern.MatchString(v.To) ||
			(v.Signal != "ok" && v.Signal != "failed" && v.Signal != "unknown") {
			return nil, errBlast
		}
		if old, dup := t.calls[v.ID]; dup && old != v {
			return nil, errBlast
		}
		known[v.From], known[v.To] = true, true
		t.calls[v.ID] = v
	}
	for _, s := range data.Coincident {
		if !servicePattern.MatchString(s) {
			return nil, errBlast
		}
		known[s] = true
	}
	if len(known) > 256 {
		return nil, errBlast
	}
	return traces, nil
}

type blastSummary struct {
	blastReport
	edges                                     map[[2]string]*blastEdge
	services, up, down, leaves, failedEntries blastNames
	routes                                    map[[2]string]bool
	failedRoutes                              map[[2]string]int
}

func (r *blastSummary) include(root string, t *blastTrace) {
	graph, reverse, fail := blastGraph{}, blastGraph{}, blastGraph{}
	for _, c := range t.calls {
		graph[c.From] = append(graph[c.From], c.To)
		reverse[c.To] = append(reverse[c.To], c.From)
		if c.Signal == "failed" {
			fail[c.From] = append(fail[c.From], c.To)
		}
	}
	start := t.entry.Entry
	observed, cycle := graph.reach(start)
	linked := observed[root]
	if t.conflict {
		r.Conflicts++
	}
	if !linked {
		r.Unknown++
		r.Disconnected += len(t.calls)
		r.Gaps++
		return
	}
	route := [2]string{start, t.entry.Route}
	r.routes[route] = true
	failed := !t.conflict && t.entry.Outcome == "failure"
	switch {
	case failed:
		r.Failed++
		r.failedRoutes[route]++
		r.failedEntries[start] = true
	case !t.conflict && t.entry.Outcome == "success":
		r.Success++
	default:
		r.Unknown++
	}
	up, _ := reverse.reach(root)
	down, _ := graph.reach(root)
	for name := range observed {
		if name != root && !up[name] && !down[name] {
			continue
		}
		r.services[name] = true
		if name == root {
			continue
		}
		if up[name] {
			r.up[name] = true
		}
		if down[name] {
			r.down[name] = true
		}
	}
	uncertain := cycle
	if cycle {
		r.Cycles++
	}
	for _, c := range t.calls {
		if !observed[c.From] || (!up[c.To] && !down[c.From]) {
			r.Disconnected++
			uncertain = true
			continue
		}
		key := [2]string{c.From, c.To}
		e := r.edges[key]
		if e == nil {
			e = &blastEdge{From: c.From, To: c.To}
			r.edges[key] = e
		}
		e.Calls++
		r.Calls++
		switch c.Signal {
		case "failed":
			e.Failed++
		case "unknown":
			e.Unknown++
			uncertain = true
		}
	}
	// A candidate requires a continuous chain of observed failures through
	// the investigated service, an independently failed entry, and a unique
	// terminal. Parallel failures, missing links and cycles stay unresolved.
	if failed {
		fromEntry, _ := fail.reach(start)
		fromRoot, _ := fail.reach(root)
		var leaves []string
		for name := range fromRoot {
			if name != root && len(fail[name]) == 0 {
				leaves = append(leaves, name)
			}
		}
		// Even a single leaf may be reached by distinct failing branches.
		// Repeated calls to the same peer can represent a successful retry.
		for name := range fromEntry {
			peers := blastNames{}
			for _, child := range fail[name] {
				peers[child] = true
			}
			if len(peers) == 0 {
				continue
			}
			edges := 0
			for _, child := range graph[name] {
				if peers[child] {
					edges++
				}
			}
			if edges > 1 {
				r.Ambiguous++
				uncertain = true
				break
			}
		}
		if !uncertain && fromEntry[root] && len(leaves) == 1 {
			r.leaves[leaves[0]] = true
		} else {
			uncertain = true
		}
	}
	if uncertain || t.conflict || t.entry.Outcome == "unknown" {
		r.Gaps++
	}
}

func analyzeBlast(root string, data blastEvidence) (blastReport, error) {
	if !servicePattern.MatchString(root) || len(data.Requests) > 2048 || len(data.Calls) > 2048 || len(data.Coincident) > 256 {
		return blastReport{}, errBlast
	}
	traces, err := indexBlast(data, blastNames{root: true})
	if err != nil {
		return blastReport{}, err
	}
	r := blastSummary{
		edges: map[[2]string]*blastEdge{}, services: blastNames{}, failedEntries: blastNames{}, up: blastNames{}, down: blastNames{}, leaves: blastNames{},
		routes: map[[2]string]bool{}, failedRoutes: map[[2]string]int{},
	}
	r.Requests = len(traces)
	for _, t := range traces {
		r.include(root, t)
	}
	if data.Total != nil {
		if *data.Total < r.Requests || *data.Total > 1_000_000_000 {
			return blastReport{}, errBlast
		}
		if *data.Total == r.Requests && r.Requests > 0 && r.Unknown == 0 {
			rate := float64(r.Failed) / float64(r.Requests)
			r.FailureRate = &rate
		}
	}
	for _, e := range r.edges {
		r.Edges = append(r.Edges, *e)
	}
	slices.SortFunc(r.Edges, func(a, b blastEdge) int { return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To)) })
	peers := blastNames{}
	for _, s := range data.Coincident {
		if s != root && !r.services[s] {
			peers[s] = true
		}
	}
	for pair, count := range r.failedRoutes {
		digest := sha256.Sum256([]byte(pair[0] + "\x00" + pair[1]))
		r.Affected = append(r.Affected, failedEndpoint{pair[0], hex.EncodeToString(digest[:8]), count})
	}
	slices.SortFunc(r.Affected, func(a, b failedEndpoint) int {
		return cmp.Or(cmp.Compare(a.Entry, b.Entry), cmp.Compare(a.Endpoint, b.Endpoint))
	})
	r.FailedEntries = len(r.failedEntries)
	r.Services, r.Routes, r.FailedRoutes = len(r.services), len(r.routes), len(r.failedRoutes)
	r.Upstream, r.Downstream, r.Candidates, r.Coincident = r.up.sorted(), r.down.sorted(), r.leaves.sorted(), peers.sorted()
	return r.blastReport, nil
}
