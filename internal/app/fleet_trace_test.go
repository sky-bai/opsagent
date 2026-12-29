package app

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const (
	traceRoot  = `{"service":"a","id":"private-id","trace":"private-trace","span":"private-root","start_ms":20,"end_ms":180,"signal":"error"}`
	traceChild = `{"service":"b","id":"private-id","trace":"private-trace","span":"private-child","parent":"private-root","start_ms":30,"end_ms":160,"signal":"ok"}`
	traceLeaf  = `{"service":"c","id":"private-other","trace":"private-trace","span":"private-leaf","parent":"private-child","start_ms":40,"end_ms":140,"signal":"error"}`
)

func traceSample(t *testing.T) (fleetReport, fleetRequestExport) {
	t.Helper()
	r := diagnosisFixture(t, fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow),
		fleetServiceInput("b", fleetCleanWindow, fleetErrorWindow), fleetServiceInput("c", fleetCleanWindow, fleetCleanWindow))
	const req = `{"service":"a","id":"private-id","start_ms":10,"end_ms":190,"outcome":"failed"}`
	var d fleetRequestExport
	if err := decodePolicy([]byte(fleetRequestInput(req+","+req, "")), &d); err != nil {
		t.Fatal(err)
	}
	return r, d
}

func traceInput(rows ...string) string {
	return `{"schema":1,"start":"2026-01-01T00:05:00Z","end":"2026-01-01T00:10:00Z","spans":[` + strings.Join(rows, ",") + `]}`
}

func TestFleetTraceLinked(t *testing.T) {
	r, d := traceSample(t)
	d.Requests[1].Service = "b"
	success := d.Requests[0]
	success.ID = "private-other"
	success.Service = "c"
	success.Outcome = "ok"
	d.Requests = append(d.Requests, success)
	// Span aliases are local to a trace, request aliases local to a service.
	other := strings.NewReplacer("private-trace", "other", "private-id", "unique").Replace(traceRoot)
	rows := []string{traceLeaf, traceChild, traceChild, traceRoot, other}
	want := []fleetTraceReview{
		{Service: "a", RelatedServices: []string{"b", "c"}, Spans: 3, Errors: 2, Status: "linked", Duplicates: 1},
		{Service: "b", RelatedServices: []string{"c"}, Spans: 2, Errors: 1, Status: "linked", Duplicates: 1},
	}
	for i := 0; i < 2; i++ {
		got, err := inspectFleetTraces(r, d, fleetFile(t, traceInput(rows...)))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatal(got, err)
		}
		raw, _ := json.Marshal(got)
		var b strings.Builder
		for _, v := range got {
			v.writeText(&b)
		}
		if strings.Contains(string(raw)+b.String(), "private") || b.Len() == 0 {
			t.Fatal("unexpected trace output")
		}
		slices.Reverse(rows)
		slices.Reverse(d.Requests)
	}
}

func TestFleetTraceGaps(t *testing.T) {
	r, d := traceSample(t)
	changed := func(s, a, b string) string { return strings.Replace(s, a, b, 1) }
	cycle := changed(traceRoot, `"signal"`, `"parent":"private-child","signal"`)
	for _, tc := range []struct {
		name string
		rows []string
		want fleetTraceReview
	}{
		{"empty", nil, fleetTraceReview{Status: "missing_entry"}},
		{"wrong service", []string{traceChild}, fleetTraceReview{Status: "missing_entry"}},
		{"one service", []string{traceRoot}, fleetTraceReview{Status: "local_only", Spans: 1, Errors: 1}},
		{"multiple traces", []string{traceRoot, changed(traceRoot, "private-trace", "other")}, fleetTraceReview{Status: "ambiguous_entry"}},
		{"extra root", []string{traceRoot, changed(traceChild, `"parent":"private-root",`, "")}, fleetTraceReview{Status: "ambiguous_entry"}},
		{"cross trace parent", []string{cycle, changed(traceChild, "private-trace", "other")}, fleetTraceReview{Status: "incomplete", MissingParents: 1}},
		{"cycle", []string{cycle, traceChild}, fleetTraceReview{Status: "incomplete", Cycles: 1}},
		{"self parent", []string{changed(cycle, "private-child", "private-root")}, fleetTraceReview{Status: "incomplete", Cycles: 1}},
		{"late child stops branch", []string{traceRoot, changed(traceChild, ":160", ":181"), traceLeaf}, fleetTraceReview{Status: "incomplete", Spans: 1, Errors: 1, TimeMismatch: 1}},
		{"wrong request interval", []string{changed(traceRoot, ":20", ":0"), traceChild}, fleetTraceReview{Status: "incomplete", TimeMismatch: 1}},
		{"coarse child", []string{traceRoot, changed(traceChild, "{", `{"precision_ms":100,`), traceLeaf}, fleetTraceReview{Status: "incomplete", Spans: 1, Errors: 1, PrecisionLimited: 1}},
		{"zero duration", []string{changed(traceRoot, ":180", ":20")}, fleetTraceReview{Status: "incomplete", PrecisionLimited: 1}},
		{"unknown signal", []string{changed(traceRoot, "error", "unknown"), traceChild}, fleetTraceReview{Status: "incomplete", Spans: 2, Unknown: 1, RelatedServices: []string{"b"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := inspectFleetTraces(r, d, fleetFile(t, traceInput(tc.rows...)))
			want := tc.want
			want.Service = "a"
			if want.RelatedServices == nil {
				want.RelatedServices = []string{}
			}
			if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], want) {
				t.Fatal(got, err)
			}
		})
	}
	for i := range d.Requests {
		d.Requests[i].PrecisionMS = 100
	}
	got, err := inspectFleetTraces(r, d, fleetFile(t, traceInput(traceRoot, traceChild)))
	if err != nil || len(got) != 1 || got[0].PrecisionLimited != 1 || got[0].Spans != 0 {
		t.Fatal(got, err)
	}
}

func TestFleetTraceStrict(t *testing.T) {
	r, d := traceSample(t)
	raw := traceInput(traceRoot)
	edit := func(a, b string) string { return strings.Replace(raw, a, b, 1) }
	for i, v := range []string{
		"", raw + raw, raw + strings.Repeat(" ", fleetMaxBytes), edit("schema", "Schema"), edit(`"schema":1`, `"schema":2`), edit("00:05", "00:00"), edit("00:10", "00:11"),
		edit("spans", "items"), edit(`"a"`, `"missing"`), edit("private-id", "private id"), edit("private-trace", ""), edit("private-root", ""),
		edit(`"signal"`, `"parent":"","signal"`), edit(`"signal"`, `"parent":null,"signal"`), edit("error", "bad"),
		edit(`"signal"`, `"trace":"private-other","signal"`), edit(`"signal"`, `"payload":"private","signal"`),
		edit(`"start_ms":20,`, ""), edit(":20", ":-1"), edit(":180", ":19"), edit(":180", ":300001"), edit(`"signal"`, `"precision_ms":1001,"signal"`),
		traceInput(traceRoot, strings.Replace(traceRoot, "error", "ok", 1)),
	} {
		got, err := inspectFleetTraces(r, d, fleetFile(t, v))
		if got != nil || err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("accepted invalid trace input or leaked alias at %d", i)
		}
	}
}

func TestFleetTraceDocumentedCLI(t *testing.T) {
	doc, err := os.ReadFile("../../docs/fleet-trace.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(doc), "```json\n")
	sample, _, end := strings.Cut(rest, "```")
	if !ok || !end {
		t.Fatal("missing JSON example")
	}
	args := []string{"--file", "../../examples/fleet/windows.json", "--traces", fleetFile(t, sample)}
	var b strings.Builder
	if err := fleetCLI(context.Background(), args, &b); err == nil {
		t.Fatal("accepted traces without requests")
	}
	b.Reset()
	args = append(args, "--requests", "../../examples/fleet/requests.json")
	if err := fleetCLI(context.Background(), args, &b); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Traces []fleetTraceReview `json:"traces"`
	}
	if err := json.Unmarshal([]byte(b.String()), &report); err != nil {
		t.Fatal(err)
	}
	want := []fleetTraceReview{
		{Service: "orders", Status: "linked", RelatedServices: []string{"catalog", "payments"}, Spans: 3, Errors: 2},
		{Service: "payments", Status: "linked", RelatedServices: []string{"catalog"}, Spans: 2, Errors: 1},
	}
	if !reflect.DeepEqual(report.Traces, want) {
		t.Fatal(report.Traces)
	}
	_, rest, ok = strings.Cut(rest, "```json\n")
	sample, _, end = strings.Cut(rest, "```")
	if !ok || !end {
		t.Fatal("missing sightings example")
	}
	args[3] = fleetFile(t, sample)
	b.Reset()
	if err := fleetCLI(context.Background(), args, &b); err != nil {
		t.Fatal(err)
	}
	report.Traces = nil
	if err := json.Unmarshal([]byte(b.String()), &report); err != nil {
		t.Fatal(err)
	}
	want = []fleetTraceReview{
		{Service: "orders", Status: "missing_entry", RelatedServices: []string{}, ObservedPeers: []string{"payments"}},
		{Service: "payments", Status: "missing_entry", RelatedServices: []string{}},
	}
	if !reflect.DeepEqual(report.Traces, want) {
		t.Fatal(report.Traces)
	}
}

func TestFleetTraceSightings(t *testing.T) {
	r, d := traceSample(t)
	const sighting = `{"service":"a","id":"private-id","peer":"b"}`
	peerC := strings.Replace(sighting, `"peer":"b"`, `"peer":"c"`, 1)
	add := func(input, sightings string) string {
		return strings.Replace(input, `"spans":`, `"sightings":[`+sightings+`],"spans":`, 1)
	}
	for _, tc := range []struct {
		input, status string
		related       []string
		spanCount     int
	}{
		{traceInput(), "missing_entry", []string{}, 0},
		{traceInput(traceRoot), "local_only", []string{}, 1},
		{traceInput(traceRoot, traceChild), "linked", []string{"b"}, 2},
	} {
		got, err := inspectFleetTraces(r, d, fleetFile(t, add(tc.input, strings.Join([]string{peerC, sighting, peerC}, ","))))
		if err != nil || len(got) != 1 || got[0].Status != tc.status || !slices.Equal(got[0].ObservedPeers, []string{"b", "c"}) ||
			!slices.Equal(got[0].RelatedServices, tc.related) || got[0].Spans != tc.spanCount || got[0].Duplicates != 0 {
			t.Fatal(got, err)
		}
		var b strings.Builder
		got[0].writeText(&b)
		raw, _ := json.Marshal(got)
		if !strings.Contains(b.String(), "仅同编号") || !strings.Contains(string(raw), `"observed_peers":["b","c"]`) || strings.Contains(b.String()+string(raw), "private") {
			t.Fatal("sighting output missing warning or leaking an alias")
		}
	}
	d.Requests[1].ID = "control"
	d.Requests[1].Outcome = "ok"
	for i, invalid := range []string{
		`{}`, `null`, strings.Replace(sighting, `"a"`, `"c"`, 1), strings.Replace(sighting, `"a"`, `"missing"`, 1),
		strings.Replace(sighting, `"b"`, `"a"`, 1), strings.Replace(sighting, `"b"`, `"absent"`, 1),
		strings.Replace(sighting, "private-id", "control", 1), strings.Replace(sighting, "private-id", "missing", 1),
		strings.Replace(sighting, `"peer"`, `"extra":"private","peer"`, 1),
		strings.Repeat(sighting+",", 2048) + sighting,
	} {
		got, err := inspectFleetTraces(r, d, fleetFile(t, add(traceInput(), invalid)))
		if got != nil || err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("accepted or exposed invalid sighting %d", i)
		}
	}
}
