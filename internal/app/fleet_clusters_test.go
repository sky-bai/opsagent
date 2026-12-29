package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func fleetEventsInput(rows ...string) string {
	return `{"schema":1,"start":"2026-01-01T00:00:00Z","end":"2026-01-01T00:10:00Z","events":[` + strings.Join(rows, ",") + `]}`
}

func clusterRow(service, id, fingerprint, kind string, at int) string {
	return fmt.Sprintf(`{"service":%q,"id":%q,"fingerprint":%q,"kind":%q,"at_ms":%d}`, service, id, fingerprint, kind, at)
}

func TestFleetClustersScopeAndGaps(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetErrorWindow, fleetErrorWindow),
		fleetServiceInput("b", fleetCleanWindow, "null"))
	rows := []string{
		clusterRow("a", "private1", "secret1", "error", 240000),
		clusterRow("a", "private2", "secret1", "error", 300000),
		clusterRow("a", "private3", "secret1", "error", 360000),
		clusterRow("a", "private4", "secret1", "error", 420001),
		clusterRow("a", "private5", "secret1", "error", 420001),
		clusterRow("a", "private6", "secret2", "error", 420001),
		clusterRow("a", "private7", "secret1", "panic", 420001),
		clusterRow("b", "private1", "secret1", "error", 0),
		clusterRow("b", "private2", "secret1", "error", 599999),
	}
	rows = append(rows, rows[3], rows[0], rows[3])
	want := []fleetCluster{
		{Service: "a", Kind: "error", Pattern: 1, FirstWindow: 1, LastWindow: 2, Count: 3, Duplicates: 1},
		{Service: "a", Kind: "error", Pattern: 1, FirstWindow: 2, LastWindow: 2, Count: 2, Duplicates: 2},
		{Service: "a", Kind: "error", Pattern: 2, FirstWindow: 2, LastWindow: 2, Count: 1},
		{Service: "a", Kind: "panic", Pattern: 3, FirstWindow: 2, LastWindow: 2, Count: 1},
		{Service: "b", Kind: "error", Pattern: 4, FirstWindow: 1, LastWindow: 1, Count: 1},
		{Service: "b", Kind: "error", Pattern: 4, FirstWindow: 2, LastWindow: 2, Count: 1},
	}
	for range 2 {
		got, err := clusterFleet(r, fleetFile(t, fleetEventsInput(rows...)))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("unexpected groups: %+v %v", got, err)
		}
		data, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		for _, v := range got {
			v.writeText(&out)
		}
		for _, hidden := range []string{"private", "secret", "fingerprint", "420001", "at_ms"} {
			if strings.Contains(string(data)+out.String(), hidden) {
				t.Fatalf("input leaked: %q", hidden)
			}
		}
		slices.Reverse(rows)
	}
}

func TestFleetClustersReject(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetErrorWindow, fleetCleanWindow))
	const item = `{"service":"a","id":"private1","fingerprint":"secret1","kind":"timeout","at_ms":0}`
	for _, change := range [][2]string{
		{`"schema":1`, `"schema":2`}, {`"schema":1`, `"schema":1,"schema":1`},
		{"00:00:00", "00:05:00"}, {"00:10:00", "00:15:00"}, {"events", "Events"},
		{`"a"`, `"b"`}, {"private1", "private/note"}, {"private1", strings.Repeat("a", 64)},
		{"secret1", ""}, {"secret1", strings.Repeat("f", 65)}, {"timeout", "raw-detail"},
		{`"at_ms":0`, `"at_ms":600000`}, {`"at_ms":0`, `"at_ms":-1`},
		{`"at_ms":0`, `"at_ms":null`}, {`"at_ms":0`, `"at_ms":1.5`},
		{`,"at_ms":0`, ``}, {`"at_ms":0`, `"at_ms":0,"raw":"private1"`},
	} {
		raw := strings.Replace(fleetEventsInput(item), change[0], change[1], 1)
		if got, err := clusterFleet(r, fleetFile(t, raw)); got != nil || !errors.Is(err, errFleetEvents) {
			t.Fatal("invalid event accepted or unexpected error", change[0], err)
		}
	}
	for _, change := range [][2]string{{"timeout", "slow"}, {"secret1", "secret2"}, {"at_ms\":0", "at_ms\":1"}} {
		other := strings.Replace(item, change[0], change[1], 1)
		if got, err := clusterFleet(r, fleetFile(t, fleetEventsInput(item, item, other))); got != nil || !errors.Is(err, errFleetEventConflict) {
			t.Fatal("conflicting duplicate accepted or partial report returned", err)
		}
	}
}

func TestFleetClustersBounds(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetErrorWindow, fleetCleanWindow))
	rows := make([]string, fleetEventLimit)
	for i := range rows {
		rows[i] = clusterRow("a", "e", "f", "error", 1)
	}
	atLimit := fleetEventsInput(rows...)
	got, err := clusterFleet(r, fleetFile(t, atLimit))
	if err != nil || len(got) != 1 || got[0].Count != 1 || got[0].Duplicates != fleetEventLimit-1 {
		t.Fatal(got, err)
	}
	if got, err = clusterFleet(r, fleetFile(t, fleetEventsInput())); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	for _, raw := range []string{fleetEventsInput(append(rows, rows[0])...), atLimit + strings.Repeat(" ", fleetMaxBytes+1-len(atLimit)), strings.Replace(fleetEventsInput(), `,"events":[]`, "", 1)} {
		if got, err = clusterFleet(r, fleetFile(t, raw)); got != nil || !errors.Is(err, errFleetEvents) {
			t.Fatal("event limits not enforced", err)
		}
	}
}

func TestFleetClustersGuide(t *testing.T) {
	guide, err := os.ReadFile("../../docs/fleet-clusters.md")
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(guide), "```json\n")
	sample, _, closed := strings.Cut(body, "\n```")
	if !ok || !closed {
		t.Fatal("expected a JSON example")
	}
	f, err := readExport("../../examples/fleet/windows.json", readFleet)
	if err != nil {
		t.Fatal(err)
	}
	got, err := clusterFleet(f.analyze(), fleetFile(t, sample))
	if err != nil || len(got) != 2 || got[0].Count != 2 || got[0].Duplicates != 1 || got[0].FirstWindow != 1 || got[0].LastWindow != 2 || got[1].Count != 1 || got[1].FirstWindow != 3 {
		t.Fatal("guide differs from actual cluster result", got, err)
	}
}
