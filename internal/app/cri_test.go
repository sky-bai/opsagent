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

const criSample = "../../examples/cri/requests.cri"
const criMap = "../../examples/outcomes/orders-map.json"
const criRow = `2026-01-08T01:31:00Z stdout F {"service":"orders-api","method":"POST","route":"/orders/:id","duration_ms":2500,"status":200,"result_code":"42","authorization":"secret","query":"secret","request_id":"secret"}` + "\n"

func TestCRIWindow(t *testing.T) {
	args := []string{"diagnose", "--source", "cri", "--service", "orders-api", "--file", criSample, "--outcome-map", criMap, "--api-p95-ms", "2200", "--route", "/orders/:id", "--method", "POST", "--end", "2026-01-08T09:32:00+08:00", "--duration", "2m"}
	raw := localOutput(t, append(args, "--json")...)
	var r criReport
	if json.Unmarshal([]byte(raw), &r) != nil || r.Matched != 2 || r.Filtered != 1 || r.Outside != 1 || r.HTTP200Failures != 1 || r.P95MS != 2200 || r.Stdout != 1 || r.Stderr != 1 || !slices.Contains(r.Signals, latencyAtLimit) || strings.Contains(raw, "/orders") {
		t.Fatal(raw)
	}
	if text := localOutput(t, args...); !strings.Contains(text, "P95 2200 ms") || !strings.Contains(text, "50.00%") {
		t.Fatal(text)
	}
}

func TestCRISourceGuards(t *testing.T) {
	diag := []string{"diagnose", "--source", "cri", "--file", criSample, "--service", "orders-api"}
	mon := []string{"monitor", "--live", "--service", "orders-api", "--once", "--cri-file", criSample}
	for _, args := range [][]string{
		append(diag, "--file", "secret"), append(diag, "--source", "nginx"), append(diag, "--service", "secret"), append(diag, "--app-log", "secret"), append(diag, "--format", "json"), append(diag, "--outcome-log", "secret"),
		append(mon, "--nginx-file", "secret"), append(mon, "--app-log", "secret"), append(mon, "--outcome-log", "secret"), append(mon, "--cri-file", "secret"), append(mon, "--method", "get"),
		{"monitor", "--demo", "--once", "--cri-file", "secret"},
	} {
		var b bytes.Buffer
		if err := Run(context.Background(), args, &b); err == nil || b.Len() != 0 || strings.Contains(err.Error(), "secret") {
			t.Fatal(args, err, b.String())
		}
	}
}

func TestCRIMonitor(t *testing.T) {
	history := filepath.Join(t.TempDir(), "events.db")
	log := nginxExportPath(t, "")
	args := []string{"monitor", "--live", "--service", "orders-api", "--once", "--history", history, "--outcome-map", criMap, "--cri-file", log, "--api-p95-ms", "2000", "--method", "POST"}
	for _, tc := range []struct{ row, status string }{
		{criRow, "alert"},
		{strings.Replace(criRow, "POST", "GET", 1), "incomplete"},
		{strings.Replace(criRow, "stdout F", "stdout P", 1), "incomplete"},
		{strings.NewReplacer("2500", "10", `"42"`, `"OK"`).Replace(criRow), "recovered"},
	} {
		stamp := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)
		if err := os.WriteFile(log, []byte(strings.Replace(tc.row, "2026-01-08T01:31:00Z", stamp, 1)), 0600); err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		err := Run(context.Background(), args, &b)
		var e incident
		if (err != nil) != (tc.status == "incomplete") || json.Unmarshal(b.Bytes(), &e) != nil || e.Status != tc.status || strings.Contains(b.String(), "secret") || slices.Contains(e.Missing, "cri") != (tc.status == "incomplete") {
			t.Fatal(b.String(), err)
		}
		if tc.status == "alert" && (len(e.Findings) != 1 || !slices.Contains(e.Signals, latencyAtLimit) || e.Samples[0].Metrics["http_200_failures"] != 1) {
			t.Fatal(e)
		}
	}
	if err := Run(context.Background(), append(args, "--route", "/orders/:id"), io.Discard); !errors.Is(err, errJournal) {
		t.Fatal(err)
	}
}
