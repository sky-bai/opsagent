package app

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestFleetRequestsExample(t *testing.T) {
	data, err := readExport("../../examples/fleet/windows.json", readFleet)
	if err != nil {
		t.Fatal(err)
	}
	r := data.analyze()
	checks, err := verifyFleetRequests(r, "../../examples/fleet/requests.json")
	if err != nil || len(checks) != 6 {
		t.Fatal(err, checks)
	}
	orders, payments := checks[1], checks[3]
	if orders.Kind != "redis" || orders.Service != "orders" || orders.Failed != 1 || orders.Successful != 1 || orders.FailedMatched != 1 || orders.SuccessfulMatched != 0 || orders.Errors != 1 || orders.Slow != 1 || orders.InRequest != 3 || orders.Keywords != 1 || orders.Status != "compared" {
		t.Fatal(orders)
	}
	if payments.Kind != "mysql" || payments.Service != "payments" || payments.Failed != 1 || payments.Successful != 1 || payments.FailedMatched != 0 || payments.SuccessfulMatched != 1 || payments.Keywords != 1 || payments.Status != "controls_only" {
		t.Fatal(payments)
	}
	if checks[4].Status != "no_linked_signal" || checks[4].FailedMatched != 0 {
		t.Fatal("same ID crossed service boundary", checks[4])
	}
	slices.Reverse(r.Services)
	again, err := verifyFleetRequests(r, "../../examples/fleet/requests.json")
	if err != nil || !slices.Equal(again, checks) {
		t.Fatal(again, err)
	}
}

func fleetRequestInput(requests, events string) string {
	return `{"schema":1,"start":"2026-01-01T00:05:00Z","end":"2026-01-01T00:10:00Z","requests":[` + requests + `],"events":[` + events + `]}`
}

func TestFleetRequestsCoverage(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow), fleetServiceInput("b", "null", fleetErrorWindow))
	const req = `{"service":"a","id":"private-id","start_ms":0,"end_ms":20,"outcome":"failed"}`
	const event = `{"service":"a","id":"private-id","start_ms":0,"end_ms":20,"kind":"mysql","signal":"error"}`
	unknown := strings.NewReplacer("private-id", "other", "failed", "unknown").Replace(req)
	rows := []string{
		event, event,
		strings.Replace(event, "private-id", "other", 1),
		strings.Replace(event, "private-id", "missing", 1),
		strings.Replace(event, `"start_ms":0`, `"start_ms":20`, 1),
		strings.Replace(event, `"end_ms":20`, `"end_ms":21`, 1),
		strings.Replace(event, `"end_ms":20`, `"end_ms":0`, 1),
	}
	checks, err := verifyFleetRequests(r, fleetFile(t, fleetRequestInput(req+","+req+","+unknown, strings.Join(rows, ","))))
	if err != nil || len(checks) != 6 {
		t.Fatal(err)
	}
	want := fleetRequestCheck{Service: "a", Kind: "mysql", Failed: 1, FailedMatched: 1, Errors: 2, InRequest: 3, DuplicateRequests: 1, DuplicateEvents: 1, Unlinked: 1, TimeMismatch: 2, AtRequestEnd: 1, Unknown: 1, UnknownEvents: 1, Status: "no_controls"}
	if checks[0] != want || checks[3].Status != "no_requests" {
		t.Fatal(checks)
	}
	raw, _ := json.Marshal(checks)
	if bytes.Contains(raw, []byte("private-id")) {
		t.Fatal("ID leaked")
	}
	checks, err = verifyFleetRequests(r, fleetFile(t, fleetRequestInput(req, "")))
	if err != nil || checks[0].Status != "no_linked_signal" || checks[0].FailedMatched != 0 {
		t.Fatal(err, checks)
	}
	checks, err = verifyFleetRequests(r, fleetFile(t, fleetRequestInput(unknown, "")))
	if err != nil || checks[0].Status != "no_failures" {
		t.Fatal(err, checks)
	}
	checks, err = verifyFleetRequests(r, fleetFile(t, fleetRequestInput("", event)))
	if err != nil || checks[0].Status != "no_requests" || checks[0].Unlinked != 1 {
		t.Fatal(err, checks)
	}
}

func TestFleetRequestsStrict(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow), fleetServiceInput("quiet", fleetCleanWindow, fleetCleanWindow))
	const req = `{"service":"a","id":"private-id","start_ms":0,"end_ms":300000,"outcome":"failed"}`
	const event = `{"service":"a","id":"private-id","start_ms":1,"end_ms":12,"kind":"mysql","signal":"error"}`
	valid := fleetRequestInput(req, event)
	if got, err := verifyFleetRequests(r, fleetFile(t, valid+strings.Repeat(" ", fleetMaxBytes-len(valid)))); err != nil || got[0].Errors != 1 {
		t.Fatal(got, err)
	}
	edit := func(a, b string) string { return strings.Replace(valid, a, b, 1) }
	for i, raw := range []string{
		"", valid + valid, valid + strings.Repeat(" ", fleetMaxBytes+1-len(valid)),
		edit("schema", "Schema"), edit(`"schema":1`, `"schema":1,"schema":1`),
		edit("00:05", "00:04"), edit("00:10", "00:11"), edit("failed", "ignored"),
		edit("private-id", "private id"), edit(`"a"`, `"quiet"`), edit(`"a"`, `"missing"`),
		edit(`"start_ms":0,`, ""), edit(`"end_ms":12,`, ""), edit("300000", "300001"), edit("300000", "0"),
		edit(`"start_ms":1`, `"start_ms":13`), edit(`"start_ms":1`, `"start_ms":-1`),
		edit("mysql", "db"), edit("error", "keyword-maybe"), edit("events", "payload"),
		edit(`"kind"`, `"value":"private-id","kind"`), edit(`"id"`, `"id":null,"id"`),
		fleetRequestInput(req+","+strings.Replace(req, "failed", "ok", 1), event),
		fleetRequestInput(req+","+strings.Replace(req, "300000", "20", 1), event),
		fleetRequestInput(req, strings.Replace(event, `"a"`, `"quiet"`, 1)),
		fleetRequestInput(strings.Repeat(req+",", 1024)+req, ""),
		fleetRequestInput("", strings.Repeat(event+",", 2048)+event),
	} {
		got, err := verifyFleetRequests(r, fleetFile(t, raw))
		if err == nil || got != nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("invalid sample %d was accepted or leaked", i)
		}
	}
	path := fleetFile(t, valid)
	if err := os.Symlink(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyFleetRequests(r, path+".link"); err == nil {
		t.Fatal("accepted symlink")
	}
}

func TestFleetRequestsApplicationEvents(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow), fleetServiceInput("b", fleetCleanWindow, fleetErrorWindow))
	const req = `{"service":"a","id":"f","start_ms":10,"end_ms":20,"outcome":"failed"}`
	const app = `{"service":"a","id":"f","start_ms":10,"end_ms":10,"kind":"application","signal":"error"}`
	requests := strings.Join([]string{req,
		strings.NewReplacer(`"f"`, `"u"`, "failed", "unknown").Replace(req),
		strings.NewReplacer(`"f"`, `"o"`, "failed", "ok").Replace(req),
	}, ",")
	events := []string{app, app,
		strings.Replace(app, `"f"`, `"o"`, 1),
		strings.Replace(app, `"f"`, `"u"`, 1),
		strings.Replace(app, `"f"`, `"x"`, 1),
		strings.ReplaceAll(app, ":10", ":20"),
	}
	checks, err := verifyFleetRequests(r, fleetFile(t, fleetRequestInput(requests, strings.Join(events, ","))))
	want := fleetRequestCheck{Service: "a", Kind: "application", Failed: 1, Successful: 1, Unknown: 1, FailedMatched: 1, SuccessfulMatched: 1, Errors: 1, InRequest: 3, Unlinked: 1, TimeMismatch: 1, AtRequestEnd: 1, UnknownEvents: 1, DuplicateEvents: 1, Status: "compared"}
	if err != nil || len(checks) != 7 || checks[3] != want || checks[4].Service != "b" {
		t.Fatal(err, checks)
	}
	for _, c := range checks {
		if c.Kind != "application" && (c.InRequest != 0 || c.Errors != 0 || c.FailedMatched != 0) {
			t.Fatal("application event counted as a dependency", c)
		}
	}
	for _, signal := range []string{"slow", "keyword"} {
		if _, err := verifyFleetRequests(r, fleetFile(t, fleetRequestInput(req, strings.Replace(app, "error", signal, 1)))); err == nil {
			t.Fatal("accepted application signal", signal)
		}
	}
}

func TestFleetRequestsPrecision(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow))
	const req = `{"service":"a","id":"r","start_ms":100,"end_ms":200,"precision_ms":10,"outcome":"failed"}`
	const atEnd = `{"service":"a","id":"r","start_ms":200,"end_ms":200,"kind":"mysql","signal":"error"}`
	const inside = `{"service":"a","id":"r","start_ms":190,"end_ms":199,"kind":"mysql","signal":"slow"}`
	rows := []string{
		atEnd, atEnd,
		strings.Replace(atEnd, `"r"`, `"missing"`, 1),
		strings.ReplaceAll(atEnd, ":200", ":100"),
		strings.ReplaceAll(atEnd, ":200", ":91"),
		strings.ReplaceAll(atEnd, ":200", ":90"),
		inside,
		strings.Replace(inside, ":199", ":210", 1),
	}
	got, err := verifyFleetRequests(r, fleetFile(t, fleetRequestInput(req, strings.Join(rows, ","))))
	want := fleetRequestCheck{Service: "a", Kind: "mysql", Failed: 1, InRequest: 2, TimeMismatch: 4,
		AtRequestEnd: 1, PrecisionLimited: 4, PrecisionLimitedInside: 2, DuplicateEvents: 1, Unlinked: 1, Status: "no_linked_signal"}
	if err != nil || len(got) != 3 || got[0] != want {
		t.Fatal(err, got)
	}
	r.RequestChecks = got
	for _, suggestion := range suggestFleetRepairs(r) {
		if suggestion.Status == "candidate" {
			t.Fatal("uncertain timing promoted a dependency", suggestion)
		}
	}
	for _, precision := range []string{"", `,"precision_ms":0`, `,"precision_ms":1`} {
		exact := strings.Replace(req, `,"precision_ms":10`, precision, 1)
		got, err = verifyFleetRequests(r, fleetFile(t, fleetRequestInput(exact, strings.Join(rows, ","))))
		if err != nil || got[0].PrecisionLimited != 0 || got[0].PrecisionLimitedInside != 0 || got[0].FailedMatched != 1 || got[0].Errors != 1 || got[0].Slow != 1 || got[0].AtRequestEnd != 1 || got[0].TimeMismatch != 4 {
			t.Fatal(precision, err, got)
		}
	}
}

func TestFleetRequestsPrecisionBothSources(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow))
	const req = `{"service":"a","id":"r","start_ms":0,"end_ms":1000,"precision_ms":10,"outcome":"failed"}`
	const span = `{"service":"a","id":"r","start_ms":108,"end_ms":892,"precision_ms":100,"kind":"redis","signal":"error"}`
	// The combined margin is 108 ms. A duration may end at the contracted
	// boundary, but a point event there falls outside the contracted interval.
	control := strings.NewReplacer(`"r"`, `"c"`, `"failed"`, `"ok"`).Replace(req)
	point := strings.Replace(span, ":108", ":892", 1)
	rows := []string{
		span, point,
		strings.Replace(span, ":108", ":107", 1),
		strings.Replace(span, ":892", ":893", 1),
		strings.Replace(point, `"r"`, `"c"`, 1),
		strings.NewReplacer(`"redis"`, `"application"`, `"precision_ms":100`, `"precision_ms":1000`).Replace(span),
	}
	got, err := verifyFleetRequests(r, fleetFile(t, fleetRequestInput(req+","+control, strings.Join(rows, ","))))
	want := fleetRequestCheck{Service: "a", Kind: "redis", Failed: 1, Successful: 1, InRequest: 5, PrecisionLimited: 4, PrecisionLimitedInside: 4, FailedMatched: 1, Errors: 1, Status: "compared"}
	if err != nil || len(got) != 4 || got[1] != want || got[3].Kind != "application" || got[3].PrecisionLimitedInside != 1 || got[3].Errors != 0 {
		t.Fatal(err, got)
	}
}

func TestFleetRequestsPrecisionInput(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetCleanWindow, fleetErrorWindow))
	const req = `{"service":"a","id":"r","start_ms":0,"end_ms":20,"outcome":"failed"}`
	const event = `{"service":"a","id":"r","start_ms":20,"end_ms":20,"kind":"mq","signal":"error","precision_ms":10}`
	got, err := verifyFleetRequests(r, fleetFile(t, fleetRequestInput(req, event)))
	if err != nil || got[2].PrecisionLimited != 1 || got[2].PrecisionLimitedInside != 0 || got[2].AtRequestEnd != 1 {
		t.Fatal(err, got)
	}
	bad := []string{
		fleetRequestInput(req+","+strings.Replace(req, "{", `{"precision_ms":10,`, 1), event),
		fleetRequestInput(req, event+","+strings.Replace(event, ":10", ":100", 1)),
		fleetRequestInput(strings.Replace(req, "{", `{"precision_ms":-1,`, 1), event),
	}
	for _, v := range []string{"-1", "1001", "1.2", "null", `"10"`, `1,"precision_ms":10`} {
		bad = append(bad, fleetRequestInput(req, strings.Replace(event, ":10", ":"+v, 1)))
	}
	for i, raw := range bad {
		if v, err := verifyFleetRequests(r, fleetFile(t, raw)); err == nil || v != nil {
			t.Fatalf("accepted invalid precision sample %d", i)
		}
	}
}
