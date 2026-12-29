package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func fleetFollowFixture(t *testing.T) fleetReport {
	t.Helper()
	var rows []string
	for _, s := range []string{"a", "b", "c", "d", "unrelated"} {
		rows = append(rows, fleetServiceInput(s, fleetCleanWindow, fleetErrorWindow))
	}
	r := diagnosisFixture(t, rows...)
	r.Traces = []fleetTraceReview{
		{Service: "a", RelatedServices: []string{"b", "b"}, ObservedPeers: []string{"c"}},
		{Service: "b", RelatedServices: []string{"d"}},
		{Service: "c", RelatedServices: []string{"d"}},
	}
	return r
}

func fleetFollowInput(rows ...string) string {
	return `{"schema":1,"start":"2026-01-01T00:05:00Z","end":"2026-01-01T00:10:00Z","rows":[` + strings.Join(rows, ",") + `]}`
}

const (
	followA = `{"service":"a","errors":5}`
	followB = `{"service":"b","errors":5}`
	followC = `{"service":"c","errors":5}`
	followD = `{"service":"d","errors":5}`
)

func TestFleetFollowBounded(t *testing.T) {
	r := fleetFollowFixture(t)
	file := fleetFile(t, fleetFollowInput(followD, followB, followC, followA))
	check := func(depth int) *fleetFollow {
		t.Helper()
		v, err := followFleet(context.Background(), r, file, "", depth, false)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := check(1); v.Stop != "depth_limit" || len(v.Steps) != 1 || v.UnvisitedFailures != 2 {
		t.Fatal(v)
	}
	v := check(4)
	if v.Stop != "exhausted" || len(v.Steps) != 4 || v.Calls != 0 || v.Repeated != 1 || v.Cycles != 0 || v.UnvisitedFailures != 0 {
		t.Fatal(v)
	}
	for i, name := range []string{"a", "b", "c", "d"} {
		s := v.Steps[i]
		if s.Service != name || s.Depth != []int{1, 2, 2, 3}[i] || s.Status != "observed" || s.HintOnly != (name == "c") {
			t.Fatal(s)
		}
	}
	if v.Steps[3].From != "b" || v.Steps[2].Via != "observed_peer" {
		t.Fatal(v)
	}
	var text strings.Builder
	v.writeText(&text)
	if !strings.Contains(text.String(), "同编号") {
		t.Fatal(text.String())
	}
	// Convergence above did not imply a cycle. This back edge does.
	r.Traces = append(r.Traces, fleetTraceReview{Service: "d", RelatedServices: []string{"a"}})
	slices.Reverse(r.Traces)
	if v := check(4); len(v.Steps) != 4 || v.Cycles != 1 || v.Repeated != 2 {
		t.Fatal(v)
	}
}

func TestFleetFollowCoverage(t *testing.T) {
	r := fleetFollowFixture(t)
	for _, tc := range []struct{ row, status string }{
		{"", "missing"},
		{`{"service":"a","errors":4}`, "mismatch"},
		{`{"service":"a","errors":5,"related_services":[],"observed_peers":[]}`, "observed"},
	} {
		v, err := followFleet(context.Background(), r, fleetFile(t, fleetFollowInput(tc.row)), "", 4, false)
		if err != nil || len(v.Steps) != 1 || v.Steps[0].Status != tc.status || (v.Steps[0].Errors == nil) != (tc.row == "") {
			t.Fatal(v, err)
		}
	}
	v, err := followFleet(context.Background(), r, fleetFile(t, fleetFollowInput(`{"service":"a","errors":5,"related_services":[]}`, followC, followD)), "", 4, false)
	if err != nil || len(v.Steps) != 3 || !v.Steps[2].HintOnly || v.Steps[2].Service != "d" {
		t.Fatal(v, err)
	}
	r.Traces = nil
	if v, err := followFleet(context.Background(), r, fleetFile(t, fleetFollowInput()), "", 1, false); err != nil || v.Stop != "no_failures" || len(v.Steps) > 0 {
		t.Fatal(v, err)
	}
	var rows []string
	for i := 0; i < fleetFollowBudget+1; i++ {
		name := fmt.Sprintf("s%02d", i)
		rows = append(rows, fmt.Sprintf(`{"service":%q,"errors":5}`, name))
		r.Services = append(r.Services, fleetFinding{fleetSeries: fleetSeries{Service: name, Windows: []*fleetWindow{{Errors: 5}}}})
		r.Outcomes = append(r.Outcomes, fleetOutcomeSummary{Service: name, Failed: 1})
	}
	v, err = followFleet(context.Background(), r, fleetFile(t, fleetFollowInput(rows...)), "", 4, false)
	if err != nil || len(v.Steps) != fleetFollowBudget || v.Stop != "node_limit" || v.UnvisitedFailures != 1 {
		t.Fatal(v, err)
	}
}

func TestFleetFollowScope(t *testing.T) {
	r := fleetFollowFixture(t)
	for i, raw := range []string{
		fleetFollowInput(followA, followA), fleetFollowInput(`{"service":"a"}`), fleetFollowInput(`{"service":"a","errors":-1}`),
		fleetFollowInput(`{"service":"unrelated","errors":5}`), fleetFollowInput(`{"service":"other","errors":5}`),
		fleetFollowInput(`{"service":"a","errors":5,"related_services":["c"]}`),
		fleetFollowInput(`{"service":"a","errors":5,"related_services":["d"]}`),
		fleetFollowInput(`{"service":"a","errors":5,"observed_peers":["unrelated"]}`),
		fleetFollowInput(`{"service":"a","errors":5,"observed_peers":["c","c"]}`),
		fleetFollowInput(`{"service":"a","errors":5,"payload":"private-marker"}`),
		fleetFollowInput(`{"service":"a","errors":5,"errors":5}`), fleetFollowInput("null"),
		strings.Replace(fleetFollowInput(followA), "00:05", "00:04", 1),
		fleetFollowInput() + strings.Repeat(" ", fleetMaxBytes),
	} {
		v, err := followFleet(context.Background(), r, fleetFile(t, raw), "", 2, false)
		if err == nil || v != nil || strings.Contains(err.Error(), "private-marker") {
			t.Fatalf("accepted or exposed invalid row %d", i)
		}
	}
}

func TestFleetFollowCollector(t *testing.T) {
	r := fleetFollowFixture(t)
	t.Setenv("OLLAMA_API_KEY", "private-marker")
	marker := t.TempDir() + "/calls"
	program := fleetProofProgram(t, fmt.Sprintf(`test -z "${OLLAMA_API_KEY-}" 2>/dev/null || exit 1
IFS= read -r request
echo "$request" >> '%s'
case "$request" in
  *'"services":["a"]'*) echo '%s';;
  *'"services":["b","c"]'*) echo '%s';;
  *'"services":["d"]'*) echo '%s';;
  *) exit 2;;
esac`, marker, fleetFollowInput(followA), fleetFollowInput(followB, followC), fleetFollowInput(followD)))
	ctx := context.Background()
	v, err := followFleet(ctx, r, "", program, 3, true)
	if err != nil || v.Calls != 0 || v.Stop != "preview" || len(v.Steps) != 1 {
		t.Fatal(v, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("preview executed collector")
	}
	v, err = followFleet(ctx, r, "", program, 3, false)
	if err != nil || v.Calls != 3 || len(v.Steps) != 4 || v.Stop != "exhausted" {
		t.Fatal(v, err)
	}
	log, err := os.ReadFile(marker)
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	if err != nil || len(lines) != 3 {
		t.Fatal(err)
	}
	for _, line := range lines {
		var req fleetEvidenceRequest
		if decodePolicy([]byte(line), &req) != nil || req.Schema != 1 || !req.Start.Equal(r.End.Add(-5*time.Minute)) || !req.End.Equal(r.End) {
			t.Fatal("collector request scope")
		}
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), "private-marker") {
		t.Fatal("collector secret leaked")
	}
	for _, bad := range []string{fleetProofProgram(t, "echo '"+fleetFollowInput(followB)+"'"), fleetProofProgram(t, "echo private-marker >&2; exit 2"), "relative"} {
		v, err := followFleet(ctx, r, "", bad, 2, false)
		if err == nil || v != nil || strings.Contains(err.Error(), "private-marker") {
			t.Fatal("accepted off-scope collector or exposed output")
		}
	}
	timeout, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	v, err = followFleet(timeout, r, "", fleetProofProgram(t, "exec sleep 10"), 3, false)
	if v != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(v, err)
	}
}

func TestFleetFollowDocumentedCLI(t *testing.T) {
	docFile := func(name string) string {
		t.Helper()
		raw, err := os.ReadFile("../../docs/" + name + ".md")
		if err != nil {
			t.Fatal(err)
		}
		_, rest, ok := strings.Cut(string(raw), "```json\n")
		body, _, end := strings.Cut(rest, "```")
		if !ok || !end {
			t.Fatal("missing JSON example", name)
		}
		return fleetFile(t, body)
	}
	args := []string{"--file", "../../examples/fleet/windows.json", "--requests", "../../examples/fleet/requests.json", "--traces", docFile("fleet-trace"), "--follow-depth", "3", "--follow-file", docFile("fleet-follow")}
	var out strings.Builder
	if err := fleetCLI(context.Background(), args, &out); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Follow *fleetFollow `json:"follow"`
	}
	if err := json.Unmarshal([]byte(out.String()), &result); err != nil || result.Follow == nil || result.Follow.Stop != "exhausted" || len(result.Follow.Steps) != 3 {
		t.Fatal(err, result)
	}
	for i, s := range result.Follow.Steps {
		if s.Service != []string{"orders", "payments", "catalog"}[i] || s.Depth != i+1 || s.Errors == nil || *s.Errors != []int{2, 8, 0}[i] || s.Status != "observed" || s.HintOnly {
			t.Fatal(s)
		}
	}
	for _, depth := range []string{"0", "5", "-1", "2.5"} {
		args[7] = depth
		out.Reset()
		if err := fleetCLI(context.Background(), args, &out); err == nil || out.Len() != 0 {
			t.Fatal("invalid depth executed", depth)
		}
	}
}
