package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestFleetGapsClassify(t *testing.T) {
	const yes, zero, missing = fleetPartialWindow, fleetZeroWindow, "null"
	for _, tc := range []struct {
		kind           string
		windows        []string
		missing, empty []int
	}{
		{"missing_all", []string{missing, missing, missing}, []int{1, 2, 3}, nil},
		{"empty_all", []string{zero, zero, zero}, nil, []int{1, 2, 3}},
		{"missing_and_empty", []string{zero, missing, zero}, []int{2}, []int{1, 3}},
		{"missing_and_empty", []string{missing, zero, missing}, []int{1, 3}, []int{2}},
		{"latest_missing", []string{yes, zero, missing}, []int{3}, []int{2}},
		{"latest_empty", []string{yes, missing, zero}, []int{2}, []int{3}},
		{"intermittent", []string{missing, zero, yes}, []int{1}, []int{2}},
		{"intermittent", []string{yes, missing, yes}, []int{2}, nil},
	} {
		r := diagnosisFixture(t, fleetServiceInput("log", tc.windows...))
		doc := fleetInventory{Ready: []string{"app"}, Mappings: []fleetInventoryMapping{{Identity: "app", Service: "log", Kind: "direct"}}}
		var err error
		r.Inventory, err = doc.inspect(r)
		if err != nil {
			t.Fatal(err)
		}
		got := discoverFleetGaps(r)
		if len(got) != 1 || got[0].Kind != tc.kind || got[0].Identity != "app" || got[0].Service != "" ||
			!slices.Equal(got[0].MissingWindows, tc.missing) || !slices.Equal(got[0].EmptyWindows, tc.empty) || got[0].NextCheck == "" {
			t.Fatalf("expected %s, got %+v", tc.kind, got)
		}
	}
}

func TestFleetGapsPaths(t *testing.T) {
	r := diagnosisFixture(t,
		fleetServiceInput("app", fleetErrorWindow, "null", "null", fleetZeroWindow),
		fleetServiceInput("trace", "null", fleetCleanWindow, "null", "null"),
		fleetServiceInput("sink", fleetZeroWindow, fleetPartialWindow, "null", fleetZeroWindow),
		fleetServiceInput("extra", fleetCleanWindow, fleetCleanWindow, fleetCleanWindow, fleetCleanWindow),
	)
	doc := fleetInventory{Ready: []string{"main", "extra"}, Mappings: []fleetInventoryMapping{
		{Identity: "main", Service: "app", Kind: "container"},
		{Identity: "main", Service: "trace", Kind: "otel"},
		{Identity: "main", Service: "sink", Kind: "direct"},
		{Identity: "main", Service: "sink", Kind: "direct"},
	}}
	var err error
	r.Inventory, err = doc.inspect(r)
	if err != nil {
		t.Fatal(err)
	}
	got := discoverFleetGaps(r)
	want := []fleetGap{
		{Kind: "unmapped_identity", Identity: "extra"},
		{Kind: "latest_empty", Identity: "main", MissingWindows: []int{3}, EmptyWindows: []int{4}},
		{Kind: "path_gap", Identity: "main", Service: "app", MissingWindows: []int{2}},
		{Kind: "path_gap", Identity: "main", Service: "trace", MissingWindows: []int{1}},
		{Kind: "path_gap", Identity: "main", Service: "sink", EmptyWindows: []int{1}},
		{Kind: "unmapped_source", Service: "extra"},
	}
	if len(got) != len(want) {
		t.Fatalf("unexpected gap count: %+v", got)
	}
	for _, w := range want {
		i := slices.IndexFunc(got, func(g fleetGap) bool { return g.Kind == w.Kind && g.Identity == w.Identity && g.Service == w.Service })
		if i < 0 || !slices.Equal(got[i].MissingWindows, w.MissingWindows) || !slices.Equal(got[i].EmptyWindows, w.EmptyWindows) || got[i].NextCheck == "" {
			t.Fatalf("expected %+v, got %+v", w, got)
		}
		var b strings.Builder
		got[i].writeText(&b)
		for _, text := range []string{w.Kind, w.Identity, w.Service, got[i].NextCheck} {
			if !strings.Contains(b.String(), text) {
				t.Fatal(b.String())
			}
		}
	}
}

func TestFleetGapsNoInventoryOrComplete(t *testing.T) {
	r := diagnosisFixture(t,
		fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow),
		fleetServiceInput("b", fleetPartialWindow, fleetErrorWindow),
	)
	if discoverFleetGaps(r) != nil {
		t.Fatal("invented coverage without inventory")
	}
	doc := fleetInventory{Ready: []string{"main"}, Mappings: []fleetInventoryMapping{
		{Identity: "main", Service: "a", Kind: "container"},
		{Identity: "main", Service: "b", Kind: "otel"},
	}}
	var err error
	r.Inventory, err = doc.inspect(r)
	if err != nil {
		t.Fatal(err)
	}
	if got := discoverFleetGaps(r); len(got) != 0 {
		t.Fatalf("label coverage and errors are independent of log gaps: %+v", got)
	}
	r.Services[0].Windows[0] = nil
	r.Inventory, err = doc.inspect(r)
	if err != nil {
		t.Fatal(err)
	}
	if got := discoverFleetGaps(r); len(got) != 1 || got[0].Kind != "path_gap" || got[0].Service != r.Services[0].Service || r.Inventory.CoveredAll != 1 {
		t.Fatalf("sibling coverage hid a path: %+v", got)
	}
}

func TestFleetGapsExample(t *testing.T) {
	guide, err := os.ReadFile("../../docs/fleet-inventory.md")
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(guide), "<<'JSON'\n")
	sample, _, closed := strings.Cut(body, "\nJSON\n")
	if !ok || !closed {
		t.Fatal("expected the inventory example")
	}
	var out bytes.Buffer
	args := []string{"fleet", "--file", "../../examples/fleet/windows.json", "--inventory", fleetFile(t, sample)}
	if err := Run(context.Background(), args, &out); err != nil {
		t.Fatal(err)
	}
	var r fleetReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, g := range r.Gaps {
		kinds = append(kinds, g.Kind)
	}
	slices.Sort(kinds)
	if !slices.Equal(kinds, []string{"intermittent", "latest_empty", "latest_missing", "unmapped_identity", "unmapped_source", "unmapped_source"}) {
		t.Fatalf("coverage example changed: %v", kinds)
	}
	out.Reset()
	if err := Run(context.Background(), append(args, "--format", "text"), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "身份 billing 缺观测窗 [2]") || !strings.Contains(out.String(), "身份 notifications 零行窗 [3]") {
		t.Fatal("gap sample numbers missing from text")
	}
}
