package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func reflectFixture(t *testing.T) (*verifyChecks, verifyPoint, verifyPoint, fleetProposal) {
	t.Helper()
	checks, err := loadVerifyChecks("../../examples/fleet-verify/checks.json")
	if err != nil {
		t.Fatal(err)
	}
	a := verifyPoint{Service: "orders", Source: "app", Start: time.Date(2026, 1, 1, 0, 5, 0, 0, time.UTC), Minutes: 5, Window: &fleetWindow{Lines: 100, Labeled: 100, Errors: 20}}
	b := a
	b.Start = b.Start.Add(5 * time.Minute)
	b.Window = &fleetWindow{Lines: 100, Labeled: 100, Errors: 22}
	p := fleetProposal{Source: "model", Service: "orders", Prediction: "transient", Signal: "error_lines", Count: 20, Hypothesis: "repeated_logging"}
	return checks, a, b, p
}

func TestFleetReflectCheckInput(t *testing.T) {
	if got, err := loadVerifyChecks(""); err != nil || got != nil {
		t.Fatal(got, err)
	}
	row := `{"service":"orders","source":"app","start":"2026-01-01T00:05:00Z","minutes":5,"error_lines":20,"requests":80,"affected_requests":12}`
	doc := func(rows string) string { return `{"schema":1,"rows":[` + rows + `]}` }
	valid := doc(row)
	if _, err := loadVerifyChecks(fleetFile(t, valid)); err != nil {
		t.Fatal(err)
	}
	altZone := strings.Replace(row, "00:05:00Z", "01:05:00+01:00", 1)
	edit := func(a, b string) string { return strings.Replace(valid, a, b, 1) }
	for i, v := range []string{"", valid + valid, valid + strings.Repeat(" ", fleetMaxBytes), `{"schema":1}`,
		doc(row + "," + altZone), edit("schema", "Schema"), edit("schema\":1", "schema\":0"), edit("orders", "invalid alias"), edit("app", ""),
		edit("00:05:00", "00:05:30"), edit("minutes\":5", "minutes\":61"), edit("requests\":80", "requests\":11"),
		edit("requests\":80", "requests\":1000000001"), edit("requests\":80", "requests\":80,\"requests\":80"),
		edit("lines\":20", "lines\":0"), edit("lines\":20", "lines\":null"), edit("lines\":20", "lines\":10"),
		edit("requests\":12", "requests\":0"), edit("requests\":12", "requests\":-1"), edit("requests\":12", "requests\":12,\"retried_affected\":13"),
		edit("requests\":12", "requests\":12,\"raw\":\"private-marker\""), edit(",\"affected_requests\":12", ""),
	} {
		if got, err := loadVerifyChecks(fleetFile(t, v)); got != nil || err == nil || strings.Contains(err.Error(), "private-marker") {
			t.Fatalf("invalid check input %d: %v", i, err)
		}
	}
	path := filepath.Join(t.TempDir(), "private-marker.json")
	if err := os.Symlink(fleetFile(t, valid), path); err == nil {
		if _, err := loadVerifyChecks(path); err == nil || strings.Contains(err.Error(), "private-marker") {
			t.Fatal(err)
		}
	}
}

func TestFleetReflectBranches(t *testing.T) {
	c, a, b, p := reflectFixture(t)
	x := c.investigate(a, b, p, "contradicted", 9)
	if !x.Reflected || x.Original != "repeated_logging" || x.Hypothesis != "workload_change" || x.Check != "compare_traffic" || x.Refute != "stable_traffic" || x.Stop != "checks_complete" || len(x.Steps) != 3 {
		t.Fatalf("%+v", x)
	}
	for i, want := range []string{"comparable_volume", "multiple_lines_per_request", "retries_observed"} {
		if x.Steps[i].Observation != want || x.Steps[i].Detail == "" {
			t.Fatal(x.Steps)
		}
	}
	for _, n := range []int{0, 1, 2} {
		x = c.investigate(a, b, p, "contradicted", n)
		if len(x.Steps) != n || x.Stop != "step_limit" {
			t.Fatal(x)
		}
	}
	p.Hypothesis = "workload_change"
	x = c.investigate(a, b, p, "contradicted", 3)
	if x.Hypothesis != "repeated_logging" || len(x.Steps) != 3 || x.Steps[0].Tool != "compare_request_counts" || x.Steps[1].Tool != "inspect_attempts" || x.Steps[2].Tool != "compare_traffic" {
		t.Fatal(x)
	}
	l, _ := c.lookup(a)
	r, _ := c.lookup(b)
	*l.Retried, *r.Retried = 0, 0
	*r.Requests = 96
	x = c.investigate(a, b, p, "contradicted", 3)
	if x.Steps[1].Observation != "no_retries_observed" || x.Steps[2].Observation != "comparable_volume" {
		t.Fatal(x)
	}
	*l.Affected, *r.Affected = *l.Lines, *r.Lines
	*r.Requests = 97
	x = c.investigate(a, b, p, "contradicted", 3)
	if x.Stop != "checks_complete" || len(x.Steps) != 2 || x.Steps[0].Observation != "one_line_per_request" || x.Steps[1].Observation != "volume_shift" {
		t.Fatal(x)
	}
}

func TestFleetReflectStops(t *testing.T) {
	c, a, b, p := reflectFixture(t)
	for _, v := range []string{"unknown", "supported", ""} {
		if x := c.investigate(a, b, p, v, 3); x.Reflected || x.Hypothesis != "" || x.Stop == "" || len(x.Steps) != 0 {
			t.Fatal(x)
		}
	}
	var absent *verifyChecks
	if x := absent.investigate(a, b, p, "contradicted", 3); !x.Reflected || x.Stop != "missing_or_mismatched_counts" || len(x.Steps) != 0 {
		t.Fatal(x)
	}
	for _, change := range []func(*verifyPoint){
		func(w *verifyPoint) { w.Source = "other" }, func(w *verifyPoint) { w.Service = "other" }, func(w *verifyPoint) { w.Minutes++ },
		func(w *verifyPoint) { w.Window = nil }, func(w *verifyPoint) { w.Start = w.Start.Add(time.Minute) }, func(w *verifyPoint) { w.Window = &fleetWindow{Lines: 101, Labeled: 100, Errors: 22} },
	} {
		mismatched := b
		change(&mismatched)
		if x := c.investigate(a, mismatched, p, "contradicted", 3); x.Stop != "incomparable_windows" || len(x.Steps) > 0 {
			t.Fatal(x)
		}
	}
	r, _ := c.lookup(b)
	*r.Requests = 19
	if x := c.investigate(a, b, p, "contradicted", 3); x.Stop != "low_request_sample" {
		t.Fatal(x)
	}
	*r.Requests = 100
	r.Retried = nil
	c.rows[r.checkWindow] = r
	if x := c.investigate(a, b, p, "contradicted", 3); x.Stop != "missing_retry_counts" || len(x.Steps) != 2 {
		t.Fatal(x)
	}
	*r.Lines = 25
	if x := c.investigate(a, b, p, "contradicted", 3); x.Stop != "missing_or_mismatched_counts" {
		t.Fatal(x)
	}
	p.Signal, p.Hypothesis = "timeout", "deadline_budget"
	if x := c.investigate(a, b, p, "contradicted", 3); !x.Reflected || x.Hypothesis != "downstream_latency" || x.Stop != "manual_review" || len(x.Steps) != 0 {
		t.Fatal(x)
	}
	p.Signal, p.Hypothesis = "retry_storm", "retry_amplification"
	if x := c.investigate(a, b, p, "contradicted", 3); x.Reflected || x.Stop != "manual_review" {
		t.Fatal(x)
	}
	p.Service = "other"
	if x := c.investigate(a, b, p, "contradicted", 3); x.Reflected || x.Stop != "insufficient_evidence" {
		t.Fatal(x)
	}
}
