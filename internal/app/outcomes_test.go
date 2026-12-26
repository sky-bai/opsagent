package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOutcomeCLI(t *testing.T) {
	const dir = "../../examples/outcomes/"
	for _, tc := range []struct {
		file, service                                              string
		success, failure, cancelled, unknown, failed200, errors5xx int
	}{
		{"orders", "orders-api", 2, 2, 1, 1, 1, 1},
		{"labels", "labels", 1, 0, 1, 0, 0, 0},
	} {
		args := []string{"diagnose", "--source", "outcomes", "--file", dir + tc.file + ".jsonl", "--service", tc.service, "--outcome-map", dir + tc.file + "-map.json"}
		var got outcomeReport
		raw := localOutput(t, append(args, "--json")...)
		if err := json.Unmarshal([]byte(raw), &got); err != nil || got.Success != tc.success || got.Failure != tc.failure ||
			got.Cancelled != tc.cancelled || got.Unknown != tc.unknown || got.HTTP200Failures != tc.failed200 ||
			got.Errors5xx != tc.errors5xx || got.Decidable != tc.success+tc.failure || got.FailureRate == nil ||
			*got.FailureRate != float64(tc.failure)/float64(got.Decidable) {
			t.Fatalf("unexpected report %s", raw)
		}
		text := localOutput(t, args...)
		if tc.failed200 > 0 && (!strings.Contains(text, "HTTP 200 中存在业务失败") || !strings.Contains(text, "50.00%")) {
			t.Fatal(text)
		}
	}
}

func TestOutcomeJoinAndPrivacy(t *testing.T) {
	log := nginxExportPath(t, `{"time":"2026-04-02T10:29:59+08:00","service":"shop","status":200,"outcome":"success"}
{"time":"2026-04-02T10:30:00+08:00","service":"shop","status":200,"result_code":"secret","body":{"message":"secret"}}
{"time":"2026-04-02T11:00:00+08:00","service":"shop","status":500,"outcome":"failure"}
`)
	config := nginxExportPath(t, `{"service":"shop","codes":{"secret":"failure"}}`)
	quiet := strings.NewReplacer("503", "200", "3.200", "0.115").Replace(nginxExport)
	args := []string{"diagnose", "--file", nginxExportPath(t, quiet), "--service", "shop", "--outcome-log", log, "--outcome-map", config, "--end", "2026-04-02T11:00:00+08:00"}
	text := localOutput(t, args...)
	var r exportReport
	if err := json.Unmarshal([]byte(localOutput(t, append(args, "--json")...)), &r); err != nil {
		t.Fatal(err)
	}
	if r.Outcomes == nil || r.Outcomes.Outside != 2 || r.Outcomes.HTTP200Failures != 1 || r.Outcomes.Errors5xx != 0 ||
		r.Report == nil || len(r.Report.Findings) != 1 || !slices.Equal(r.Report.Findings[0].Sources, []string{"outcomes"}) ||
		!strings.Contains(text, "HTTP 200 中存在业务失败") || strings.Contains(text, "入口指标未触发") {
		t.Fatal(text)
	}
}

func TestOutcomeRejectsInvalidInput(t *testing.T) {
	input := nginxExportPath(t, `{"time":"2026-01-01T00:00:00Z","service":"shop","status":200}`)
	wrong := nginxExportPath(t, `{"service":"secret","codes":{"42":"failure"}}`)
	link := input + ".link"
	if err := os.Symlink(input, link); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"diagnose", "--source", "outcomes", "--file", input},
		{"diagnose", "--source", "outcomes", "--service", "shop", "--file", input, "--route", "/secret"},
		{"diagnose", "--source", "outcomes", "--service", "shop", "--file", input, "--outcome-map", wrong},
		{"diagnose", "--source", "outcomes", "--service", "shop", "--file", input, "--outcome-map", link},
		{"diagnose", "--source", "outcomes", "--service", "shop", "--file", link},
		{"diagnose", "--source", "outcomes", "--service", "shop", "--file", input, "--outcome-log", input},
		{"diagnose", "--source", "app", "--service", "shop", "--file", input, "--outcome-map", input},
		{"monitor", "--demo", "--once", "--outcome-log", input},
		{"monitor", "--live", "--once", "--service", "shop", "--outcome-map", input},
		{"monitor", "--live", "--once", "--service", "shop", "--outcome-log", input, "--outcome-map", wrong},
	} {
		var b bytes.Buffer
		err := Run(context.Background(), args, &b)
		if err == nil || strings.Contains(err.Error(), "secret") || b.Len() != 0 {
			t.Fatalf("unsafe response %v %q", err, b.String())
		}
	}
}

func TestOutcomeMonitorTransitions(t *testing.T) {
	dir := t.TempDir()
	history, log, config := filepath.Join(dir, "m.db"), filepath.Join(dir, "secret.jsonl"), filepath.Join(dir, "secret.json")
	write := func(file, data string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(config, `{"service":"shop","codes":{"secret":"failure"}}`)
	args := []string{"monitor", "--live", "--service", "shop", "--history", history, "--once", "--outcome-log", log, "--outcome-map", config, "--window", "5m"}
	for _, tc := range []struct {
		fields, status   string
		changed, missing bool
	}{
		{`"result_code":"secret"`, "alert", true, false},
		{`"result_code":"secret"`, "alert", false, false},
		{`"outcome":"cancelled"`, "incomplete", true, true},
		{`"result_code":"NOT_MAPPED"`, "incomplete", false, true},
		{`"outcome":"success"`, "recovered", true, false},
		{`"outcome":"success"`, "ok", false, false},
	} {
		stamp := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)
		write(log, `{"time":"`+stamp+`","service":"shop","status":200,"body":"secret",`+tc.fields+`}`)
		var b bytes.Buffer
		err := Run(context.Background(), args, &b)
		var e incident
		if (err != nil) != tc.missing || json.Unmarshal(b.Bytes(), &e) != nil || e.Status != tc.status || e.Changed != tc.changed ||
			slices.Contains(e.Missing, "outcomes") != tc.missing || e.AIStatus != "disabled" || e.NotifyStatus != "disabled" || strings.Contains(b.String(), "secret") {
			t.Fatal(err, b.String())
		}
		if tc.status == "alert" && (len(e.Findings) != 1 || e.Samples[0].Metrics["http_200_failures"] != 1) {
			t.Fatal(e)
		}
		if tc.missing && len(e.Signals) != 0 {
			t.Fatal(e.Signals)
		}
	}
	write(config, `{"service":"shop","codes":{"secret":"success"}}`)
	if err := Run(context.Background(), args, io.Discard); !errors.Is(err, errJournal) {
		t.Fatal(err)
	}
	data, err := os.ReadFile(history)
	if err != nil || bytes.Contains(data, []byte("secret")) {
		t.Fatal("history contains private fields or is unreadable")
	}
}
