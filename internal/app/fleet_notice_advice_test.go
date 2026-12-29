package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFleetNoticeAdviceBinding(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "choice.json")
	base := "../../examples/fleet/"
	raw, err := os.ReadFile(base + "notice-advice.json")
	if err != nil {
		t.Fatal(err)
	}
	cmd := []string{"--file", base + "notice-batch-windows.json", "--auto-review", "--incident-review", "rules", "--notice-evidence", base + "notice-results.json", "--notify", "preview", "--notice-advice", path}
	for _, tc := range []struct{ from, to string }{
		{"", ""}, {"worker", "api"}, {"jobs", "app"}, {"00:15", "00:10"}, {"300000", "299999"}, {"spike", "steady"}, {"stable_traffic", "distinct_failures"}, {"compare_traffic", "private-marker"}, {"{", "{\"schema\":1,"}, {"{", "{\"note\":\"private-marker\","}, {"{", strings.Repeat(" ", 4096) + "{"},
	} {
		s := strings.Replace(string(raw), tc.from, tc.to, 1)
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := fleetCLI(context.Background(), cmd, &out); err != nil {
			t.Fatal(err)
		}
		var r fleetReport
		if err := json.Unmarshal(out.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		n := r.Notification
		if n.Opened != 1 || n.Suppressed != 1 || r.Incident.Requests != 0 || !strings.Contains(n.Preview, "待核查") || r.Proposal.Source != "rules" {
			t.Fatal("changed local behavior")
		}
		if strings.Contains(n.Preview, "worker 模型建议") != (tc.from == "") || strings.Contains(out.String(), "private-marker") {
			t.Fatalf("advice binding: %q", tc.from)
		}
	}
	for _, args := range [][]string{{"--notice-advice", path}, {"--notice-advice", path, "--notify", "preview"}, {"--notice-advice", path, "--auto-review", "--notify", "preview", "--review", "ollama-cloud"}} {
		if fleetCLI(context.Background(), append([]string{"--file", base + "notice-batch-windows.json"}, args...), &bytes.Buffer{}) == nil {
			t.Fatal("incompatible parameters accepted")
		}
	}
}

func TestFleetNoticeEvidencePriority(t *testing.T) {
	r := fleetReport{Services: []fleetFinding{{fleetSeries: fleetSeries{Service: "api", Windows: []*fleetWindow{{Lines: 100, Labeled: 100, Errors: 7}}}}}}
	d := &noticeDecision{Service: "api", Results: &noticeResults{}}
	r.noticeChecks = []*noticeDecision{d}
	for _, v := range []struct {
		critical        bool
		fail, transport int
		reason          string
	}{
		{false, 0, 0, "unverified_errors"}, {false, 1, 0, "result_failure"}, {true, 1, 0, "critical_log"}, {false, 0, 1, "transport_failed"},
	} {
		d.critical = v.critical
		d.Results.Failure, d.Results.TransportFailed = v.fail, v.transport
		grades := r.gradeIncidents(nil, nil)
		if len(grades) != 1 || grades[0].Reason != v.reason {
			t.Fatal(grades)
		}
	}
}
