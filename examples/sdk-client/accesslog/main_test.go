package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sky-bai/opsagent/pkg/provider"
)

func sample(format string) options {
	return options{format: format, end: time.Date(2026, 1, 8, 6, 15, 0, 0, time.UTC), previous: 20, current: 20}
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEquivalentExports(t *testing.T) {
	var first result
	for _, f := range []struct{ format, file string }{{"app", "app.jsonl"}, {"gateway", "gateway.txt"}} {
		out, err := replay(context.Background(), strings.NewReader(fixture(t, f.file)), sample(f.format))
		if err != nil {
			t.Fatal(err)
		}
		if out.Counts != (counts{Lines: 44, OtherRoute: 2, Outside: 2, Previous: 20, Current: 20}) {
			t.Fatal(out.Counts)
		}
		r := out.Report
		values := map[string]int{"previous_p95_ms": 120, "p95_ms": 3200, "requests": 20, "errors_5xx": 1}
		if r.Service != service || len(r.Evidence) == 0 || r.Evidence[0].Tool != "api" ||
			!maps.Equal(r.Evidence[0].Values, values) || len(r.Evidence[0].Signals) != 2 ||
			len(r.Findings) != 0 || !slices.Equal(r.Missing, []string{"host", "logs", "db", "sql"}) {
			t.Fatalf("unexpected report: %+v", r)
		}
		if f.format == "app" {
			first = out
		} else if !reflect.DeepEqual(first, out) {
			t.Fatal("different reports")
		}
	}
}

func TestBoundaryAndProjection(t *testing.T) {
	o := sample("gateway")
	o.previous, o.current = 1, 1
	log := "2026-01-08T14:00:00+08:00 GET /orders/789123?note=discard-me 500 0.002\n" +
		"2026-01-08T06:15:00Z GET /orders/2 500 5\n" +
		"2026-01-08T05:45:00Z GET /orders/1 200 0.001"
	out, err := replay(context.Background(), strings.NewReader(log), o)
	if err != nil {
		t.Fatal(err)
	}
	v := out.Report.Evidence[0].Values
	if v["p95_ms"] != 2 || v["previous_p95_ms"] != 1 || v["errors_5xx"] != 1 || out.Counts.Outside != 1 {
		t.Fatal(out)
	}
	b, err := json.Marshal(out)
	if err != nil || strings.Contains(string(b), "789123") || strings.Contains(string(b), "discard-me") {
		t.Fatal("unexpected output")
	}
}

func TestRejectsPartialOrAmbiguousExports(t *testing.T) {
	log := fixture(t, "gateway.txt")
	for _, bad := range []string{"", log + log, strings.Replace(log, "0.085", "invalid", 1),
		log + "not-a-record?note=discard-me", log + strings.Repeat("x", maxLine)} {
		out, err := replay(context.Background(), strings.NewReader(bad), sample("gateway"))
		if err == nil || !reflect.DeepEqual(out, result{}) || strings.Contains(err.Error(), "discard-me") {
			t.Fatal("expected safe failure")
		}
	}
	o := sample("gateway")
	o.end = o.end.Add(time.Second)
	if _, err := replay(context.Background(), strings.NewReader(log), o); err == nil {
		t.Fatal("accepted a rolling window")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := replay(ctx, strings.NewReader(log), sample("gateway")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestWindowIsolation(t *testing.T) {
	end := sample("app").end
	ws := windows{bucket{durations: []int{1}}.window(end.Add(-span)), bucket{durations: []int{2}}.window(end)}
	for _, q := range []provider.Query{
		{Service: "different", Start: end.Add(-span), End: end},
		{Service: service, Start: end.Add(-span), End: end.Add(time.Second)},
	} {
		if _, err := ws.Fetch(context.Background(), q); err == nil {
			t.Fatal("unmatched query accepted")
		}
	}
}

// One user request can create multiple attempts. Compare these populations separately.
func TestRetryChangesTheDenominator(t *testing.T) {
	app := `{"at":"2026-01-08T05:59:00Z","method":"GET","route":"/orders/:id","status":200,"elapsed_ms":100}
{"at":"2026-01-08T06:03:00Z","method":"GET","route":"/orders/:id","status":503,"elapsed_ms":800}
{"at":"2026-01-08T06:03:01Z","method":"GET","route":"/orders/:id","status":200,"elapsed_ms":200}`
	gateway := "2026-01-08T05:59:00Z GET /orders/1 200 0.100\n2026-01-08T06:03:00Z GET /orders/42 200 1.100"
	for _, tc := range []struct {
		format, log             string
		requests, failures, p95 int
	}{
		{"app", app, 2, 1, 800},
		{"gateway", gateway, 1, 0, 1100},
	} {
		o := sample(tc.format)
		o.previous, o.current = 1, tc.requests
		r, err := replay(context.Background(), strings.NewReader(tc.log), o)
		if err != nil {
			t.Fatal(err)
		}
		v := r.Report.Evidence[0].Values
		if v["requests"] != tc.requests || v["errors_5xx"] != tc.failures || v["p95_ms"] != tc.p95 {
			t.Fatalf("%s: %v", tc.format, v)
		}
		t.Logf("%s requests=%d 5xx=%d p95=%dms", tc.format, v["requests"], v["errors_5xx"], v["p95_ms"])
	}
}
