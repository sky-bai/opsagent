package app

import (
	"slices"
	"testing"
	"time"
)

func incidentPoint(minute int, w *fleetWindow) verifyPoint {
	return verifyPoint{Service: "orders", Source: "app", Start: time.Date(2026, 1, 1, 0, minute, 0, 0, time.UTC), Minutes: 5, Window: w}
}

func TestFleetIncidentsTimeline(t *testing.T) {
	errRow := &fleetWindow{100, 100, 1}
	clean := &fleetWindow{100, 100, 0}
	var points []verifyPoint
	for i, w := range []*fleetWindow{clean, errRow, errRow, errRow, clean, clean, errRow, nil, errRow, clean, nil, clean, clean} {
		points = append(points, incidentPoint(i*5, w))
	}
	other := incidentPoint(0, errRow)
	other.Source = "worker"
	points = append(points, other)
	other.Service = "payments"
	points = append(points, other)
	result := buildFleetIncidents(points)
	if len(result) != 3 || result[1].State != "opened" || result[2].State != "opened" {
		t.Fatal(result)
	}
	s := result[0]
	if s.First != points[1].Start || s.LastError != points[8].Start || s.State != "recovered" || s.Recurrences != 1 || s.Recoveries != 2 || s.ErrorWindows != 5 {
		t.Fatal(s)
	}
	var states []string
	for _, e := range s.Timeline {
		states = append(states, e.State)
	}
	if !slices.Equal(states, []string{"opened", "sustained", "recovered", "recurred", "interrupted", "resumed", "recovered", "interrupted", "recovered"}) {
		t.Fatal(s)
	}
	if got := buildFleetIncidents([]verifyPoint{incidentPoint(0, nil), incidentPoint(5, clean)}); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestFleetIncidentsRecovery(t *testing.T) {
	first := incidentPoint(0, &fleetWindow{100, 100, 3})
	clean := &fleetWindow{100, 100, 0}
	for _, test := range []struct {
		name    string
		windows []*fleetWindow
		state   string
	}{
		{"null", []*fleetWindow{nil}, "interrupted"},
		{"empty", []*fleetWindow{{}}, "interrupted"},
		{"partial", []*fleetWindow{{100, 99, 0}}, "interrupted"},
		{"low", []*fleetWindow{{19, 19, 0}}, "interrupted"},
		{"volume drop", []*fleetWindow{{40, 40, 0}, {40, 40, 0}}, "interrupted"},
		{"volume increase", []*fleetWindow{{121, 121, 0}}, "interrupted"},
		{"negative boundary", []*fleetWindow{{80, 80, 0}}, "recovered"},
		{"positive boundary", []*fleetWindow{{120, 120, 0}}, "recovered"},
		{"partial error", []*fleetWindow{{100, 5, 1}}, "sustained"},
		{"one after gap", []*fleetWindow{nil, clean}, "interrupted"},
		{"two after gap", []*fleetWindow{nil, clean, clean}, "recovered"},
	} {
		t.Run(test.name, func(t *testing.T) {
			points := []verifyPoint{first}
			for i, w := range test.windows {
				points = append(points, incidentPoint(5*(i+1), w))
			}
			got := buildFleetIncidents(points)[0]
			if got.State != test.state || (got.Recoveries == 1) != (test.state == "recovered") {
				t.Fatal(got)
			}
		})
	}
	changed := incidentPoint(5, clean)
	changed.Minutes = 10
	if x := buildFleetIncidents([]verifyPoint{first, changed})[0]; x.State != "interrupted" {
		t.Fatal(x)
	}
	for _, w := range []*fleetWindow{clean, first.Window} {
		x := buildFleetIncidents([]verifyPoint{first, incidentPoint(10, w)})[0]
		if x.Recoveries != 0 || x.Recurrences != 0 || x.Timeline[1].State != "interrupted" || x.Timeline[1].At != incidentPoint(5, nil).Start {
			t.Fatal(x)
		}
		if w == first.Window && x.State != "resumed" {
			t.Fatal(x)
		}
	}
}
