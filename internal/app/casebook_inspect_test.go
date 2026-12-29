package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func inspectionFile(t *testing.T) string {
	t.Helper()
	rows := []string{validRecord}
	for i, change := range [][2]string{
		{"confirmed", "revoked"}, {"2026-03-01", "2026-01-30"}, {"2025-03-01", "2026-02-01"},
		{"orders-api", "other"}, {"lab", "other"}, {`"http","latency"`, `"latency","http"`},
		{"compare_status", "compare_stages"}, {"2026-03-01", "2026-03-02"},
	} {
		row := strings.Replace(validRecord, "KB-0001", fmt.Sprintf("KB-%04d", i+2), 1)
		rows = append(rows, strings.Replace(row, change[0], change[1], 1))
	}
	return caseFixture(t, `{"schema":1,"cases":[`+strings.Join(rows, ",")+`]}`)
}

func inspectCases(t *testing.T, path, mode string, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	flags := []string{"casebook", mode, "--file", path, "--env", "lab", "--service", "orders-api", "--as-of", "2026-01-30T00:00:00Z"}
	if err := Run(context.Background(), append(flags, args...), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "KB-0005") || strings.Contains(out.String(), "KB-0006") {
		t.Fatal("out of scope")
	}
	return out.String()
}

func TestCasebookAudit(t *testing.T) {
	path := inspectionFile(t)
	raw := inspectCases(t, path, "audit")
	if strings.Contains(raw, "private") || raw != inspectCases(t, path, "audit", "--within-days", "30") {
		t.Fatal(raw)
	}
	var report caseAudit
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatal(err)
	}
	if report.States != (caseStateCounts{4, 1, 1, 1}) || report.Expiring != 3 || len(report.Entries) != 7 || len(report.Overlaps) != 1 ||
		!slices.Equal(report.Overlaps[0].IDs, []string{"KB-0001", "KB-0007", "KB-0008", "KB-0009"}) ||
		!slices.Equal(report.Overlaps[0].Signals, []string{"http", "latency"}) {
		t.Fatal(raw)
	}
	if strings.Contains(inspectCases(t, path, "audit", "--within-days", "29"), `"expiring_soon":true`) {
		t.Fatal("premature expiry")
	}
}

func TestCasebookExplain(t *testing.T) {
	path := inspectionFile(t)
	raw := inspectCases(t, path, "search", "--signals", "latency", "--explain")
	var result struct {
		Explanation caseExplanation `json:"explanation"`
		Cases       []caseReference `json:"historical_cases"`
		Cause       string          `json:"root_cause"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatal(err)
	}
	d := result.Explanation
	if result.Cause != "unknown" || d.Reason != "missing_signals" || len(result.Cases) != 0 || len(d.Missing) != 4 || d.States != (caseStateCounts{4, 1, 1, 1}) || strings.Contains(raw, "private") {
		t.Fatal(raw)
	}
	for _, entry := range d.Missing {
		if !slices.Equal(entry.Missing, []string{"http"}) || entry.ID < "KB-0007" && entry.ID != "KB-0001" {
			t.Fatal(raw)
		}
	}
	raw = inspectCases(t, path, "search", "--signals", "latency,http", "--explain")
	if err := json.Unmarshal([]byte(raw), &result); err != nil || len(result.Cases) != 3 || result.Cases[2].ID != "KB-0008" || result.Explanation.Matched != 4 || result.Explanation.Omitted != 1 || result.Explanation.Reason != "matched" {
		t.Fatal(raw)
	}
	plain := inspectCases(t, path, "search", "--signals", "latency,http")
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "explanation")
	expected, err := json.Marshal(fields)
	if err != nil || plain != string(expected)+"\n" {
		t.Fatal("plain search changed")
	}
	for _, tc := range []struct{ row, reason string }{
		{strings.Replace(validRecord, "lab", "other", 1), "no_scoped_cases"},
		{strings.Replace(validRecord, "confirmed", "revoked", 1), "no_active_cases"},
	} {
		file := caseFixture(t, `{"schema":1,"cases":[`+tc.row+`]}`)
		got := inspectCases(t, file, "search", "--signals", "latency,http", "--explain")
		if !strings.Contains(got, tc.reason) || strings.Contains(got, "KB-") {
			t.Fatal(got)
		}
	}
}

func TestCasebookAuditArgs(t *testing.T) {
	for _, days := range []string{"0", "-1", "366", "1.5", ""} {
		var out bytes.Buffer
		err := Run(context.Background(), []string{"casebook", "audit", "--file", exampleCases, "--env", "lab", "--service", "orders-api", "--as-of", "2026-01-30T00:00:00Z", "--within-days", days}, &out)
		if err == nil || out.Len() != 0 {
			t.Fatal(days)
		}
	}
}
