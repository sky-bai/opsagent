package app

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestFleetCorrelationTransitions(t *testing.T) {
	const partialError = `{"lines":100,"labeled":99,"errors":1}`
	rows := []string{
		fleetServiceInput("z", fleetErrorWindow, fleetCleanWindow, fleetErrorWindow),
		fleetServiceInput("y", fleetCleanWindow, fleetErrorWindow, fleetErrorWindow),
		fleetServiceInput("x", fleetCleanWindow, "null", fleetErrorWindow),
		fleetServiceInput("w", fleetCleanWindow, fleetZeroWindow, fleetErrorWindow),
		fleetServiceInput("v", fleetCleanWindow, fleetPartialWindow, fleetErrorWindow),
		fleetServiceInput("u", fleetCleanWindow, fleetCleanWindow, partialError),
		fleetServiceInput("a", partialError, fleetCleanWindow, fleetErrorWindow),
		fleetServiceInput("b", fleetCleanWindow, fleetCleanWindow, "null"),
	}
	want := []fleetCorrelation{
		{Window: 1, Services: []string{"a", "z"}, Started: []string{}},
		{Window: 3, Services: []string{"a", "u", "v", "w", "x", "y", "z"}, Started: []string{"a", "z"}},
	}
	data, err := readFleet(strings.NewReader(fleetInput(rows...)))
	if err != nil {
		t.Fatal(err)
	}
	r := data.analyze()
	for i := 0; i < 2; i++ {
		if got := correlateFleet(r); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
		slices.Reverse(r.Services)
	}
}

func TestFleetCorrelationNoOverlap(t *testing.T) {
	rows := []string{
		fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow),
		fleetServiceInput("b", fleetErrorWindow, fleetCleanWindow),
	}
	for n := 1; n <= len(rows); n++ {
		data, err := readFleet(strings.NewReader(fleetInput(rows[:n]...)))
		if err != nil {
			t.Fatal(err)
		}
		if got := correlateFleet(data.analyze()); got == nil || len(got) != 0 {
			t.Fatalf("expected empty array, got %#v", got)
		}
	}
}

func TestFleetCorrelationMaximum(t *testing.T) {
	rows := make([]string, 256)
	for i := range rows {
		rows[i] = fleetServiceInput(fmt.Sprintf("svc-%03d", i), strings.Repeat(fleetErrorWindow+",", 11)+fleetErrorWindow)
	}
	data, err := readFleet(strings.NewReader(fleetInput(rows...)))
	if err != nil {
		t.Fatal(err)
	}
	groups := correlateFleet(data.analyze())
	if len(groups) != 12 {
		t.Fatalf("got %d groups, want one per window", len(groups))
	}
	for i, g := range groups {
		if g.Window != i+1 || len(g.Services) != len(rows) || len(g.Started) != 0 {
			t.Fatalf("unexpected group for window %d: %+v", i+1, g)
		}
	}
}
