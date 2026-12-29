package app

import (
	"cmp"
	"slices"
)

// evidenceSpan is a transient projection. Its first three fields are local
// lookup keys, never report fields, model inputs or notification content.
type evidenceSpan struct {
	Trace, ID, Parent string `json:"-"`
	Service, Status   string
}

// linkSpans takes a one-to-one trace → temporary entry alias mapping from
// one incident. Only the collector can verify the entry service of the root.
// A gap counts one selected entry with missing or ambiguous call evidence.
// An unrelated trace cannot complete, invalidate or extend a selected tree.
func linkSpans(traces map[string]int, spans []evidenceSpan) ([]blastCall, int) {
	if len(traces) == 0 {
		return nil, 0
	}
	if len(traces) > 2048 || len(spans) > 8192 {
		return nil, len(traces)
	}
	selected := make(map[int]string, len(traces))
	for trace, req := range traces {
		_, reused := selected[req]
		if reused || !validRequestTrace(trace) || req <= 0 || req > 1_000_000_000 {
			selected[req] = ""
			continue
		}
		selected[req] = trace
	}
	// Do not echo a selected trace or a span ID supplied as a service alias.
	private := map[string]bool{}
	for trace := range traces {
		private[trace] = true
	}
	byRequest := make(map[int][]evidenceSpan)
	for _, s := range spans {
		if req, ok := traces[s.Trace]; ok && selected[req] != "" {
			private[s.ID] = true
			private[s.Parent] = true
			byRequest[req] = append(byRequest[req], s)
		}
	}
	var calls []blastCall
	gaps := 0
	services := map[string]bool{}
	for req := range selected {
		edges, gap := spanEdges(req, byRequest[req], private)
		if gap {
			gaps++
		}
		for _, edge := range edges {
			services[edge.From], services[edge.To] = true, true
		}
		// Never truncate a graph into an apparently unique failure path.
		if len(calls)+len(edges) > 2048 || len(services) > 256 {
			return nil, len(selected)
		}
		calls = append(calls, edges...)
	}
	// Assign fresh per-request IDs by public aliases, independent of private
	// span key order, map iteration or collector arrival order.
	slices.SortFunc(calls, func(a, b blastCall) int {
		return cmp.Or(cmp.Compare(a.Request, b.Request), cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})
	for i := range calls {
		calls[i].ID = 1
		if i > 0 && calls[i-1].Request == calls[i].Request {
			calls[i].ID = calls[i-1].ID + 1
		}
	}
	return calls, gaps
}

func spanEdges(request int, rows []evidenceSpan, private map[string]bool) ([]blastCall, bool) {
	nodes := make(map[string]evidenceSpan, len(rows))
	children := map[string][]string{}
	root := ""
	for _, s := range rows {
		if !validRequestTrace(s.ID) || !servicePattern.MatchString(s.Service) || private[s.Service] || (s.Status != "ok" && s.Status != "failed" && s.Status != "unknown") {
			return nil, true
		}
		if old, ok := nodes[s.ID]; ok {
			if old != s {
				return nil, true
			}
			continue
		}
		nodes[s.ID] = s
		if s.Parent == "" {
			if root != "" {
				return nil, true
			}
			root = s.ID
		} else {
			children[s.Parent] = append(children[s.Parent], s.ID)
		}
	}
	if root == "" {
		return nil, true
	}

	// Each node has exactly one parent except the root. A disconnected
	// component (missing parent or cycle) cannot be visited from the root.
	queue := []string{root}
	seen := map[string]bool{nodes[root].Service: true}
	failedChild := map[string]bool{}
	var edges []blastCall
	gap := false
	for i := 0; i < len(queue); i++ {
		parent := nodes[queue[i]]
		for _, id := range children[parent.ID] {
			queue = append(queue, id)
			child := nodes[id]
			if parent.Service == child.Service {
				continue
			}
			// Collapsing retries or converging branches to service names
			// could join spans from different attempts into a false path.
			if seen[child.Service] {
				return nil, true
			}
			seen[child.Service] = true
			if child.Status == "failed" {
				gap = gap || failedChild[parent.Service]
				failedChild[parent.Service] = true
			}
			gap = gap || child.Status == "unknown"
			edges = append(edges, blastCall{Request: request, From: parent.Service, To: child.Service, Signal: child.Status})
		}
	}
	if len(queue) != len(nodes) || len(edges) == 0 {
		return nil, true
	}
	return edges, gap
}
