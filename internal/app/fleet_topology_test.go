package app

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestFleetTopologyByInstance(t *testing.T) {
	data, err := readFleet(strings.NewReader(fleetInput(
		fleetServiceInput("worker", fleetErrorWindow, "null"),
		fleetServiceInput("orders", fleetCleanWindow, fleetErrorWindow),
		fleetServiceInput("billing", fleetErrorWindow, `{"lines":30,"labeled":8,"errors":1}`),
		fleetServiceInput("search", fleetErrorWindow, fleetCleanWindow),
	)))
	if err != nil {
		t.Fatal(err)
	}
	edges, err := readFleetTopology(strings.NewReader(`{"schema":1,"edges":[
		{"kind":"redis","target":"east","service":"worker"},
		{"kind":"redis","target":"west","service":"orders"},
		{"kind":"redis","target":"east","service":"orders"},
		{"kind":"mysql","target":"east","service":"billing"},
		{"kind":"mq","target":"bus","service":"search"},
		{"kind":"redis","target":"east","service":"billing"},
		{"kind":"redis","target":"east","service":"orders"}
	]}`))
	if err != nil || len(edges) != 6 {
		t.Fatal("expected six distinct declarations", err)
	}
	want := []fleetDependency{
		{"mq", "bus", []string{"search"}, []string{}},
		{"mysql", "east", []string{"billing"}, []string{"billing"}},
		{"redis", "east", []string{"billing", "orders", "worker"}, []string{"billing", "orders"}},
		{"redis", "west", []string{"orders"}, []string{"orders"}},
	}
	r := data.analyze()
	for i := 0; i < 2; i++ {
		got, err := fleetTopologyFor(r, edges)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("unexpected dependencies %+v, err %v", got, err)
		}
		slices.Reverse(edges)
		slices.Reverse(r.Services)
	}
	bad := append(edges, fleetEdge{"unknown-private", "mq", "bus"})
	if got, err := fleetTopologyFor(r, bad); err != errFleetTopology || got != nil {
		t.Fatal("unknown service must reject entire topology")
	}
	if got, err := fleetTopologyFor(r, nil); err != nil || got == nil || len(got) != 0 {
		t.Fatal("must not infer shared dependencies from errors alone")
	}
}

func TestFleetTopologyStrictInput(t *testing.T) {
	const edge = `{"service":"a","kind":"mysql","target":"private-marker"}`
	const doc = `{"schema":1,"edges":[` + edge + `]}`
	for _, raw := range []string{
		"", "null", doc + doc, `{"schema":1,"edges":[]}`,
		`{"schema":1,"edges":[null]}`, `{"schema":1,"edges":[{}]}`,
		strings.Replace(doc, "schema", "Schema", 1),
		strings.Replace(doc, "1", "2", 1),
		strings.Replace(doc, "mysql", "db", 1),
		strings.Replace(doc, "mysql", "MySQL", 1),
		strings.Replace(doc, "private-marker", "redis://private-marker", 1),
		strings.Replace(doc, "private-marker", strings.Repeat("a", 64), 1),
		strings.Replace(doc, `"a"`, `"../svc"`, 1),
		strings.Replace(doc, `"a"`, `null`, 1),
		strings.Replace(doc, `"target"`, `"extra":"x","target"`, 1),
		strings.Replace(doc, `"kind"`, `"kind":"mq","kind"`, 1),
		doc + strings.Repeat(" ", fleetMaxBytes-len(doc)+1),
	} {
		if edges, err := readFleetTopology(strings.NewReader(raw)); err != errFleetTopology || edges != nil {
			t.Fatal("invalid input accepted or returned unsanitized error")
		}
	}
	for _, n := range []int{fleetMaxEdges, fleetMaxEdges + 1} {
		raw := fmt.Sprintf(`{"schema":1,"edges":[%s%s]}`, strings.Repeat(edge+",", n-1), edge)
		raw += strings.Repeat(" ", fleetMaxBytes-len(raw))
		edges, err := readFleetTopology(strings.NewReader(raw))
		if n == fleetMaxEdges && (err != nil || len(edges) != 1) || n > fleetMaxEdges && (err != errFleetTopology || edges != nil) {
			t.Fatalf("wrong raw edge limit at %d declarations", n)
		}
	}
}

func TestFleetTopologyUnknownInstance(t *testing.T) {
	r := diagnosisFixture(t,
		fleetServiceInput("b", fleetCleanWindow, fleetErrorWindow),
		fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow),
		fleetServiceInput("c", fleetCleanWindow, "null"),
	)
	edges := []fleetEdge{
		{"b", "redis", "unknown"},
		{"c", "redis", "unknown"},
		{"a", "redis", "unknown"},
		{"a", "redis", "unknown"},
		{"b", "redis", "known"},
		{"a", "redis", "known"},
		{"a", "mysql", "unknown"},
	}
	want := []fleetDependency{
		{"mysql", "unknown", []string{"a"}, []string{"a"}},
		{"redis", "known", []string{"a", "b"}, []string{"a", "b"}},
		{"redis", "unknown", []string{"a"}, []string{"a"}},
		{"redis", "unknown", []string{"b"}, []string{"b"}},
		{"redis", "unknown", []string{"c"}, []string{}},
	}
	for i := 0; i < 2; i++ {
		got, err := fleetTopologyFor(r, edges)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("unknown targets must remain service-specific and stable: %+v, %v", got, err)
		}
		slices.Reverse(edges)
		slices.Reverse(r.Services)
	}
}
