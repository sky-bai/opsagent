package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type fleetInvestigationOutput struct {
	Root          string            `json:"root_cause"`
	Topology      []fleetDependency `json:"topology"`
	Investigation struct {
		Status     string          `json:"status"`
		Hypothesis fleetHypothesis `json:"hypothesis"`
		Rows       []fleetEvidence `json:"rows"`
	} `json:"investigation"`
}

func fleetInvestigationArgs() []string {
	dir := filepath.Join("..", "..", "examples", "fleet")
	return []string{"fleet", "--file", filepath.Join(dir, "windows.json"), "--topology", filepath.Join(dir, "topology.json")}
}

func runFleetInvestigation(t *testing.T, args ...string) fleetInvestigationOutput {
	t.Helper()
	var result fleetInvestigationOutput
	var out bytes.Buffer
	if err := Run(context.Background(), append(fleetInvestigationArgs(), args...), &out); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Root != "unknown" || len(result.Topology) != 3 || strings.Contains(out.String(), "private-marker") {
		t.Fatal("missing topology, unexpected cause, or leaked private path", err)
	}
	return result
}

func TestFleetInvestigationCLIExport(t *testing.T) {
	path := filepath.Join("..", "..", "examples", "fleet", "evidence.json")
	got := runFleetInvestigation(t, "--evidence", path, "--review", "off")
	i := got.Investigation
	if i.Status != "complete" || len(i.Rows) != 2 || i.Hypothesis.Kind != "redis" || i.Hypothesis.Matched != 2 || i.Hypothesis.Verdict != "observed" {
		t.Fatalf("bad complete report: %+v", i)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Schema int             `json:"schema"`
		Start  string          `json:"start"`
		End    string          `json:"end"`
		Rows   []fleetEvidence `json:"rows"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	// More rows from a later snapshot must not be mixed into the original
	// window, even if the extra rows would support the selected hypothesis.
	data.Rows[1].Errors = 9
	data.Rows[1].Redis = 9
	for _, rows := range [][]fleetEvidence{data.Rows, data.Rows[:1]} {
		data.Rows = rows
		b, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		i := runFleetInvestigation(t, "--evidence", fleetFile(t, string(b))).Investigation
		if i.Status != "partial" || !slices.Equal(i.Rows, rows[:1]) || i.Hypothesis.Verdict != "inconclusive" || i.Hypothesis.Matched != 2 {
			t.Fatalf("bad partial report: %+v", i)
		}
	}
}

func TestFleetInvestigationCLICollector(t *testing.T) {
	program := fleetProofProgram(t, `: >>"$0.log"
IFS= read -r request
printf '%s\n' "$request" >>"$0.log"
cat ../../examples/fleet/evidence.json`)
	args := []string{"--collector", program}
	preview := runFleetInvestigation(t, append(args, "--review", "preview")...).Investigation
	if preview.Status != "preview" || len(preview.Rows) > 0 || len(preview.Hypothesis.Preview) == 0 {
		t.Fatalf("bad preview: %+v", preview)
	}
	for _, bad := range [][]string{{"--evidence", program}, {"--review", "invalid"}, {"--format", "bad"}, {"--collector", program}, {"--unknown"}} {
		var out bytes.Buffer
		if err := Run(context.Background(), append(append(fleetInvestigationArgs(), args...), bad...), &out); err == nil || out.Len() != 0 || strings.Contains(err.Error(), "private-marker") {
			t.Fatal("invalid flags accepted, partial output or leaked path")
		}
	}
	if _, err := os.Stat(program + ".log"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview or invalid flags executed the collector")
	}
	got := runFleetInvestigation(t, args...).Investigation
	if got.Status != "complete" || got.Hypothesis.Matched != 2 {
		t.Fatalf("unexpected collection result: %+v", got)
	}
	log, err := os.ReadFile(program + ".log")
	if err != nil || bytes.Count(log, []byte{'\n'}) != 1 {
		t.Fatal("expected exactly one collector request", err)
	}
	var request struct {
		Schema   int      `json:"schema"`
		Start    string   `json:"start"`
		End      string   `json:"end"`
		Services []string `json:"services"`
	}
	d := json.NewDecoder(bytes.NewReader(log))
	d.DisallowUnknownFields()
	if d.Decode(&request) != nil || request.Schema != 1 || request.Start != "2026-01-01T00:10:00Z" || request.End != "2026-01-01T00:15:00Z" {
		t.Fatal("collector request not scoped to final UTC window")
	}
	slices.Sort(request.Services)
	if !slices.Equal(request.Services, []string{"orders", "payments"}) {
		t.Fatal("wrong collector service scope", request.Services)
	}
	failed := runFleetInvestigation(t, "--collector", fleetProofProgram(t, "echo private-marker >&2; exit 2")).Investigation
	if failed.Status != "unavailable" || len(failed.Rows) != 0 || failed.Hypothesis.Verdict != "inconclusive" {
		t.Fatalf("failed command misreported: %+v", failed)
	}
}
