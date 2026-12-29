package app

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestFleetPriorityQueue(t *testing.T) {
	const partial = `{"lines":100,"labeled":7,"errors":2}`
	const many = `{"lines":1000000000,"labeled":1000000000,"errors":1000000000}`
	e, c := fleetErrorWindow, fleetCleanWindow
	raw := fleetInput(
		fleetServiceInput("z-persistent", e, partial, partial),
		fleetServiceInput("b-tie", "null", e, e),
		fleetServiceInput("a-tie", c, e, e),
		fleetServiceInput("d-low", c, e, partial),
		fleetServiceInput("recurs", e, c, e),
		fleetServiceInput("current", e, "null", many),
		fleetServiceInput("partial", e, fleetPartialWindow, partial),
		fleetServiceInput("z-drop", c, e, fleetZeroWindow),
		fleetServiceInput("a-missing", c, e, "null"),
		fleetServiceInput("empty", c, c, fleetZeroWindow),
		fleetServiceInput("unlabeled", c, c, fleetPartialWindow),
		fleetServiceInput("quiet", e, e, c),
	)
	data, err := readFleet(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	r := data.analyze()
	before, _ := json.Marshal(r)
	got := prioritizeFleet(r)
	after, _ := json.Marshal(r)
	if string(before) != string(after) {
		t.Fatal("priority queue changed the input report")
	}
	want := []fleetPriority{
		{"z-persistent", "first", []string{"errors", "consecutive_errors", "unlabeled"}, 3, 2},
		{"a-tie", "first", []string{"errors", "consecutive_errors"}, 2, 5},
		{"b-tie", "first", []string{"errors", "consecutive_errors"}, 2, 5},
		{"d-low", "first", []string{"errors", "consecutive_errors", "unlabeled"}, 2, 2},
		{"recurs", "first", []string{"recurring"}, 1, 5},
		{"current", "next", []string{"errors"}, 1, 1_000_000_000},
		{"partial", "next", []string{"errors", "unlabeled"}, 1, 2},
		{"z-drop", "verify", []string{"volume_drop"}, 0, 0},
		{"a-missing", "verify", []string{"missing"}, 0, 0},
		{"empty", "verify", []string{"empty"}, 0, 0},
		{"unlabeled", "verify", []string{"unlabeled"}, 0, 0},
		{"quiet", "observe", []string{"quiet"}, 0, 0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	slices.Reverse(r.Services)
	if !reflect.DeepEqual(prioritizeFleet(r), want) {
		t.Fatal("queue depends on service input order")
	}
}

func TestFleetPriorityStreakBoundary(t *testing.T) {
	w := &fleetWindow{Lines: 1, Labeled: 1, Errors: 1}
	for _, gap := range []*fleetWindow{nil, {}, {Lines: 1}, {Lines: 1, Labeled: 1}} {
		for i := 0; i <= 12; i++ {
			windows := make([]*fleetWindow, 12)
			for j := range windows {
				windows[j] = w
			}
			if i < len(windows) {
				windows[len(windows)-1-i] = gap
			}
			s := fleetSeries{Service: "api", Windows: windows}
			state, _ := s.assess()
			p := prioritizeFleet(fleetReport{Services: []fleetFinding{{fleetSeries: s, State: state}}})[0]
			if p.Streak != i {
				t.Fatalf("gap %+v, got streak %d, want %d", gap, p.Streak, i)
			}
			if i == 0 && gap == nil {
				raw, err := json.Marshal(p)
				if err != nil || strings.Contains(string(raw), "latest_errors") {
					t.Fatal("missing observations must not report zero errors", string(raw), err)
				}
			}
		}
	}
}
