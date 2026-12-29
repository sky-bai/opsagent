package app

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"time"
)

var errFleetTraces = errors.New("请检查末窗追踪文件，要求 schema 1、已知服务、临时别名、有效区间和唯一调用记录及失败请求的同编号观测，每类最多 2048 条，文件上限 256 KiB")

// One local row per distinct failed request. IDs are only used in the input
// index. A matching span is an observation, never proof of error propagation.
type fleetTraceReview struct {
	Service          string   `json:"service"`
	RelatedServices  []string `json:"related_services"`
	ObservedPeers    []string `json:"observed_peers,omitempty"`
	Status           string   `json:"status"`
	Spans            int      `json:"spans"`
	Errors           int      `json:"errors"`
	Unknown          int      `json:"unknown"`
	Duplicates       int      `json:"duplicates"`
	MissingParents   int      `json:"missing_parents"`
	Cycles           int      `json:"cycles"`
	TimeMismatch     int      `json:"time_mismatch"`
	PrecisionLimited int      `json:"precision_limited"`
}

func (v fleetTraceReview) writeText(b *strings.Builder) {
	fmt.Fprintf(b, "失败请求追踪 %s  %s  关联服务 [%s]  调用 %d  错误 %d  未知 %d  重复 %d  缺失父调用 %d  循环 %d  时间不符 %d  精度不足 %d\n",
		v.Service, v.Status, strings.Join(v.RelatedServices, ", "), v.Spans, v.Errors, v.Unknown, v.Duplicates, v.MissingParents, v.Cycles, v.TimeMismatch, v.PrecisionLimited)
	if len(v.ObservedPeers) > 0 {
		fmt.Fprintf(b, "  仅同编号观测 [%s]，不作为调用关系证据。\n", strings.Join(v.ObservedPeers, ", "))
	}
}

type fleetTraceSpan struct {
	fleetRequestSpan
	Trace  string  `json:"trace"`
	Span   string  `json:"span"`
	Parent *string `json:"parent,omitempty"`
	Signal string  `json:"signal"`
}

type fleetTraceKey struct{ service, id string }

type fleetTraceGraph struct {
	nodes                              map[string]*fleetTraceSpan
	children                           map[string][]*fleetTraceSpan
	roots, duplicates, missing, cycles int
}

// The caller supplies the same validated, outcome-resolved request sample
// used by request checks. Never infer a failed request from a span signal.
func inspectFleetTraces(r fleetReport, d fleetRequestExport, path string) ([]fleetTraceReview, error) {
	return readExport(path, func(src io.Reader) ([]fleetTraceReview, error) {
		var doc struct {
			Schema    int              `json:"schema"`
			Start     time.Time        `json:"start"`
			End       time.Time        `json:"end"`
			Spans     []fleetTraceSpan `json:"spans"`
			Sightings []struct {
				Service string `json:"service"`
				ID      string `json:"id"`
				Peer    string `json:"peer"`
			} `json:"sightings,omitempty"`
		}
		raw, err := io.ReadAll(io.LimitReader(src, fleetMaxBytes+1))
		if err != nil || len(raw) > fleetMaxBytes || decodePolicy(raw, &doc) != nil || doc.Schema != 1 ||
			!doc.End.Equal(r.End) || !doc.Start.Equal(r.End.Add(-time.Duration(r.Minutes)*time.Minute)) ||
			doc.Spans == nil || len(doc.Spans) > 2048 || len(doc.Sightings) > 2048 {
			return nil, errFleetTraces
		}
		known := map[string]bool{}
		for _, s := range r.Services {
			known[s.Service] = true
		}
		graphs := map[string]*fleetTraceGraph{}
		index := map[fleetTraceKey][]*fleetTraceSpan{}
		for i := range doc.Spans {
			s := &doc.Spans[i]
			if !known[s.Service] || !servicePattern.MatchString(s.ID) || !servicePattern.MatchString(s.Trace) ||
				!servicePattern.MatchString(s.Span) || (s.Parent != nil && !servicePattern.MatchString(*s.Parent)) ||
				s.Start == nil || s.End == nil || *s.Start < 0 || *s.Start >= r.Minutes*60000 || *s.End < *s.Start ||
				*s.End > r.Minutes*60000 || s.PrecisionMS < 0 || s.PrecisionMS > 1000 ||
				!slices.Contains([]string{"error", "ok", "unknown"}, s.Signal) {
				return nil, errFleetTraces
			}
			g := graphs[s.Trace]
			if g == nil {
				g = &fleetTraceGraph{nodes: map[string]*fleetTraceSpan{}, children: map[string][]*fleetTraceSpan{}}
				graphs[s.Trace] = g
			}
			if prev := g.nodes[s.Span]; prev != nil {
				if !reflect.DeepEqual(prev, s) {
					return nil, errFleetTraces
				}
				g.duplicates++
				continue
			}
			g.nodes[s.Span] = s
			k := fleetTraceKey{s.Service, s.ID}
			index[k] = append(index[k], s)
		}
		for _, g := range graphs {
			g.prepare()
		}
		seen := map[fleetTraceKey]bool{}
		var failed []fleetRequestSpan
		for _, q := range d.Requests {
			k := fleetTraceKey{q.Service, q.ID}
			if q.Outcome == "failed" && !seen[k] {
				seen[k] = true
				failed = append(failed, q.fleetRequestSpan)
			}
		}
		// Equal request aliases can arise independently across services.
		// Keep these observations out of the graph, even for a linked row.
		peers := map[fleetTraceKey][]string{}
		for _, obs := range doc.Sightings {
			k := fleetTraceKey{obs.Service, obs.ID}
			if !known[obs.Service] || !servicePattern.MatchString(obs.ID) || !seen[k] || !known[obs.Peer] || obs.Peer == obs.Service {
				return nil, errFleetTraces
			}
			peers[k] = append(peers[k], obs.Peer)
		}
		slices.SortFunc(failed, func(a, b fleetRequestSpan) int {
			return cmp.Or(strings.Compare(a.Service, b.Service), strings.Compare(a.ID, b.ID))
		})
		var out []fleetTraceReview
		for _, req := range failed {
			v := fleetTraceReview{Service: req.Service, RelatedServices: []string{}, Status: "missing_entry"}
			k := fleetTraceKey{req.Service, req.ID}
			slices.Sort(peers[k])
			v.ObservedPeers = slices.Compact(peers[k])
			matches := index[k]
			if len(matches) > 0 {
				g := graphs[matches[0].Trace]
				g.review(req, matches, &v)
			}
			out = append(out, v)
		}
		return out, nil
	})
}

// Validate all components before following children, including disconnected
// cycles. Each node has at most one parent. Depth is bounded by the input cap.
func (g *fleetTraceGraph) prepare() {
	state := map[string]int{}
	var visit func(*fleetTraceSpan)
	visit = func(s *fleetTraceSpan) {
		if state[s.Span] != 0 {
			if state[s.Span] == 1 {
				g.cycles++
			}
			return
		}
		state[s.Span] = 1
		if s.Parent == nil {
			g.roots++
		} else if p := g.nodes[*s.Parent]; p == nil {
			g.missing++
		} else {
			g.children[p.Span] = append(g.children[p.Span], s)
			visit(p)
		}
		state[s.Span] = 2
	}
	for _, s := range g.nodes {
		visit(s)
	}
}

func (g *fleetTraceGraph) review(req fleetRequestSpan, matches []*fleetTraceSpan, v *fleetTraceReview) {
	v.Status = "ambiguous_entry"
	for _, s := range matches {
		if s.Trace != matches[0].Trace {
			return
		}
	}
	v.Duplicates, v.MissingParents, v.Cycles = g.duplicates, g.missing, g.cycles
	if g.missing+g.cycles > 0 {
		v.Status = "incomplete"
		return
	}
	if g.roots != 1 {
		return
	}
	// Same-request instrumentation can nest. Accept only one outermost
	// occurrence of this service/request pair. Never choose between siblings.
	var entry *fleetTraceSpan
outer:
	for _, s := range matches {
		for p := s; p.Parent != nil; {
			p = g.nodes[*p.Parent]
			if p.Service == req.Service && p.ID == req.ID {
				continue outer
			}
		}
		if entry != nil {
			return
		}
		entry = s
	}
	v.Status = "incomplete"
	if entry == nil || !v.contains(req, entry.fleetRequestSpan) {
		return
	}
	// A failed request may start below the trace root. Check its ancestry
	// but do not count ancestors or siblings as downstream observations.
	for child := entry; child.Parent != nil; {
		parent := g.nodes[*child.Parent]
		if !v.contains(parent.fleetRequestSpan, child.fleetRequestSpan) {
			return
		}
		child = parent
	}
	queue := []*fleetTraceSpan{entry}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		v.Spans++
		if s.Service != req.Service {
			v.RelatedServices = append(v.RelatedServices, s.Service)
		}
		switch s.Signal {
		case "error":
			v.Errors++
		case "unknown":
			v.Unknown++
		}
		for _, child := range g.children[s.Span] {
			if v.contains(s.fleetRequestSpan, child.fleetRequestSpan) {
				queue = append(queue, child)
			}
		}
	}
	slices.Sort(v.RelatedServices)
	v.RelatedServices = slices.Compact(v.RelatedServices)
	if v.Unknown+v.TimeMismatch+v.PrecisionLimited == 0 {
		v.Status = "local_only"
		if len(v.RelatedServices) > 0 {
			v.Status = "linked"
		}
	}
}

func (v *fleetTraceReview) contains(parent, child fleetRequestSpan) bool {
	if *parent.Start == *parent.End || *child.Start == *child.End ||
		fleetPrecisionLimited(*parent.Start, *parent.End, parent.PrecisionMS, *child.Start, *child.End, child.PrecisionMS) {
		v.PrecisionLimited++
		return false
	}
	if *child.Start < *parent.Start || *child.Start >= *parent.End || *child.End > *parent.End {
		v.TimeMismatch++
		return false
	}
	return true
}
