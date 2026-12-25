package main

import (
	"cmp"
	"slices"
)

type edge struct {
	Waiter  string `json:"waiter"`
	Blocker string `json:"blocker"`
}

type candidate struct {
	Transaction string   `json:"transaction"`
	Direct      int      `json:"direct_waiters"`
	Reachable   int      `json:"affected_waiters"`
	Path        []string `json:"example_path"`
}

type report struct {
	Complete  bool        `json:"declared_complete"`
	Rows      int         `json:"input_rows"`
	Waiters   int         `json:"distinct_waiters"`
	Edges     []edge      `json:"edges"`
	Terminals []candidate `json:"terminal_candidates"`
	Cycles    [][]string  `json:"cyclic_groups"`
	Next      string      `json:"next_check"`
}

// Walk backwards from a blocker. The first discovery of each waiter records
// one shortest forward path towards the blocker. Never count a waiter twice.
func upstreamPaths(start string, reverse map[string][]string) (map[string]string, []string) {
	next := map[string]string{start: ""}
	queue := []string{start}
	for i := 0; i < len(queue); i++ {
		v := queue[i]
		for _, w := range reverse[v] {
			if _, seen := next[w]; !seen {
				next[w] = v
				queue = append(queue, w)
			}
		}
	}
	path := []string{}
	for v := queue[len(queue)-1]; v != ""; v = next[v] {
		path = append(path, v)
	}
	return next, path
}

func analyze(rows []edge, complete bool) report {
	r := report{Complete: complete, Rows: len(rows), Edges: []edge{}, Terminals: []candidate{}, Cycles: [][]string{}}
	seen := map[edge]bool{}
	for _, e := range rows {
		if !seen[e] {
			seen[e] = true
			r.Edges = append(r.Edges, e)
		}
	}
	slices.SortFunc(r.Edges, func(a, b edge) int {
		if a.Waiter != b.Waiter {
			return cmp.Compare(a.Waiter, b.Waiter)
		}
		return cmp.Compare(a.Blocker, b.Blocker)
	})
	reverse := map[string][]string{}
	waiting := map[string]bool{}
	for _, e := range r.Edges {
		reverse[e.Blocker] = append(reverse[e.Blocker], e.Waiter)
		waiting[e.Waiter] = true
	}
	r.Waiters = len(waiting)
	// Only blockers can be terminals or members of a nontrivial cycle.
	var blockers []string
	for b := range reverse {
		blockers = append(blockers, b)
	}
	slices.Sort(blockers)
	reach := map[string]map[string]string{}
	for _, b := range blockers {
		next, path := upstreamPaths(b, reverse)
		reach[b] = next
		if complete && !waiting[b] {
			r.Terminals = append(r.Terminals, candidate{b, len(reverse[b]), len(next) - 1, path})
		}
	}
	slices.SortFunc(r.Terminals, func(a, b candidate) int {
		if a.Reachable != b.Reachable {
			return cmp.Compare(b.Reachable, a.Reachable)
		}
		return cmp.Compare(a.Transaction, b.Transaction)
	})
	// Mutual reachability partitions nodes into strongly connected components.
	// A feeder into a cycle is not itself a member. Input rejects self edges.
	assigned := map[string]bool{}
	for _, b := range blockers {
		if assigned[b] {
			continue
		}
		group := []string{}
		for _, other := range blockers {
			_, forward := reach[other][b]
			_, back := reach[b][other]
			if forward && back {
				group = append(group, other)
				assigned[other] = true
			}
		}
		if len(group) > 1 {
			r.Cycles = append(r.Cycles, group)
		}
	}
	switch {
	case !complete:
		r.Next = "resample_waits"
	case len(r.Cycles) > 0:
		r.Next = "verify_deadlock_evidence"
	case len(r.Terminals) > 0:
		r.Next = "inspect_transaction_history"
	default:
		r.Next = "no_observed_waits"
	}
	return r
}
