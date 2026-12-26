package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAPIP95Threshold(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		previous, current, failures int
		want                        []string
	}{
		{"below", 400, 499, 0, nil},
		{"threshold", 400, 500, 0, []string{latencyAtLimit}},
		{"two equal windows", 500, 500, 0, []string{latencySustained}},
		{"falling but still slow", 900, 510, 0, []string{latencySustained}},
		{"recovery", 900, 499, 0, nil},
		{"relative and errors", 250, 500, 1, []string{latencyRise, "5xx 比例偏高", latencyAtLimit}},
		{"still slow and doubled", 500, 1000, 0, []string{latencyRise, latencySustained}},
		{"only errors", 510, 499, 1, []string{"5xx 比例偏高"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, err := builtins.withAPIP95(500).example("quiet")
			if err != nil {
				t.Fatal(err)
			}
			s.Signals["api"] = map[string]int{"previous_p95_ms": tc.previous, "p95_ms": tc.current, "errors_5xx": tc.failures, "requests": 100}
			r, err := diagnose(context.Background(), s, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.Evidence.get("api").Signals, tc.want) {
				t.Fatal(r.Evidence)
			}
			if tc.current >= 500 {
				if len(r.Findings) != 1 || !strings.Contains(r.Findings[0].Verify, "阈值 500 ms") || !slices.Contains(r.Missing, "sql") {
					t.Fatalf("missing finding or next check: %+v", r)
				}
			} else if len(r.Findings) != 0 {
				t.Fatal(r.Findings)
			}
		})
	}
}

func TestAPIP95CaseReplay(t *testing.T) {
	path := "../../examples/incidents/device-command-polling/incident.json"
	for _, threshold := range []bool{false, true, false} {
		args := []string{"-file", path, "-json"}
		if threshold {
			args = append(args, "--api-p95-ms", "1500")
		}
		var b bytes.Buffer
		if err := Run(context.Background(), args, &b); err != nil {
			t.Fatal(err)
		}
		var r Report
		if err := json.Unmarshal(b.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		if threshold {
			if !r.Evidence.has("api", latencySustained) || len(r.Findings) != 1 ||
				!strings.Contains(r.Findings[0].Verify, "前窗 P95 1700 ms，当前窗 P95 1710 ms，阈值 1500 ms") {
				t.Fatal(r)
			}
		} else if len(r.Evidence) != 1 || len(r.Evidence[0].Signals) != 0 || len(r.Findings) != 0 {
			t.Fatal(r)
		}
	}
}

func TestAPIP95Flags(t *testing.T) {
	for _, cmd := range []string{
		"-api-p95-ms 0", "-api-p95-ms -1", "-api-p95-ms 1000000001", "-api-p95-ms 2.5",
		"-case mq -api-p95-ms 1", "-list -api-p95-ms 1", "-serve -api-p95-ms 10",
		"diagnose --source app --file x --service demo --api-p95-ms 1",
		"diagnose --source redis --file x --service demo --api-p95-ms 1",
		"monitor --demo --once --api-p95-ms 1",
		"monitor --live --service demo --app-log x --once --api-p95-ms 1",
	} {
		if err := Run(context.Background(), strings.Fields(cmd), io.Discard); err == nil {
			t.Errorf("accepted %q", cmd)
		}
	}
	path := nginxExportPath(t, strings.NewReplacer("0.120", "1.000", "3.200", "1.010", "503", "200").Replace(nginxExport))
	var b bytes.Buffer
	if err := Run(context.Background(), []string{"diagnose", "--file", path, "--api-p95-ms", "1000"}, &b); err != nil || !strings.Contains(b.String(), latencySustained) {
		t.Fatal(err, b.String())
	}
}

func TestAPIP95IncidentTransitions(t *testing.T) {
	m := newTestMonitor(t)
	m.reg = builtins.withAPIP95(500)
	m.cfg.sources = []string{"api"}
	now := time.Now().UTC()
	for i, tc := range []struct {
		prev, cur int
		status    string
		changed   bool
	}{
		{400, 510, "alert", true},
		{510, 530, "alert", true},
		{530, 520, "alert", false},
		{520, 490, "recovered", true},
		{490, 480, "ok", false},
	} {
		end := now.Add(time.Duration(i) * time.Minute)
		s := sourceSample{Source: "api", Service: m.cfg.service, Start: end.Add(-time.Minute), End: end,
			Metrics: map[string]int{"previous_p95_ms": tc.prev, "p95_ms": tc.cur, "requests": 200, "errors_5xx": 0}}
		e, err := m.evaluate(context.Background(), end, []sourceSample{s}, nil)
		if err != nil || e.Status != tc.status || e.Changed != tc.changed || e.Status == "alert" && len(e.Findings) != 1 {
			t.Fatalf("step %d: %+v, %v", i, e, err)
		}
	}
}

func TestAPIP95MonitorScope(t *testing.T) {
	// Put both records well inside their respective five-minute windows.
	end := time.Now().UTC().Truncate(time.Minute)
	log := strings.NewReplacer(
		"2026-04-02T10:05:10+08:00", end.Add(-7*time.Minute).Format(time.RFC3339),
		"2026-04-02T10:43:00+08:00", end.Add(-2*time.Minute).Format(time.RFC3339),
		"0.120", "0.500", "3.200", "0.520", "503", "200",
	).Replace(nginxExport)
	path := filepath.Join(t.TempDir(), "history.db")
	args := []string{"monitor", "--live", "--service", "demo", "--nginx-file", nginxExportPath(t, log), "--once", "--history", path, "--api-p95-ms", "500"}
	for _, changed := range []bool{true, false} {
		var out bytes.Buffer
		var got incident
		err := Run(context.Background(), args, &out)
		if err != nil || json.Unmarshal(out.Bytes(), &got) != nil || got.Status != "alert" ||
			got.Changed != changed || !slices.Equal(got.Signals, []string{latencySustained}) || got.AIStatus != "disabled" {
			t.Fatal(err, out.String())
		}
	}
	// A changed policy must not close an incident recorded under another threshold.
	args[len(args)-1] = "600"
	if err := Run(context.Background(), args, io.Discard); !errors.Is(err, errJournal) {
		t.Fatal(err)
	}
}
