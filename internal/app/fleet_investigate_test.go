package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const investigationExample = "../../examples/fleet/investigate.json"

func TestInvestigationOffline(t *testing.T) {
	ctx := context.Background()
	t.Setenv("OLLAMA_API_KEY", "dummy-do-not-leak")
	t.Setenv("OPSAGENT_NOTIFY_WEBHOOK", "private-webhook")
	args := []string{"investigate", "--file", investigationExample, "--notify", "preview"}
	var out, repeat bytes.Buffer
	if err := fleetCLI(ctx, args, &out); err != nil {
		t.Fatal(err)
	}
	if err := fleetCLI(ctx, args, &repeat); err != nil || repeat.String() != out.String() {
		t.Fatal("unstable replay", err)
	}
	for _, bad := range []string{"dummy-do-not-leak", "private-webhook", `"request":`, `"route":`} {
		if strings.Contains(out.String(), bad) {
			t.Fatal("request details or credentials exposed")
		}
	}
	var r investigationReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Cases) != 2 || len(r.Decisions) != 14 {
		t.Fatal("incomplete report")
	}
	c := r.Cases[0]
	if !c.Episode.Recovered || c.Episode.Errors != 50 || c.Postmortem == nil || !c.Postmortem.KnowledgeCandidate ||
		c.Postmortem.Conclusion != "dependency" || c.Postmortem.ElapsedMinutes != 65 || c.Impact.Failed != 3 ||
		c.Impact.FailureRate == nil || *c.Impact.FailureRate != .75 || !slices.Equal(c.Impact.Candidates, []string{"store"}) {
		t.Fatalf("summary: %+v", c)
	}
	if r.Cases[1].Impact.FailureRate != nil || r.Cases[1].Postmortem != nil {
		t.Fatal("unconfirmed case treated as resolved")
	}
	if r.Decisions[1].Opened != 1 || r.Decisions[7].Escalated != 1 || r.Decisions[13].Recovered != 1 || r.Decisions[13].Opened != 1 {
		t.Fatal("wrong replay")
	}
	q := r.Quality
	if q.MeanMS != nil || q.Cases != 2 || q.Requests != 0 || q.ValidRate != nil || q.RatedAlerts != 1 || q.Confirmed != 1 || q.ToolChecks != 6 || q.Missing != 1 || q.Partial != 1 {
		t.Fatal(q)
	}
	out.Reset()
	if err := fleetCLI(ctx, append(args, "--format", "markdown"), &out); err != nil || !strings.Contains(out.String(), "75.0%") || strings.Count(out.String(), "### 恢复复盘") != 1 {
		t.Fatal(err, out.String())
	}
	out.Reset()
	if err := fleetCLI(ctx, append(args, "--review", "preview", "--case", c.ID), &out); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := fleetCLI(ctx, append(args, "--review", "preview", "--budget", "1", "--format", "markdown"), &out); err != nil || !strings.Contains(out.String(), `"remaining":1`) || !strings.Contains(out.String(), "OpsAgent · 新告警") {
		t.Fatal("preview unavailable", err)
	}
	m := r.Cases[0].Investigation.Preview
	if len(m) != 2 || r.Cases[1].Investigation.Stop != "not_selected" {
		t.Fatal("preview mismatch")
	}
	for _, alias := range []string{"pattern-01", "api", "edge", "store", "worker", "billing", c.ID, "2026-01-01", "dependency\":"} {
		if strings.Contains(m[1].Content, alias) {
			t.Fatal("alias leaked", alias)
		}
	}
}

func TestInvestigationInputAndGaps(t *testing.T) {
	original, err := os.ReadFile(investigationExample)
	if err != nil {
		t.Fatal(err)
	}
	s := string(original)
	for _, v := range [][2]string{{`"schema": 1`, `"schema": 1,"schema": 1`}, {`"schema": 1`, `"unknown": 1`}, {`"start": "2026-01-01T00:10:00Z"`, `"start": "2026-01-01T00:11:00Z"`}, {`"dependency"`, `"raw-text"`}, {`"actionable"`, `"false_positive"`}} {
		raw := strings.Replace(s, v[0], v[1], 1)
		if raw == s {
			t.Fatal("fixture", v)
		}
		d, err := readInvestigation(strings.NewReader(raw))
		if err == nil {
			_, err = d.prepare()
		}
		if err == nil {
			t.Fatal(v)
		}
	}
	d, err := readInvestigation(bytes.NewReader(original))
	if err != nil {
		t.Fatal(err)
	}
	d.Cases = nil
	d.Series[0].Windows = append(d.Series[0].Windows[:2], d.Series[0].Windows[3:]...)
	r, err := d.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if err := r.investigate(context.Background(), investigationOptions{review: "rules", budget: 3}, nil); err != nil {
		t.Fatal(err)
	}
	p := r.Cases[0].Postmortem
	if p == nil || !p.Gaps || p.KnowledgeCandidate || p.Conclusion != "unknown" || r.Quality.AdoptionRate != nil || r.Quality.FalsePositiveShare != nil {
		t.Fatal("missing evidence invented")
	}
	for _, flags := range [][]string{{"--review", "ollama-cloud"}, {"--notify", "dingtalk"}, {"--audit-dir", "x"}, {"--case", "unknown"}, {"--format", "csv"}, {"--review", "preview", "--notify", "dingtalk"}, {"--budget", "4"}} {
		var b bytes.Buffer
		if err := investigateCLI(context.Background(), append([]string{"--file", investigationExample}, flags...), &b); err == nil || b.Len() != 0 {
			t.Fatal(flags)
		}
	}
}

func TestInvestigationClaimAndToolBudget(t *testing.T) {
	d, err := readExport(investigationExample, readInvestigation)
	if err != nil {
		t.Fatal(err)
	}
	r, err := d.prepare()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	o := investigationOptions{focus: r.Cases[0].ID, review: "ollama-cloud", reviewDir: dir, budget: 2}
	var requests atomic.Int32
	mock := func(_ context.Context, m []chatMessage) (string, *cloudUsage, string) {
		calls := requests.Add(1)
		if strings.Contains(m[1].Content, "pattern-01") {
			t.Error("prompt leaked alias")
		}
		if calls == 1 {
			return `{"tool":"requests"}`, &cloudUsage{Total: 11}, ""
		}
		if !strings.Contains(m[1].Content, `"failures":3`) {
			t.Error("observation missing")
		}
		return `{"tool":"dependencies"}`, nil, ""
	}
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := d.prepare()
			if err != nil {
				t.Error(err)
				return
			}
			if err := result.investigate(context.Background(), o, mock); err != nil {
				t.Error(err)
				return
			}
			q := result.Quality
			if q.Requests > 0 && (q.MeanMS == nil || q.Timed != 1 || q.Requests != 2 || q.Tokens != 11 || q.UnknownUsage != 1 || q.Valid != 2 || q.ToolChecks != 2) {
				t.Error(q)
			}
		}()
	}
	wg.Wait()
	if requests.Load() != 2 {
		t.Fatal("duplicate billable runs", requests.Load())
	}
	if err := r.investigate(context.Background(), o, mock); err != nil || r.Cases[0].Investigation.Stop != "already_claimed" {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := claimCase(dir, "test"); err == nil {
		t.Fatal("public claim directory accepted")
	}
}

func TestInvestigationReplayRateLimits(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r := investigationReport{Minutes: 5, windows: map[time.Time][]caseAction{}}
	for i := 0; i < 8; i++ {
		at := start.Add(time.Duration(i) * 30 * time.Minute)
		if i == 1 {
			at = start.Add(time.Minute * 5)
		}
		key := investigationCaseID("api", "app", "fault", at, 5)
		r.windows[at] = []caseAction{{key: key, id: key, service: "api", step: episodeStep{End: at, Eligible: true, Errors: 21}}}
	}
	r.replay(true)
	if r.Decisions[1].Status != "cooldown" || r.Decisions[7].Status != "daily_limit" || r.Decisions[7].Preview != "" {
		t.Fatal("unbounded preview")
	}
}
