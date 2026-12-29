package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const fleetInventoryFixture = `{
	"schema":1, "start":"2026-01-01T08:00:00+08:00", "end":"2026-01-01T00:10:00Z",
	"ready":["other","cart","stock","mail","worker","unseen"],
	"mappings":[
		{"identity":"cart","service":"runtime","kind":"container"},
		{"identity":"cart","service":"legacy","kind":"direct"},
		{"identity":"cart","service":"legacy","kind":"direct"},
		{"identity":"cart","service":"trace","kind":"otel"},
		{"identity":"stock","service":"query","kind":"direct"},
		{"identity":"mail","service":"email","kind":"container"},
		{"identity":"worker","service":"job","kind":"otel"},
		{"identity":"unseen","service":"blank","kind":"otel"}
	]
}`

func TestFleetInventoryUnion(t *testing.T) {
	r := diagnosisFixture(t,
		fleetServiceInput("runtime", fleetCleanWindow, "null"),
		fleetServiceInput("legacy", fleetErrorWindow, fleetZeroWindow),
		fleetServiceInput("trace", "null", fleetPartialWindow),
		fleetServiceInput("email", fleetCleanWindow, fleetZeroWindow),
		fleetServiceInput("query", "null", fleetErrorWindow),
		fleetServiceInput("job", fleetErrorWindow, "null"),
		fleetServiceInput("blank", fleetZeroWindow, "null"),
		fleetServiceInput("other", fleetCleanWindow, fleetErrorWindow),
		fleetServiceInput("cart-2", fleetErrorWindow, fleetErrorWindow),
	)
	x, err := inspectFleetInventory(r, fleetFile(t, fleetInventoryFixture))
	if err != nil {
		t.Fatal(err)
	}
	if x.Ready != 6 || x.Mapped != 5 || x.CoveredAny != 4 || x.CoveredLatest != 2 || x.CoveredAll != 1 ||
		!slices.Equal(x.UnmappedSources, []string{"cart-2", "other"}) {
		t.Fatalf("wrong denominator or alias attribution: %+v", x)
	}
	want := []fleetInventoryCounts{
		{Covered: 3, Empty: 1, Missing: 1, Unmapped: 1},
		{Covered: 2, Empty: 1, Missing: 2, Unmapped: 1},
	}
	if !slices.Equal(x.Windows, want) || len(x.Identities) != 6 || x.Identities[0].Identity != "cart" || len(x.Identities[0].Sources) != 3 {
		t.Fatalf("wrong coverage: %+v", x)
	}
	got := map[string][]string{}
	for _, id := range x.Identities {
		got[id.Identity] = id.Windows
	}
	if !reflect.DeepEqual(got, map[string][]string{
		"cart": {"covered", "covered"}, "mail": {"covered", "empty"},
		"other": {"unmapped", "unmapped"}, "stock": {"missing", "covered"},
		"unseen": {"empty", "missing"}, "worker": {"covered", "missing"},
	}) {
		t.Fatal(got)
	}
	var doc fleetInventory
	if err := json.Unmarshal([]byte(fleetInventoryFixture), &doc); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(doc.Mappings)
	slices.Reverse(doc.Ready)
	reversed, err := doc.inspect(r)
	if err != nil || !reflect.DeepEqual(reversed, x) {
		t.Fatal("mapping order changed coverage", err)
	}
}

func TestFleetInventoryReject(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("runtime", fleetCleanWindow, "null"))
	const input = `{"schema":1,"start":"2026-01-01T00:00:00Z","end":"2026-01-01T00:10:00Z","ready":["a","b"],"mappings":[{"identity":"a","service":"runtime","kind":"otel"}]}`
	for _, change := range [][2]string{
		{`"schema":1`, `"schema":2`}, {`"schema":1`, `"schema":1,"schema":1`}, {`"schema"`, `"Schema"`},
		{"00:00:00", "00:05:00"}, {"00:10:00", "00:15:00"}, {`"a","b"`, ``}, {`"a","b"`, `"a","a"`},
		{`"a","b"`, `"a","private-marker/"`}, {`"identity":"a"`, `"identity":"b2"`},
		{`"mappings"`, `"other"`}, {`"runtime"`, `"private-marker"`}, {`"otel"`, `"proxy"`},
		{`"otel"`, `null`}, {`"otel"`, `"otel","extra":true`}, {"}", strings.Repeat(" ", fleetMaxBytes) + "}"},
	} {
		raw := strings.Replace(input, change[0], change[1], 1)
		x, err := inspectFleetInventory(r, fleetFile(t, raw))
		if x != nil || !errors.Is(err, errFleetInventory) {
			t.Fatalf("accepted invalid %q or echoed an input: %v", change[0], err)
		}
	}
	for _, extra := range []string{
		`{"identity":"b","service":"runtime","kind":"otel"}`,
		`{"identity":"a","service":"runtime","kind":"direct"}`,
	} {
		raw := strings.TrimSuffix(input, "]}") + "," + extra + "]}"
		if x, err := inspectFleetInventory(r, fleetFile(t, raw)); x != nil || !errors.Is(err, errFleetMapping) {
			t.Fatal("ambiguous alias accepted", err)
		}
	}
}

func TestFleetInventoryCLI(t *testing.T) {
	const input = `{"schema":1,"start":"2026-01-01T00:00:00Z","end":"2026-01-01T00:10:00Z","ready":["app"],"mappings":[]}`
	base := []string{"fleet", "--file", fleetFile(t, fleetInput(fleetServiceInput("app", fleetCleanWindow, fleetErrorWindow)))}
	var out bytes.Buffer
	if err := Run(context.Background(), base, &out); err != nil || strings.Contains(out.String(), `"inventory"`) {
		t.Fatal("inventory must remain optional", err)
	}
	args := append(base, "--inventory", fleetFile(t, input))
	out.Reset()
	var report fleetReport
	if err := Run(context.Background(), args, &out); err != nil || json.Unmarshal(out.Bytes(), &report) != nil ||
		report.Inventory == nil || report.Inventory.CoveredAny != 0 || report.Inventory.Windows[1].Unmapped != 1 ||
		report.Coverage[1].Nonempty != 1 {
		t.Fatal("explicit empty mapping must preserve source coverage", err)
	}
	out.Reset()
	if err := Run(context.Background(), append(args, "--format", "text"), &out); err != nil ||
		!strings.Contains(out.String(), "未映射来源 1 个") || !strings.Contains(out.String(), "末窗有日志 0 个") {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	if err := Run(context.Background(), append(base, "--inventory", fleetFile(t, strings.Replace(input, ",\"mappings\":[]", "", 1))), &out); err == nil || out.Len() != 0 {
		t.Fatal("missing mappings accepted or partial output emitted")
	}
}

func TestFleetInventoryExample(t *testing.T) {
	guide, err := os.ReadFile("../../docs/fleet-inventory.md")
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(guide), "<<'JSON'\n")
	sample, _, closed := strings.Cut(body, "\nJSON\n")
	if !ok || !closed {
		t.Fatal("expected an inventory example in the guide")
	}
	var out bytes.Buffer
	if err := Run(context.Background(), []string{"fleet", "--file", "../../examples/fleet/windows.json", "--inventory", fleetFile(t, sample)}, &out); err != nil {
		t.Fatal(err)
	}
	var r fleetReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	x := r.Inventory
	if x == nil || x.Ready != 5 || x.Mapped != 4 || x.CoveredAny != 4 || x.CoveredLatest != 2 || x.CoveredAll != 1 ||
		!slices.Equal(x.UnmappedSources, []string{"exports", "shipping"}) {
		t.Fatalf("inventory guide differs from actual coverage: %+v", x)
	}
}
