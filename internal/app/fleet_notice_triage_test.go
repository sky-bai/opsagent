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

func TestFleetNoticeTriagePreview(t *testing.T) {
	const marker = "private-trace-marker"
	t.Setenv("OPSAGENT_NOTIFY_SECRET", marker)
	for _, tc := range []struct {
		name           string
		change         map[string]any
		wantSuppressed int
	}{
		{"confirmed cancellations", nil, 1},
		{"no evidence", nil, 0},
		{"unreadable evidence", nil, 0},
		{"missing zero value", map[string]any{"critical": nil}, 0},
		{"wrong end", map[string]any{"end": "2026-01-01T00:10:00Z"}, 0},
		{"wrong service", map[string]any{"service": "other"}, 0},
		{"wrong source", map[string]any{"source": "other"}, 0},
		{"unknown field", map[string]any{"trace_id": marker}, 0},
		{"critical", map[string]any{"critical": 1}, 0},
		{"unknown result", map[string]any{"business_ok": 4}, 0},
		{"nonzero result", map[string]any{"business_ok": 4, "business_nonzero": 1}, 0},
		{"missing business", map[string]any{"business_ok": nil}, 0},
		{"other error", map[string]any{"canceled": 6}, 0},
		{"unmatched trace", map[string]any{"matched": 4, "http_2xx": 4}, 0},
		{"non success", map[string]any{"http_2xx": 4}, 0},
		{"server error", map[string]any{"http_5xx": 1}, 0},
		{"slow", map[string]any{"slow": 1}, 0},
		{"high latency", map[string]any{"p95_ms": 1100}, 0},
		{"short history", map[string]any{"baseline_windows": 5}, 0},
		{"zero baseline", map[string]any{"baseline_errors": 0}, 0},
		{"low traffic", map[string]any{"requests": 10}, 0},
		{"sustained", map[string]any{"lines": 100, "requests": 80}, 0},
		{"absolute threshold", map[string]any{"errors": 20, "canceled": 20}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev := map[string]any{
				"schema": 1, "service": "api", "source": "app", "end": "2026-01-01T00:15:00Z", "minutes": 5,
				"lines": 300000, "errors": 7, "canceled": 7, "traces": 5, "matched": 5, "http_2xx": 5, "business_ok": 5, "business_nonzero": 0,
				"slow": 0, "critical": 0, "requests": 100000, "http_5xx": 0, "p95_ms": 50,
				"baseline_windows": 12, "baseline_errors": 24, "baseline_lines": 3600000, "baseline_p95_ms": 47,
			}
			for k, v := range tc.change {
				if v == nil {
					delete(ev, k)
				} else {
					ev[k] = v
				}
			}
			windows := make([]*fleetWindow, 3)
			for i, n := range []int{2, 1, ev["errors"].(int)} {
				if tc.name == "sustained" {
					n = 7
				}
				lines := ev["lines"].(int)
				windows[i] = &fleetWindow{Lines: lines, Labeled: lines, Errors: n}
			}
			data := fleetExport{Schema: 1, Start: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Minutes: 5,
				Services: []fleetSeries{{Service: "api", Source: "app", Windows: windows}}}
			dir := t.TempDir()
			write := func(name string, v any) string {
				t.Helper()
				raw, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(dir, name)
				if err := os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
				return path
			}
			args := []string{"--file", write("windows.json", data), "--notify", "preview"}
			switch tc.name {
			case "no evidence":
			case "unreadable evidence":
				args = append(args, "--notice-evidence", filepath.Join(dir, marker))
			default:
				args = append(args, "--notice-evidence", write("counts.json", ev))
			}
			var out bytes.Buffer
			err := fleetCLI(context.Background(), args, &out)
			if strings.Contains(out.String(), marker) || err != nil && strings.Contains(err.Error(), marker) {
				t.Fatal("sensitive evidence or path exposed")
			}
			if err != nil {
				t.Fatal(err)
			}
			var report struct {
				Notification struct {
					Status, Preview    string
					Opened, Suppressed int
				}
			}
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			n := report.Notification
			if n.Status != "preview" || n.Opened != 1-tc.wantSuppressed || n.Suppressed != tc.wantSuppressed || (n.Preview != "") != (n.Opened == 1) {
				t.Fatalf("status=%s opened=%d suppressed=%d preview=%t", n.Status, n.Opened, n.Suppressed, n.Preview != "")
			}
		})
	}
}

func TestCancellationKeepsOpenAndUnrelatedIncidents(t *testing.T) {
	quiet := &fleetWindow{Lines: 300000, Labeled: 300000}
	bad := &fleetWindow{Lines: 300000, Labeled: 300000, Errors: 7}
	r := noticeFlowReport(0, quiet, bad)
	r.noticeCheck = &noticeDecision{Service: "api", Reason: "isolated_cancellations"}
	other := r.Services[0]
	other.Service = "other"
	r.Services = append(r.Services, other)
	state, n, body, err := r.noticePlan(fleetNoticeState{})
	if err != nil || n.Opened != 1 || n.Suppressed != 1 || strings.Contains(body, "告警 api") || !strings.Contains(body, "告警 other") || len(state.Active) != 1 {
		t.Fatal(n, err)
	}
	state.Active["api"] = fleetNoticeActive{Source: "private-source", Clean: 2}
	next, n, _, err := r.noticePlan(state)
	if a, ok := next.Active["api"]; err != nil || !ok || a.Clean != 0 || n.Recovered != 0 || n.Suppressed != 0 {
		t.Fatal(n, err)
	}
}

func TestCancellationDoesNotReserveDelivery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	r := noticeFlowReport(0, &fleetWindow{Lines: 500, Labeled: 500}, &fleetWindow{Lines: 500, Labeled: 500, Errors: 7})
	r.noticeCheck = &noticeDecision{Service: "api", Reason: "isolated_cancellations"}
	n, err := r.deliverNotice(context.Background(), path, func(context.Context, string) error { t.Fatal("unexpected call"); return nil })
	if err != nil || n.Status != "quiet" || n.Suppressed != 1 {
		t.Fatal(err, n)
	}
	state, err := readNoticeState(path, 5)
	if err != nil || state.Used != 0 || len(state.Active) != 0 || !state.End.Equal(r.End) {
		t.Fatal(state, err)
	}
}
