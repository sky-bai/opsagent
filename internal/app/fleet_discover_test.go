package app

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestFleetDiscoverExample(t *testing.T) {
	data, err := readExport("../../examples/fleet/windows.json", readFleet)
	if err != nil {
		t.Fatal(err)
	}
	r := data.analyze()
	got, err := discoverFleet("../../examples/fleet/metadata.json", r)
	want := []fleetEdge{
		{"mailer", "mq", "unknown"},
		{"orders", "mysql", "unknown"},
		{"orders", "redis", "shared-cache"},
		{"payments", "mysql", "unknown"},
		{"payments", "redis", "shared-cache"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatal(got, err)
	}
	topo, err := fleetTopologyFor(r, got)
	if err != nil || len(topo) != 4 || len(topo[3].Affected) != 2 || len(topo[1].Services) != 1 || len(topo[2].Services) != 1 {
		t.Fatal(topo, err)
	}
}

func TestFleetDiscoverSpecificSignals(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("svc", fleetCleanWindow, fleetErrorWindow))
	const doc = `{"schema":1,"services":[{"service":"svc","keys":["REDIS_HOST","REDIS_HOST","MQ_ADDR","NO_MYSQL_HOST","MYSQL_PASSWORD","DB_HOST","MYSQL_ENABLED","mysql_DSN"],"peers":[{"system":"kafka","alias":"q2"},{"system":"amqp","alias":"q1"},{"system":"kafka","alias":"q2"}]}]}`
	want := []fleetEdge{{"svc", "mq", "q1"}, {"svc", "mq", "q2"}, {"svc", "redis", "unknown"}}
	edges, err := discoverFleet(fleetFile(t, doc+strings.Repeat(" ", fleetMaxBytes-len(doc))), r)
	if err != nil || !slices.Equal(edges, want) {
		t.Fatal(edges, err)
	}
	edges, err = discoverFleet(fleetFile(t, `{"schema":1,"services":[{"service":"svc","keys":["PORT","DB_HOST"]}]}`), r)
	if err != nil || len(edges) != 0 {
		t.Fatal(edges, err)
	}
}

func TestFleetDiscoverStrict(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("svc", fleetCleanWindow, fleetErrorWindow))
	const service = `{"service":"svc","keys":["REDIS_HOST"],"peers":[{"system":"redis","alias":"cache"}]}`
	const doc = `{"schema":1,"services":[` + service + `]}`
	for _, raw := range []string{
		doc + doc, doc + strings.Repeat(" ", fleetMaxBytes+1-len(doc)),
		strings.Replace(doc, service, "", 1), strings.Replace(doc, service, service+","+service, 1),
		strings.Replace(doc, `"schema":1`, `"schema":2`, 1),
		strings.Replace(doc, "svc", "foreign", 1), strings.Replace(doc, "service", "Service", 1),
		strings.Replace(doc, `"alias"`, `"alias":"other","alias"`, 1),
		strings.Replace(doc, `"keys":["REDIS_HOST"],`, "", 1),
		strings.Replace(doc, `"keys":`, `"values":["private-marker"],"keys":`, 1),
		strings.Replace(doc, `["REDIS_HOST"]`, `null`, 1),
		strings.Replace(doc, "REDIS_HOST", "REDIS_HOST=private-marker", 1),
		strings.Replace(doc, "REDIS_HOST", strings.Repeat(`A","A`, 256), 1),
		strings.Replace(doc, "redis", "unsupported", 1),
		strings.Replace(doc, "cache", "redis://private-marker", 1),
		strings.Replace(doc, "cache", "192.0.2.1", 1),
		strings.Replace(doc, "cache", "", 1),
		strings.Replace(doc, `{"system":"redis","alias":"cache"}`, strings.Repeat(`{"system":"redis","alias":"cache"},`, fleetMaxEdges)+`{"system":"redis","alias":"cache"}`, 1),
	} {
		got, err := discoverFleet(fleetFile(t, raw), r)
		if err != errFleetMetadata || got != nil {
			t.Fatal("invalid metadata accepted or details leaked")
		}
	}
	name := fleetFile(t, doc)
	if err := os.Symlink(name, name+".symlink"); err != nil {
		t.Fatal(err)
	}
	if _, err := discoverFleet(name+".symlink", r); err == nil || strings.Contains(err.Error(), "private-marker") {
		t.Fatal("unexpected file handling")
	}
}
