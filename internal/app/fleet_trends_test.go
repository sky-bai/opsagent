package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestFleetTrendBoundaries(t *testing.T) {
	w := func(lines, errors int) string {
		return fmt.Sprintf(`{"lines":%d,"labeled":%d,"errors":%d}`, lines, lines, errors)
	}
	partial := `{"lines":100,"labeled":20,"errors":15}`
	for _, tc := range []struct {
		name    string
		windows []string
		kind    string
		high    int
	}{
		{"from zero", []string{w(20, 0), w(20, 5)}, "spike", 1},
		{"twice the share", []string{w(100, 5), w(100, 10)}, "spike", 2},
		{"normal traffic growth", []string{w(1000, 4), w(10000, 40)}, "steady", 0},
		{"normal traffic decline", []string{w(10000, 40), w(5000, 20)}, "steady", 0},
		{"denominator change alone", []string{w(500, 5), w(200, 5)}, "sustained", 2},
		{"cross product limit", []string{w(1_000_000_000, 500_000_000), w(1_000_000_000, 1_000_000_000)}, "spike", 2},
		{"below double", []string{w(1_000_000_000, 500_000_000), w(1_000_000_000, 999_999_999)}, "sustained", 2},
		{"high streak", []string{w(500, 5), w(500, 6), w(500, 7)}, "sustained", 3},
		{"below one percent", []string{w(501, 5), w(500, 5)}, "steady", 1},
		{"old gap", []string{w(500, 5), "null", w(500, 6), w(500, 7)}, "sustained", 2},
		{"old partial", []string{partial, w(500, 5), w(500, 5)}, "sustained", 2},
		{"old small", []string{w(19, 10), w(500, 5), w(500, 5)}, "sustained", 2},
		{"half", []string{w(100, 10), w(100, 5)}, "declining", 2},
		{"change despite more lines", []string{w(100, 10), w(400, 9)}, "declining", 2},
		{"recovery signal", []string{w(100, 5), w(21, 0)}, "recovering", 0},
		{"drop threshold", []string{w(100, 5), w(20, 0)}, "volume_drop", 0},
		{"low error base", []string{w(100, 1), w(100, 4)}, "low_sample", 0},
		{"few prior errors", []string{w(100, 4), w(100, 0)}, "low_sample", 0},
		{"low traffic", []string{w(19, 1), w(100, 40)}, "low_sample", 1},
		{"no errors", []string{w(100, 0), w(100, 0)}, "steady", 0},
		{"no last window", []string{w(100, 20), "null"}, "missing", 0},
		{"no previous", []string{w(100, 10), "null", w(100, 20)}, "missing", 1},
		{"empty latest", []string{w(100, 10), w(0, 0)}, "empty", 0},
		{"empty previous", []string{w(0, 0), w(80, 10)}, "empty", 1},
		{"partial previous", []string{partial, w(80, 10)}, "partial", 1},
		{"partial latest", []string{w(100, 0), partial}, "partial", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := diagnosisFixture(t, fleetServiceInput("a", tc.windows...))
			trends := analyzeFleetTrends(r)
			if len(trends) != 1 {
				t.Fatal(trends)
			}
			got := trends[0]
			if got.Service != "a" || got.Kind != tc.kind || got.HighWindows != tc.high || got.Note == "" || got.Latest != r.Services[0].latestErrors() {
				t.Fatalf("%+v", got)
			}
			var b strings.Builder
			got.writeText(&b)
			if !strings.Contains(b.String(), got.Note) || !strings.Contains(b.String(), got.Kind) {
				t.Fatal(b.String())
			}
			if tc.kind == "missing" && !strings.Contains(b.String(), "缺窗") {
				t.Fatal(b.String())
			}
		})
	}
}

func TestFleetTrendCLI(t *testing.T) {
	rows := []string{fleetServiceInput("z", fleetErrorWindow, "null"), fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow)}
	run := func(raw string, ok bool) []byte {
		t.Helper()
		var out bytes.Buffer
		err := fleetCLI(context.Background(), []string{"--file", fleetFile(t, raw), "--trends"}, &out)
		if (err == nil) != ok || !ok && out.Len() != 0 {
			t.Fatalf("unexpected CLI result %v %s", err, out.String())
		}
		return out.Bytes()
	}
	raw := fleetInput(rows...)
	if bytes.Contains(runFleetFile(t, fleetFile(t, raw), true), []byte(`"trends"`)) {
		t.Fatal("must be opt-in")
	}
	got := run(raw, true)
	slices.Reverse(rows)
	if !bytes.Equal(got, run(fleetInput(rows...), true)) {
		t.Fatal("service order changed output")
	}
	var out struct {
		Trends []fleetTrend `json:"trends"`
		Root   string       `json:"root_cause"`
	}
	if err := json.Unmarshal(got, &out); err != nil || len(out.Trends) != 2 || out.Root != "unknown" {
		t.Fatal(err, string(got))
	}
	if out.Trends[0].Latest != 5 || out.Trends[0].Kind != "spike" || out.Trends[1].Current != nil || !bytes.Contains(got, []byte(`"current":null`)) {
		t.Fatal(out)
	}
	run(fleetInput(rows[0], rows[0]), false)
	run(fleetInput(fleetServiceInput("bad", fleetErrorWindow, `{"lines":20,"labeled":18,"errors":19}`)), false)
}
