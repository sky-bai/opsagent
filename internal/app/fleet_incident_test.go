package app

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestIncidentModelChoice(t *testing.T) {
	r := terminalCollectorFixture("private-service")
	items := []terminalReport{{Service: "private-service", Scope: "rpc", Sample: &terminalSample{WindowErrors: 1, ErrorRows: 1}, RPC: &terminalRPCSummary{Groups: 1, Matched: 1}, Codes: &terminalCodeSummary{Total: 1, Fault: 1}}}
	noop := func(context.Context, []chatMessage) (string, *cloudUsage, string) {
		t.Fatal("unexpected request")
		return "", nil, ""
	}
	v := r.reviewIncident(context.Background(), "preview", items, nil, noop)
	if v.Focus != "private-service" || len(v.Preview) == 0 || bytes.Contains(v.Preview, []byte("private-service")) || bytes.Contains(v.Preview, []byte("2026-")) {
		t.Fatal("invalid preview")
	}
	for _, tc := range []struct{ response, problem, want string }{
		{`{"hypothesis":"dependency_error","check":"inspect_dependency"}`, "", "model"},
		{`{"hypothesis":"insufficient","check":"collect_control"}`, "", "model"},
		{`{"hypothesis":"dependency_error","check":"compare_return_paths"}`, "", "rules"},
		{`{"hypothesis":"execution_error","check":"inspect_attempt"}`, "", "rules"},
		{`{"hypothesis":"private-marker","hypothesis":"handler_error","check":"compare_return_paths"}`, "", "rules"},
		{`{"hypothesis":"handler_error","check":"compare_return_paths","raw":"private-marker"}`, "", "rules"},
		{"private-marker", "timeout", "rules"},
	} {
		calls := 0
		got := r.reviewIncident(context.Background(), "ollama-cloud", items, nil, func(_ context.Context, m []chatMessage) (string, *cloudUsage, string) {
			calls++
			if len(m) != 2 || m[1].Content != string(v.Preview) {
				t.Fatal("preview differs from transmitted evidence")
			}
			return tc.response, &cloudUsage{Prompt: 2, Completion: 1, Total: 3}, tc.problem
		})
		raw, _ := json.Marshal(got)
		if got.Source != tc.want || calls != 1 || got.Requests != 1 || got.Grades[0].Level != "urgent" || got.Usage.Total != 3 || bytes.Contains(raw, []byte("private-marker")) || (got.Fallback == "") != (tc.want == "model") {
			t.Fatal(string(raw))
		}
	}
	if r.reviewIncident(context.Background(), "ollama-cloud", nil, nil, noop).Requests != 0 {
		t.Fatal("paid without evidence")
	}
	r.Services[0].Windows[1].Errors = 0
	r.reviewIncident(context.Background(), "ollama-cloud", []terminalReport{{Service: "private-service", Scope: "job", Lifecycle: &terminalLifecycle{Success: 1, Attempts: 1}}}, nil, noop)
}
func TestIncidentHistoryAndPreviewCLI(t *testing.T) {
	dir := filepath.Join("..", "..", "examples", "fleet")
	run := func(flags ...string) (string, error) {
		var out bytes.Buffer
		err := fleetCLI(context.Background(), append([]string{"--file", filepath.Join(dir, "notice-batch-windows.json")}, flags...), &out)
		return out.String(), err
	}
	cur, old := filepath.Join(dir, "terminal-current.json"), filepath.Join(dir, "terminal-history.json")
	raw, err := run("--terminal-evidence", cur, "--terminal-history", old, "--incident-review", "preview")
	if err != nil || strings.Contains(raw, "demo-device-pair") || !strings.Contains(raw, "terminal_carry") {
		t.Fatal(err)
	}
	var report fleetReport
	if err = json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Carry) != 1 || report.Carry[0].Lifecycle.Success != 1 || report.Carry[0].Lifecycle.Pending != 1 || report.Terminals[0].Lifecycle.Orphan != 1 {
		t.Fatal("window and history must remain distinct")
	}
	for _, g := range report.Incident.Grades {
		if g.Reason == "orphan" {
			t.Fatal("resolved receipt graded twice")
		}
	}
	for _, args := range [][]string{
		{"--terminal-history", old}, {"--incident-review", "invalid"}, {"--incident-review", "preview", "--review", "ollama-cloud"}, {"--incident-review", "ollama-cloud", "--notify", "preview"}, {"--terminal-collector", "relative"}, {"--terminal-collector", "relative", "--terminal-evidence", cur},
	} {
		if _, err := run(args...); err == nil {
			t.Fatal("invalid combination accepted", args)
		}
	}
}
func TestIncidentAdviceCoverage(t *testing.T) {
	for _, r := range incidentReasons {
		for _, choice := range optionsForIncident(r.reason) {
			if choice.Check == "" || incidentAdvice[choice.Hypothesis] == "" {
				t.Fatal(r.reason)
			}
		}
	}
}

func TestIncidentCodeCountsOnly(t *testing.T) {
	r := terminalCollectorFixture("svc")
	r.Business = []fleetBusinessReview{{Service: "svc", Locations: []fleetBusinessLocation{{Status: "revision_matched", File: "forbidden.go"}, {Status: "local_candidate"}}}}
	r.Sites = []fleetSite{{Service: "svc", Status: "candidate", Line: 7, Function: "forbidden"}, {Service: "other", Status: "candidate", Line: 2}}
	input := []terminalReport{{Service: "svc", Scope: "rpc", RPC: &terminalRPCSummary{Groups: 1, Matched: 1}, Codes: &terminalCodeSummary{Total: 1, Fault: 1}}}
	v := r.reviewIncident(context.Background(), "preview", input, nil, nil)
	var p incidentPrompt
	if json.Unmarshal(v.Preview, &p) != nil || p.MatchedConstants != 1 || p.CandidateSites != 1 || bytes.Contains(v.Preview, []byte("forbidden")) {
		t.Fatal(string(v.Preview))
	}
}
