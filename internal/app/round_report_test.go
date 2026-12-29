package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRoundReportOptions(t *testing.T) {
	args := victoriaArgs(t, "https://example.invalid")
	t.Setenv(ollamaCloud.keyEnv, lessonFakeKey)
	parse := func(s string) (monitorConfig, error) {
		return parseMonitor(context.Background(), append(args, strings.Fields(s)...), io.Discard)
	}
	const base = "--discovery-rca --ai --ai-investigate "
	for _, s := range []string{"--incident-report", "--discovery-rca --ai-max-checks 1", "--discovery-rca --ai --ai-max-checks 2", base + "--ai-max-checks 0", base + "--ai-max-checks 4"} {
		if _, err := parse(s); err == nil {
			t.Fatal("unexpected admission", s)
		}
	}
	for _, tc := range []struct {
		s      string
		n      int
		report bool
	}{
		{base, 1, false}, {base + "--ai-max-checks 3", 3, true}, {base + "--ai-max-checks 2 --incident-report=false", 2, false},
		{"--discovery-rca --incident-report", 1, true},
	} {
		c, err := parse(tc.s)
		if err != nil || c.incidentReport != tc.report || c.aiMaxChecks != tc.n {
			t.Fatal(tc.s, err)
		}
	}
}

func TestRoundReportJournal(t *testing.T) {
	for _, live := range []bool{false, true} {
		m := aiMonitor(t)
		m.cfg.incidentReport = true
		m.cfg.ai, m.cfg.aiInvestigate = live, live
		m.cfg.aiMaxChecks, m.cfg.budget = 2, 3
		n := 0
		if live {
			m.transport = cloudTransport(func(req *http.Request) (*http.Response, error) {
				a := []string{planHTTP, roundBusiness, selectBusiness}[n]
				n++
				return cloudResponse(200, responsesFixture(a)), nil
			})
		}
		d := competingWindow(t, false)
		d.End = time.Now().UTC().Truncate(time.Minute)
		d.Start = d.End.Add(-5 * time.Minute)
		e, err := m.discoveryTransition(context.Background(), d.End, d, incident{})
		if err != nil || e.Report == nil || e.Report.RootCause != "unknown" || e.Report.NextCheck == "" {
			t.Fatal(e.Report, err)
		}
		if live && (n != 3 || e.Report.Direction != "business" || e.AIBudget.TotalTokens != 231 || len(e.AIProbe.Additional) != 1) {
			t.Fatal(e.Report)
		}
		if !live && (e.AIBudget != nil || e.Report.Direction != "" || e.Report.AIStatus != "disabled") {
			t.Fatal("local report requested a model")
		}
		path := t.TempDir() + "/round.db"
		j, err := openJournal(path, "fixture", false, false)
		if err != nil {
			t.Fatal(err)
		}
		err = j.record(e)
		j.close()
		if err != nil {
			t.Fatal(err)
		}
		j, err = openJournal(path, "fixture", false, true)
		if err != nil {
			t.Fatal(err)
		}
		saved := j.snapshot().Incidents[0]
		j.close()
		before, _ := json.Marshal(e.Report)
		after, _ := json.Marshal(saved.Report)
		if string(before) != string(after) || strings.Contains(string(after), "fixture-route") {
			t.Fatal("unexpected persisted summary")
		}
	}
}

func TestRoundReportExposesUnexaminedEvidence(t *testing.T) {
	d := competingRounds(t, false)
	e := incident{Discovery: d, AIStatus: "selected", AIProbe: &modelProbe{Route: d.Routes[0].ID, Tool: "http", Check: checkProbe(d.Routes[0], "http"), Stop: "hypothesis_selected"}}
	d.Routes[0].RCA.Review = &discoveryReview{Primary: "latency"}
	report := buildIncidentReport(&e)
	if report == nil || report.Direction != "latency" || len(report.Unchecked) != 1 || report.Unchecked[0] != "business" {
		t.Fatal(report)
	}
	e.AIProbe.Additional = []probeStep{{Tool: "business", Check: checkProbe(d.Routes[0], "business")}}
	if len(buildIncidentReport(&e).Unchecked) != 0 {
		t.Fatal("checked twice")
	}
}
