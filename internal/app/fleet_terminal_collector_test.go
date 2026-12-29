package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func terminalCollectorFixture(names ...string) fleetReport {
	r := fleetReport{End: time.Date(2026, 1, 1, 8, 10, 0, 0, time.FixedZone("east", 8*3600)), Minutes: 5}
	for i, n := range names {
		r.Services = append(r.Services, fleetFinding{fleetSeries: fleetSeries{
			Service: n, Source: "app", Windows: []*fleetWindow{nil, {Lines: 99, Labeled: 99, Errors: i + 1}},
		}})
	}
	return r
}

func TestTerminalCollectorBudget(t *testing.T) {
	var names []string
	for i := 0; i < 13; i++ {
		names = append(names, fmt.Sprintf("service-%02d", i))
	}
	r := terminalCollectorFixture(names...)
	r.Services[12].Windows[1].Labeled--
	r.Services[0].Windows[1].Errors = 2
	req, info := r.terminalBatch()
	if len(req.Services) != 11 || info.Requested != 11 || info.Skipped != 2 ||
		req.Services[0].Service != "service-11" || req.Services[10].Service != "service-00" {
		t.Fatal(req, info)
	}
	slices.Reverse(r.Services)
	again, _ := r.terminalBatch()
	if !slices.Equal(again.Services, req.Services) {
		t.Fatal("order depends on input")
	}
}

const terminalCollectorExample = `{"schema":1,"start":"2026-01-01T00:05:00Z","end":"2026-01-01T00:10:00Z","streams":[{"service":"b","source":"app","scope":"job","events":[{"id":1,"attempt":1,"state":"queued","at_us":1}]},{"service":"b","source":"app","scope":"device","events":[{"id":2,"attempt":1,"state":"sent","at_us":2}]}]}`

func TestTerminalCollectorBatch(t *testing.T) {
	r := terminalCollectorFixture("a", "b")
	t.Setenv("OLLAMA_API_KEY", "private-marker")
	t.Setenv("OPSAGENT_NOTIFY_SECRET", "private-marker")
	script := `test "$#" = 0
test -z "${OLLAMA_API_KEY-}"
test -z "${OPSAGENT_NOTIFY_SECRET-}"
IFS= read -r request
test "$request" = '{"schema":1,"start":"2026-01-01T00:05:00Z","end":"2026-01-01T00:10:00Z","services":[{"service":"b","source":"app","lines":99,"errors":2},{"service":"a","source":"app","lines":99,"errors":1}]}'
echo private-marker >&2
echo '` + terminalCollectorExample + `'`
	doc, info := r.collectTerminals(context.Background(), fleetProofProgram(t, script))
	if len(doc.Streams) != 2 || info.Status != "partial" || info.Calls != 1 || info.Requested != 2 || info.Returned != 1 || info.Skipped != 0 ||
		!slices.Equal(info.Coverage, []terminalCoverage{{"b", "returned"}, {"a", "missing"}}) {
		t.Fatal(info)
	}
	r.Services[0].Windows[1].Errors = 0
	_, info = r.collectTerminals(context.Background(), fleetProofProgram(t, "echo '"+terminalCollectorExample+"'"))
	if info.Status != "complete" || info.Returned != 1 || info.Requested != 1 {
		t.Fatal(info)
	}
}

func TestTerminalCollectorIdle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invoked")
	r := terminalCollectorFixture("a", "b", "c")
	r.Services[0].Windows[1] = nil
	r.Services[1].Windows[1].Errors = 0
	r.Services[2].Windows[1].Labeled--
	doc, info := r.collectTerminals(context.Background(), fleetProofProgram(t, "touch '"+path+"'"))
	if _, err := os.Stat(path); !os.IsNotExist(err) || len(doc.Streams) != 0 || info.Calls != 0 || info.Skipped != 1 || info.Status != "idle" {
		t.Fatal(info, err)
	}
}

func TestTerminalCollectorRetainsAlerts(t *testing.T) {
	r := terminalCollectorFixture("a", "b")
	r.Services[0].Windows[1].Errors = 0
	// An existing service can have valid evidence while being out of scope.
	unrequested := strings.Replace(terminalCollectorExample, `"service":"b"`, `"service":"a"`, 1)
	for _, tc := range []struct{ script, status string }{
		{"echo '" + unrequested + "'", "invalid"},
		{"echo '" + strings.Replace(terminalCollectorExample, "00:10", "00:11", 1) + "'", "invalid"},
		{"echo '" + strings.Replace(terminalCollectorExample, "queued", "private-marker", 1) + "'", "invalid"},
		{"echo private-marker >&2; echo '" + terminalCollectorExample + "'; exit 1", "unavailable"},
		{"exec head -c 262145 /dev/zero", "unavailable"},
	} {
		doc, info := r.collectTerminals(context.Background(), fleetProofProgram(t, tc.script))
		raw, _ := json.Marshal(info)
		if doc.Schema != 0 || info.Returned != 0 || info.Calls != 1 || info.Status != tc.status || len(info.Coverage) != 1 ||
			info.Coverage[0].Status != "missing" || strings.Contains(string(raw), "private-marker") {
			t.Fatal(info)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, invalid := range []struct {
		ctx  context.Context
		path string
	}{{ctx, fleetProofProgram(t, "exit 1")}, {context.Background(), "relative"}} {
		_, info := r.collectTerminals(invalid.ctx, invalid.path)
		if info.Calls != 0 || info.Status != "unavailable" {
			t.Fatal(info)
		}
	}
}

func TestTerminalCollectorTimeout(t *testing.T) {
	r := terminalCollectorFixture("a")
	path := fleetProofProgram(t, "exec sleep 10")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	doc, info := r.collectTerminals(ctx, path)
	if doc.Schema != 0 || info.Calls != 1 || info.Returned != 0 || info.Status != "unavailable" || ctx.Err() != context.DeadlineExceeded {
		t.Fatal(info, ctx.Err())
	}
}
