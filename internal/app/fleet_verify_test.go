package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const verifyExample = "../../examples/fleet-verify/"

func TestFleetVerifyExample(t *testing.T) {
	args := []string{"verify", "--dir", verifyExample + "windows", "--reviews", verifyExample + "reviews", "--checks", verifyExample + "checks.json", "--memory", verifyExample + "memory.json", "--environment", "lab"}
	var b bytes.Buffer
	run := func(extra ...string) {
		t.Helper()
		b.Reset()
		if err := fleetCLI(context.Background(), append(args, extra...), &b); err != nil {
			t.Fatal(err)
		}
	}
	run()
	var r verificationReport
	if err := json.Unmarshal(b.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	q := r.Quality
	if r.RootCause != "unknown" || q.Predictions != 1 || q.Contradicted != 1 || q.Reflections != 1 || q.SupportRate == nil || *q.SupportRate != 0 || *q.ReflectionRate != 1 || q.Tokens != 420 || q.Valid != 1 || q.Reservations != 1 {
		t.Fatal(q)
	}
	v := r.Results[0]
	if v.Memory[0].ID != "KB-1401" || v.Investigation.Hypothesis != "workload_change" || len(v.Investigation.Steps) != 3 || r.Incidents[0].Recurrences != 1 {
		t.Fatal(v)
	}
	run("--format", "markdown", "--max-steps", "1")
	if !strings.Contains(b.String(), "step_limit") || !strings.Contains(b.String(), "KB-1401") || strings.Contains(b.String(), "retries_observed") {
		t.Fatal(b.String())
	}
	for _, extra := range [][]string{{"--format", "html"}, {"--max-steps", "4"}, {"--review", "ollama-cloud"}} {
		b.Reset()
		if err := fleetCLI(context.Background(), append(args, extra...), &b); err == nil || b.Len() > 0 {
			t.Fatal(extra)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (verifyOptions{dir: verifyExample + "windows"}).run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func verifyFixture(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(verifyExample + path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func verifySave(t *testing.T, dir, name string, b []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestFleetVerifyBoundaries(t *testing.T) {
	o := verifyOptions{dir: t.TempDir(), reviews: verifyExample + "reviews", limit: 3}
	for _, test := range []struct {
		name string
		w    *fleetWindow
		want string
	}{
		{"missing", nil, "unknown"}, {"low", &fleetWindow{19, 19, 0}, "unknown"}, {"partial", &fleetWindow{100, 99, 1}, "unknown"},
		{"volume", &fleetWindow{121, 121, 0}, "unknown"}, {"quiet", &fleetWindow{80, 80, 0}, "supported"}, {"still present", &fleetWindow{120, 120, 1}, "contradicted"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var f fleetExport
			if err := json.Unmarshal(verifyFixture(t, "windows/orders.json"), &f); err != nil {
				t.Fatal(err)
			}
			f.Services[0].Windows[2] = test.w
			b, _ := json.Marshal(f)
			verifySave(t, o.dir, "input.json", b)
			r, err := o.run(context.Background())
			if err != nil || r.Results[0].Verdict != test.want || (test.want == "unknown") != (r.Quality.SupportRate == nil) {
				t.Fatal(err, r)
			}
		})
	}
	w := verifyFixture(t, "windows/orders.json")
	verifySave(t, o.dir, "input.json", bytes.Replace(w, []byte(`"app"`), []byte(`"other"`), 1))
	r, err := o.run(context.Background())
	if err != nil || r.Results[0].Reason != "missing_origin" {
		t.Fatal(err, r)
	}
	verifySave(t, o.dir, "input.json", bytes.Replace(w, []byte(`"errors": 20`), []byte(`"errors": 19`), 1))
	if _, err := o.run(context.Background()); !errors.Is(err, errDailyOverlap) {
		t.Fatal(err)
	}
}

func TestFleetVerifyDedup(t *testing.T) {
	o := verifyOptions{dir: t.TempDir(), reviews: t.TempDir(), limit: 3}
	w := verifyFixture(t, "windows/orders.json")
	p := verifyFixture(t, "reviews/first.json")
	for _, f := range []string{"a.json", "b.json"} {
		verifySave(t, o.dir, f, w)
		verifySave(t, o.reviews, f, p)
	}
	r, err := o.run(context.Background())
	if err != nil || r.Quality.Duplicates != 1 || r.Quality.Tokens != 420 || r.Incidents[0].ErrorWindows != 3 {
		t.Fatal(r, err)
	}
	verifySave(t, o.reviews, "b.json", bytes.Replace(p, []byte("transient"), []byte("persists"), 1))
	if _, err = o.run(context.Background()); !errors.Is(err, errVerifyInput) {
		t.Fatal(err)
	}
	o.reviews = ""
	verifySave(t, o.dir, "b.json", bytes.Replace(w, []byte("00:00:00Z"), []byte("00:01:00Z"), 1))
	if _, err = o.run(context.Background()); !errors.Is(err, errDailyOverlap) {
		t.Fatal(err)
	}
	verifySave(t, o.dir, "b.json", w)
	r, err = o.run(context.Background())
	if err != nil || r.Quality.ValidRate != nil || r.Quality.ReflectionRate != nil || r.Quality.SupportRate != nil {
		t.Fatal(r, err)
	}
	if err = os.Symlink("b.json", filepath.Join(o.dir, "link.json")); err != nil {
		t.Fatal(err)
	}
	if _, err = o.run(context.Background()); !errors.Is(err, errDailyDir) {
		t.Fatal(err)
	}
}

func TestFleetVerifyOutcomes(t *testing.T) {
	q := verifyQuality{Gates: map[string]int{}}
	for _, p := range []fleetProposal{
		{Source: "rules", Gate: "unchanged_evidence"},
		{Source: "rules", Gate: "reserved", Model: "test", Fallback: "timeout"},
		{Source: "model", Gate: "manual", Model: "test", Hypothesis: "stop", Usage: &cloudUsage{30, 5, 35}},
	} {
		if !validReviewOutcome(p) {
			t.Fatal(p)
		}
		q.record(p)
	}
	if q.Reviews != 3 || q.ModelRuns != 2 || q.Reservations != 1 || q.Valid != 1 || q.Tokens != 35 || q.UnknownUsage != 1 || q.Fallbacks != 1 {
		t.Fatal(q)
	}
	p := string(verifyFixture(t, "reviews/first.json"))
	for from, to := range map[string]string{
		`"count": 20`: `"count": 21`, `"evidence": 1`: `"evidence": 3`, `"total_tokens": 420`: `"total_tokens": 419`, `"transient"`: `"coincident"`, `"repeated_logging"`: `"downstream_latency"`, `"reserved"`: `"preview"`, `"unknown"`: `"confirmed"`, `"model": "`: `"gate": "manual", "model": "`,
	} {
		if _, err := readVerifyReview(strings.NewReader(strings.Replace(p, from, to, 1))); err == nil {
			t.Fatal(from)
		}
	}
}

func TestFleetVerifySignals(t *testing.T) {
	v := verifyReview{before: incidentPoint(5, &fleetWindow{100, 100, 20}), proposal: fleetProposal{Signal: "timeout", Prediction: "persists"}}
	next := incidentPoint(10, &fleetWindow{100, 100, 2})
	dir := t.TempDir()
	path := filepath.Join(dir, "extra.json")
	line := `{"schema":1,"rows":[{"service":"orders","source":"app","start":"2026-01-01T00:10:00Z","minutes":5,"signal":"timeout","operations":40,"matched":2}]}`
	verifySave(t, dir, "extra.json", []byte(line))
	o, err := readObservations(path)
	if err != nil {
		t.Fatal(err)
	}
	if verdict, _ := o.verdict(v, next); verdict != "supported" {
		t.Fatal(verdict)
	}
	next.Start = next.Start.Add(5 * time.Minute)
	if verdict, _ := o.verdict(v, next); verdict != "unknown" {
		t.Fatal(verdict)
	}
	for _, bad := range []string{`"matched":41`, `"matched":-1`, `"matched":2,"overlap":1`, `"matched":2,"related_signal":"retry_storm","other":40,"overlap":0`} {
		verifySave(t, dir, "extra.json", []byte(strings.Replace(line, `"matched":2`, bad, 1)))
		if _, err := readObservations(path); !errors.Is(err, errObservation) {
			t.Fatal(err, bad)
		}
	}
}
