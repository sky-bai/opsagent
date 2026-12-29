package app

import (
	"cmp"
	"errors"
	"io"
	"slices"
)

const fleetMaxEdges = 1024

var errFleetTopology = errors.New("请检查 fleet 拓扑文件，要求 schema 1、1–1024 条服务到 mysql、redis 或 mq 实例的映射，服务须在汇总中，文件上限 256 KiB")

type fleetEdge struct {
	Service string `json:"service"`
	Kind    string `json:"kind"`
	Target  string `json:"target"`
}

type fleetDependency struct {
	Kind     string   `json:"kind"`
	Target   string   `json:"target"`
	Services []string `json:"services"`
	Affected []string `json:"affected"`
}

func readFleetTopology(r io.Reader) ([]fleetEdge, error) {
	var doc struct {
		Schema int         `json:"schema"`
		Edges  []fleetEdge `json:"edges"`
	}
	raw, err := io.ReadAll(io.LimitReader(r, fleetMaxBytes+1))
	if err != nil || len(raw) > fleetMaxBytes || decodePolicy(raw, &doc) != nil ||
		doc.Schema != 1 || len(doc.Edges) == 0 || len(doc.Edges) > fleetMaxEdges {
		return nil, errFleetTopology
	}
	// Bound the input before collapsing repeated declarations.
	seen := make(map[fleetEdge]bool, len(doc.Edges))
	unique := doc.Edges[:0]
	for _, e := range doc.Edges {
		if !servicePattern.MatchString(e.Service) || !servicePattern.MatchString(e.Target) ||
			(e.Kind != "mysql" && e.Kind != "redis" && e.Kind != "mq") {
			return nil, errFleetTopology
		}
		if !seen[e] {
			seen[e] = true
			unique = append(unique, e)
		}
	}
	return unique, nil
}

// Affected means the service logged errors in the last window. Neither the
// mapping nor those errors establish a fault in the dependency itself.
func fleetTopologyFor(r fleetReport, edges []fleetEdge) ([]fleetDependency, error) {
	affected := make(map[string]bool, len(r.Services))
	for _, s := range r.Services {
		affected[s.Service] = s.latestErrors() > 0
	}
	type instance struct{ kind, target, scope string }
	index := make(map[instance]int)
	deps := make([]fleetDependency, 0)
	for _, e := range edges {
		if _, known := affected[e.Service]; !known {
			return nil, errFleetTopology
		}
		id := instance{kind: e.Kind, target: e.Target}
		// Knowing the dependency family alone never links two services.
		if e.Target == "unknown" {
			id.scope = e.Service
		}
		i, exists := index[id]
		if !exists {
			i = len(deps)
			index[id] = i
			deps = append(deps, fleetDependency{Kind: e.Kind, Target: e.Target, Affected: []string{}})
		}
		deps[i].Services = append(deps[i].Services, e.Service)
	}
	for i := range deps {
		d := &deps[i]
		slices.Sort(d.Services)
		d.Services = slices.Compact(d.Services)
		for _, service := range d.Services {
			if affected[service] {
				d.Affected = append(d.Affected, service)
			}
		}
	}
	slices.SortFunc(deps, func(a, b fleetDependency) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Target, b.Target), slices.Compare(a.Services, b.Services))
	})
	return deps, nil
}
