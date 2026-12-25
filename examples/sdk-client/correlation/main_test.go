package main

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/sky-bai/opsagent/pkg/correlation"
)

func sample(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".jsonl")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRetry(t *testing.T) {
	log := sample(t, "retry")
	trace := strings.Repeat("a", 32)
	r, err := correlation.Replay(strings.NewReader(log), trace)
	if err != nil {
		t.Fatal(err)
	}
	if r.Duplicates != 1 || r.Attempts != 2 || r.Failed5xx != 1 || len(r.Steps) != 3 {
		t.Fatal(r)
	}
	g := r.Steps[0]
	if g.Status != 200 || g.Covered != 1000 || g.Uncovered != 100 || !slices.Equal(g.Gaps, []correlation.Interval{{Start: 0, End: 20}, {Start: 820, End: 880}, {Start: 1080, End: 1100}}) {
		t.Fatal(g)
	}
	if r.Steps[1].Status != 503 || r.Steps[2].Status != 200 || r.Steps[1].Parent != 1 || r.Steps[2].Parent != 1 {
		t.Fatal(r)
	}
	raw, err := json.Marshal(r)
	if err != nil || strings.Contains(string(raw), trace) || strings.Contains(string(raw), "order-demo") || strings.Contains(string(raw), strings.Repeat("1", 16)) {
		t.Fatal("unexpected identifier in output")
	}
	lines := strings.Split(strings.TrimSpace(log), "\n")
	slices.Reverse(lines)
	reversed, err := correlation.Replay(strings.NewReader(strings.Join(lines, "\n")), trace)
	if err != nil || !reflect.DeepEqual(r, reversed) {
		t.Fatal("input order changed result")
	}
	other, err := correlation.Replay(strings.NewReader(log), strings.Repeat("b", 32))
	if err != nil || other.Attempts != 1 || other.Steps[0].Status != 502 || len(other.Steps) != 2 {
		t.Fatal(other, err)
	}
}

func TestParallel(t *testing.T) {
	r, err := correlation.Replay(strings.NewReader(sample(t, "parallel")), strings.Repeat("c", 32))
	if err != nil || len(r.Steps) != 6 {
		t.Fatal(r, err)
	}
	g, o := r.Steps[0], r.Steps[1]
	var sum int64
	for _, s := range r.Steps[2:] {
		if s.Parent != o.Number {
			t.Fatal(s)
		}
		sum += s.Duration
	}
	if sum != 8000 || g.Duration != 5000 || g.Uncovered != 100 || o.Duration != 4900 || o.Covered != 4700 || o.Uncovered != 200 ||
		!slices.Equal(o.Gaps, []correlation.Interval{{Start: 50, End: 100}, {Start: 4800, End: 4950}}) {
		t.Fatal(r)
	}
}

func TestRejectBrokenTrace(t *testing.T) {
	lines := strings.Split(strings.TrimSpace(sample(t, "retry")), "\n")
	second, first, root := lines[0], lines[2], lines[3]
	base := strings.Join([]string{root, first, second}, "\n")
	id := func(digit string) string { return strings.Repeat(digit, 16) }
	change := func(from, to string) string { return strings.Replace(base, from, to, 1) }
	for name, input := range map[string]string{
		"missing attempt":  root + "\n" + first,
		"missing parent":   change(`"parent_span_id":"`+id("1"), `"parent_span_id":"`+id("9")),
		"mixed request":    change("order-demo", "different"),
		"conflicting copy": base + "\n" + strings.Replace(first, "503", "504", 1),
		"two roots":        base + "\n" + strings.Replace(root, id("1"), id("5"), 1),
		"wrong ordinal":    change(`"attempt":1`, `"attempt":2`),
		"overlap":          change("880", "810"),
		"outside":          change("1080", "1180"),
		"missing start":    change(`"start_ms":0,`, ""),
		"duplicate field":  change(`"start_ms":0`, `"start_ms":0,"start_ms":0`),
		"null":             change(`"start_ms":0`, `"start_ms":null`),
		"zero id":          change(id("1"), id("0")),
		"unknown field":    change(`"start_ms":0`, `"start_ms":0,"note":"order-demo"`),
		"trailing record":  base + " {}",
		"too many":         strings.Repeat(root+"\n", 513),
		"line too long":    strings.Repeat(" ", 4096) + base,
		"empty":            "",
	} {
		t.Run(name, func(t *testing.T) {
			r, err := correlation.Replay(strings.NewReader(input), strings.Repeat("a", 32))
			if err == nil || strings.Contains(err.Error(), "order-demo") || !reflect.DeepEqual(r, correlation.Report{}) {
				t.Fatalf("expected failure without a report: %+v %v", r, err)
			}
		})
	}
}

func TestDisconnectedCycle(t *testing.T) {
	// Equal intervals pass the containment check, isolating the graph check.
	log := strings.Replace(sample(t, "parallel"), `"start_ms":300,"end_ms":3300`, `"start_ms":100,"end_ms":4100`, 1)
	for _, pair := range [][2]string{{"3", "5"}, {"5", "3"}} {
		key := `"span_id":"` + strings.Repeat(pair[0], 16) + `","parent_span_id":"`
		log = strings.Replace(log, key+strings.Repeat("2", 16), key+strings.Repeat(pair[1], 16), 1)
	}
	if _, err := correlation.Replay(strings.NewReader(log), strings.Repeat("c", 32)); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatal(err)
	}
}

func TestWriteReport(t *testing.T) {
	var out strings.Builder
	trace := strings.Repeat("a", 32)
	if err := writeReport(strings.NewReader(sample(t, "retry")), &out, trace); err != nil {
		t.Fatal(err)
	}
	var r correlation.Report
	if err := json.Unmarshal([]byte(out.String()), &r); err != nil || r.Attempts != 2 || r.Failed5xx != 1 || len(r.Steps) != 3 {
		t.Fatal("unexpected JSON report")
	}
	out.Reset()
	if err := writeReport(strings.NewReader("{}"), &out, trace); err == nil || out.Len() != 0 {
		t.Fatal("expected failure without a partial report")
	}
}

func TestEmbeddedTracesMatchExamples(t *testing.T) {
	embedded, err := os.ReadFile("../../../internal/app/trace_samples.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if string(embedded) != sample(t, "parallel")+sample(t, "retry") {
		t.Fatal("embedded traces differ from the correlation fixtures")
	}
}
