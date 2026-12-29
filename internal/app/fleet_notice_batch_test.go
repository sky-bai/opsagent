package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFleetNoticeBatch(t *testing.T) {
	// Identical counts make it impossible to bind evidence by position or totals.
	data := fleetExport{Schema: 1, Start: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Minutes: 5}
	for _, name := range []string{"beta", "alpha"} {
		s := fleetSeries{Service: name, Source: "app"}
		for _, n := range []int{2, 1, 7} {
			s.Windows = append(s.Windows, &fleetWindow{Lines: 300000, Labeled: 300000, Errors: n})
		}
		data.Services = append(data.Services, s)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file, counts := filepath.Join(dir, "fleet.json"), filepath.Join(dir, "counts.json")
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	const full = `{"schema":1,"service":"alpha","source":"app","end":"2026-01-01T00:15:00Z","minutes":5,
		"lines":300000,"errors":7,"canceled":7,"critical":0,"traces":5,"matched":5,"http_2xx":5,
		"business_ok":5,"business_nonzero":0,"slow":0,"requests":100000,"http_5xx":0,"p95_ms":50,
		"baseline_windows":12,"baseline_errors":24,"baseline_lines":3600000,"baseline_p95_ms":47}`
	const partial = `{"schema":2,"service":"beta","source":"app","end":"2026-01-01T00:15:00Z","minutes":5,
		"lines":300000,"errors":7,"canceled":7,"critical":0,"timeouts":0,"traced":7,"traces":5}`
	batch := func(items ...string) string { return "[" + strings.Join(items, ",") + "]" }
	other := strings.Replace(full, "alpha", "beta", 1)
	const suppressed = "alpha:isolated_cancellations"
	const marker = "private-trace-marker"
	for _, tc := range []struct {
		name, evidence, checks string
		silent                 int
	}{
		{"reverse order", batch(partial, full), suppressed + " beta:partial", 1},
		{"both eligible", batch(other, full), suppressed + " beta:isolated_cancellations", 2},
		{"no trace", batch(strings.Replace(partial, `"traced":7,"traces":5`, `"traced":0,"traces":0`, 1)), "beta:partial", 0},
		{"wrong window", batch(full, strings.Replace(other, "00:15", "00:10", 1)), suppressed, 1},
		{"wrong source", batch(strings.Replace(other, "app", "other", 1), full), suppressed, 1},
		{"wrong total", batch(full, strings.Replace(other, "300000", "310000", 1)), suppressed, 1},
		{"duplicate across schemas", batch(full, partial, other), suppressed, 1},
		{"duplicate service", batch(full, other, full), "beta:isolated_cancellations", 1},
		{"stale duplicate", batch(strings.Replace(full, "00:15", "00:10", 1), full, partial), "beta:partial", 0},
		{"missing zero", batch(full, strings.Replace(partial, `"timeouts":0,`, "", 1)), suppressed, 1},
		{"inconsistent counts", batch(full, strings.Replace(partial, `"traced":7`, `"traced":3`, 1)), suppressed, 1},
		{"partial with extra field", batch(full, partial[:len(partial)-1]+`,"business_ok":5}`), suppressed, 1},
		{"unknown field", batch(full, other[:len(other)-1]+`,"trace_id":"`+marker+`"}`), suppressed, 1},
		{"unknown service", batch(full, strings.Replace(other, "beta", marker, 1)), suppressed, 1},
		{"oversized item", batch(full, "{"+strings.Repeat(" ", 4096)+other[1:]), suppressed, 1},
		{"256 entries", "[" + strings.Repeat(other+",", 255) + full + "]", suppressed, 1},
		{"257 entries", "[" + strings.Repeat(other+",", 256) + full + "]", "", 0},
		{"oversized file", "[" + strings.Repeat(" ", 1<<20) + full + "]", "", 0},
		{"broken document", batch(full) + "[]", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(counts, []byte(tc.evidence), 0600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			args := []string{"--file", file, "--notify", "preview", "--notice-evidence", counts}
			if err := fleetCLI(context.Background(), args, &out); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out.String(), marker) {
				t.Fatal("untrusted evidence leaked into report")
			}
			var report struct {
				Notification struct {
					Status, Preview    string
					Opened, Suppressed int
					Checks             []struct{ Service, Reason string }
				}
			}
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			n := report.Notification
			var got []string
			for _, c := range n.Checks {
				got = append(got, c.Service+":"+c.Reason)
			}
			if n.Status != "preview" || n.Opened != 2-tc.silent || n.Suppressed != tc.silent || strings.Join(got, " ") != tc.checks {
				t.Fatalf("status=%s opened=%d suppressed=%d checks=%v", n.Status, n.Opened, n.Suppressed, got)
			}
			for _, name := range []string{"alpha", "beta"} {
				if strings.Contains(n.Preview, "告警 "+name) == strings.Contains(tc.checks, name+":isolated_cancellations") {
					t.Fatalf("wrong preview decision for %s", name)
				}
			}
		})
	}
}
