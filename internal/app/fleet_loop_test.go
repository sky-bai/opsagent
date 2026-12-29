package app

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFleetRoundsBounded(t *testing.T) {
	const complete = `{"schema":1,"start":"2026-01-01T00:05:00Z","end":"2026-01-01T00:10:00Z","rows":[{"service":"hidden","errors":5,"mysql":0,"redis":0,"mq":0}]}`
	for _, tc := range []struct {
		name, second, stop  string
		limit, calls, turns int
	}{
		{"none", "redis", "exhausted", 3, 3, 2},
		{"budget", "redis", "budget", 2, 2, 1},
		{"repeat", "mysql", "exhausted", 3, 2, 2},
		{"stop", "stop", "model_stop", 3, 2, 1},
		{"match", "redis", "signal", 3, 2, 1},
		{"incomplete", "redis", "incomplete", 3, 1, 0},
		{"timeout", "redis", "exhausted", 3, 1, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := diagnosisFixture(t, fleetServiceInput("hidden", fleetCleanWindow, fleetErrorWindow))
			src := complete
			if tc.name == "match" {
				src = strings.Replace(src, `"redis":0`, `"redis":1`, 1)
			}
			if tc.name == "incomplete" {
				src = strings.Replace(src, `"errors":5`, `"errors":4`, 1)
			}
			n := 0
			query := func(_ context.Context, msg []chatMessage) (string, *cloudUsage, string) {
				if n >= tc.calls {
					t.Fatal("extra cloud request")
				}
				var body struct {
					Miss    []string `json:"no_match"`
					Allowed []string `json:"allowed"`
				}
				if len(msg) != 2 || strings.Contains(msg[1].Content, "hidden") || json.Unmarshal([]byte(msg[1].Content), &body) != nil || !slices.Equal(body.Miss, []string{"mysql", "redis"}[:n]) || !slices.Equal(body.Allowed, []string{"mysql", "redis", "mq", "stop"}[n:]) {
					t.Fatal(msg)
				}
				n++
				if tc.name == "timeout" {
					return "", nil, "timeout"
				}
				k := []string{"mysql", tc.second, "mq"}[n-1]
				return `{"kind":"` + k + `"}`, &cloudUsage{1, 1, 2}, ""
			}
			if err := r.investigate(context.Background(), fleetInputs{file: fleetFile(t, src), rounds: tc.limit}, "ollama-cloud", query); err != nil {
				t.Fatal(err)
			}
			a := r.Investigation
			if n != tc.calls || a.Stop != tc.stop || len(a.Followups) != tc.turns || r.RootCause != "unknown" {
				t.Fatal(n, a)
			}
			if tc.name == "repeat" && (a.Followups[0].Fallback != "invalid" || a.Followups[0].Usage.Total != 2 || a.Followups[1].Source != "rules") {
				t.Fatal(a)
			}
		})
	}
}

func TestFleetLoopSingleCollection(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("hidden", fleetCleanWindow, fleetErrorWindow))
	program := fleetProofProgram(t, `test ! -e "$0.once"
touch "$0.once"
cat >/dev/null
echo '{"schema":1,"start":"2026-01-01T00:05:00Z","end":"2026-01-01T00:10:00Z","rows":[{"service":"hidden","errors":5,"mysql":0,"redis":0,"mq":0}]}'`)
	if err := r.investigate(context.Background(), fleetInputs{collector: program, rounds: 3}, "off", nil); err != nil || r.Investigation.Stop != "exhausted" {
		t.Fatal(err, r.Investigation)
	}
}

func TestFleetLoopCombined(t *testing.T) {
	dir := "../../examples/fleet/"
	file := filepath.Join(t.TempDir(), "book.json")
	var out bytes.Buffer
	ctx := context.Background()
	if err := Run(ctx, []string{"casebook", "learn", "--file", dir + "confirmed.json", "--confirm", "KB-7101", "--out", file}, &out); err != nil {
		t.Fatal(err)
	}
	frames := fleetFile(t, `{"schema":1,"start":"2026-01-01T00:10:00Z","end":"2026-01-01T00:15:00Z","frames":[{"service":"orders","file":"main.go","line":7}]}`)
	out.Reset()
	args := []string{"fleet", "--file", dir + "windows.json", "--discover", dir + "metadata.json", "--topology", dir + "topology.json", "--evidence", dir + "evidence.json", "--rounds", "3", "--frames", frames, "--casebook", file, "--environment", "lab", "--review", "preview"}
	if err := Run(ctx, args, &out); err != nil {
		t.Fatal(err)
	}
	var r fleetReport
	if json.Unmarshal(out.Bytes(), &r) != nil || len(r.History) != 1 || r.History[0].ID != "KB-7101" || len(r.Locations) != 1 || r.Locations[0].Status != "frame_only" || len(r.Topology) != 4 || len(r.Discovered) != 5 || r.Investigation.Stop != "signal" {
		t.Fatal(out.String())
	}
	m, _ := json.Marshal(r.Investigation.Hypothesis.Preview)
	for _, private := range []string{"orders", "shared-cache", "KB-7101", "main.go", "lab\"", "fictional"} {
		if strings.Contains(string(m), private) {
			t.Fatal("private context exported")
		}
	}
	for _, extra := range [][]string{{"--rounds", "4"}, {"--rounds", "0"}, {"--rounds", "2"}, {"--repo", "."}, {"--casebook", file}, {"--environment", "lab"}} {
		out.Reset()
		if err := Run(ctx, append([]string{"fleet", "--file", dir + "windows.json"}, extra...), &out); err == nil || out.Len() != 0 {
			t.Fatal("accepted invalid flag combination")
		}
	}
}

func TestFleetEvidenceFirst(t *testing.T) {
	for _, tc := range []struct{ answer, stop string }{{"stop", "model_stop"}, {"redis", "signal"}, {"bogus", "signal"}} {
		data, err := readExport("../../examples/fleet/windows.json", readFleet)
		if err != nil {
			t.Fatal(err)
		}
		r := data.analyze()
		n := 0
		err = r.investigate(context.Background(), fleetInputs{file: "../../examples/fleet/evidence.json", topology: "../../examples/fleet/topology.json", rounds: 3, evidenceFirst: true}, "ollama-cloud", func(_ context.Context, m []chatMessage) (string, *cloudUsage, string) {
			n++
			if !strings.Contains(m[1].Content, `"matched_services":{"mq":0,"mysql":1,"redis":1}`) || strings.Contains(m[1].Content, "orders") {
				t.Fatal(m)
			}
			return `{"kind":"` + tc.answer + `"}`, nil, ""
		})
		a := r.Investigation
		if err != nil || n != 1 || a.Stop != tc.stop || a.Status != "complete" || len(a.Rows) != 2 || a.Signals["redis"] != 1 || a.Signals["mysql"] != 1 || r.RootCause != "unknown" {
			t.Fatal(a, err)
		}
	}
	r := diagnosisFixture(t, fleetServiceInput("hidden", fleetCleanWindow, fleetErrorWindow))
	partial := fleetFile(t, `{"schema":1,"start":"2026-01-01T00:05:00Z","end":"2026-01-01T00:10:00Z","rows":[]}`)
	if err := r.investigate(context.Background(), fleetInputs{file: partial, rounds: 3, evidenceFirst: true}, "ollama-cloud", nil); err != nil || r.Investigation.Signals != nil || r.Investigation.Stop != "incomplete" {
		t.Fatal(err, r.Investigation)
	}
}
