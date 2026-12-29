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

func TestFleetNoticeResults(t *testing.T) {
	const windows = `{"schema":1,"start":"2026-01-01T00:00:00Z","minutes":5,"services":[
        {"service":"worker","source":"jobs","windows":[{"lines":300000,"labeled":300000,"errors":1},{"lines":300000,"labeled":300000,"errors":7}]},
        {"service":"api","source":"web","windows":[{"lines":300000,"labeled":300000,"errors":1},{"lines":300000,"labeled":300000,"errors":7}]},
        {"service":"absent","source":"web","windows":[{"lines":20,"labeled":20,"errors":0},null]},
        {"service":"empty","source":"web","windows":[null,{"lines":0,"labeled":0,"errors":0}]}]}`
	const partial = `{"schema":2,"service":"api","source":"web","end":"2026-01-01T00:10:00Z","minutes":5,
        "lines":300000,"errors":7,"canceled":7,"critical":0,"timeouts":0,"traced":7,"traces":1}`
	const prefix = `{"schema":3,"service":"worker","source":"jobs","end":"2026-01-01T00:10:00Z","minutes":5,
        "lines":300000,"errors":7,"canceled":7,"critical":0,"timeouts":0,"result_service":"api","result_source":"web",`
	const one = `{"lines":7,"candidates":1,"before_us":0,"after_us":0,"transport":"ok","outcome":"success"}`
	const valid = prefix + `"scope":"gateway","traced":7,"traces":1,"groups":[` + one + `]}`
	const mixed = prefix + `"scope":"rpc","traced":6,"traces":5,"groups":[
        {"lines":2,"candidates":1,"before_us":12,"after_us":1234567,"transport":"ok","outcome":"failure"},
        {"lines":1,"candidates":1,"before_us":-1,"after_us":20,"transport":"ok","outcome":"success"},
        {"lines":1,"candidates":1,"before_us":1,"after_us":-1,"transport":"ok","outcome":"failure"},
        {"lines":1,"candidates":0},{"lines":1,"candidates":2}]}`
	const uncertain = prefix + `"scope":"device","traced":7,"traces":4,"groups":[
        {"lines":3,"candidates":1,"before_us":0,"after_us":0,"transport":"ok","outcome":"cancelled"},
        {"lines":1,"candidates":1,"before_us":0,"after_us":0,"transport":"ok","outcome":"unknown"},
        {"lines":1,"candidates":1,"before_us":0,"after_us":0,"transport":"unknown","outcome":"success"},
        {"lines":2,"candidates":1,"before_us":0,"after_us":0,"transport":"failed","outcome":"success"}]}`
	type totals struct {
		Scope                                                    string
		Service                                                  string `json:"result_service"`
		Success, Failure, Cancelled, Unknown, Missing, Ambiguous int
		Failed                                                   int `json:"transport_failed"`
		Mismatch                                                 int `json:"time_mismatch"`
		Untraced                                                 int `json:"untraced_lines"`
	}
	dir := t.TempDir()
	file, counts := filepath.Join(dir, "windows.json"), filepath.Join(dir, "evidence.json")
	if err := os.WriteFile(file, []byte(windows), 0600); err != nil {
		t.Fatal(err)
	}
	// Every case pairs the result with another independent, valid check.
	run := func(t *testing.T, item string, want *totals) {
		t.Helper()
		if err := os.WriteFile(counts, []byte("["+item+","+partial+"]"), 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := fleetCLI(context.Background(), []string{"--file", file, "--notify", "preview", "--notice-evidence", counts}, &out); err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{"private-marker", "1234567", `"before_us"`, `"groups"`} {
			if strings.Contains(out.String(), private) {
				t.Fatal("raw evidence leaked")
			}
		}
		var report struct {
			Notification struct {
				Status, Preview    string
				Opened, Suppressed int
				Checks             []struct {
					Service, Reason, Summary string
					Results                  *totals
				}
			}
		}
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		n := report.Notification
		if n.Status != "preview" || n.Opened != 2 || n.Suppressed != 0 || !strings.Contains(n.Preview, "告警 worker") {
			t.Fatal("correlation altered notification eligibility")
		}
		if len(n.Checks) == 0 || n.Checks[0].Service != "api" || n.Checks[0].Reason != "partial" || n.Checks[0].Results != nil {
			t.Fatal("unrelated check changed")
		}
		if want == nil {
			if len(n.Checks) != 1 {
				t.Fatal("invalid evidence accepted")
			}
			return
		}
		if len(n.Checks) != 2 {
			t.Fatalf("wanted worker check, got %d checks", len(n.Checks))
		}
		d := n.Checks[1]
		if d.Service != "worker" || d.Reason != "correlated" || d.Results == nil || *d.Results != *want || d.Summary == "" || !strings.Contains(n.Preview, d.Summary) {
			t.Fatalf("got %s %s %+v, want %+v with visible summary", d.Service, d.Reason, d.Results, want)
		}
	}
	t.Run("all success still alerts", func(t *testing.T) { run(t, valid, &totals{Scope: "gateway", Service: "api", Success: 1}) })
	t.Run("one outcome per covered trace", func(t *testing.T) {
		run(t, mixed, &totals{Scope: "rpc", Service: "api", Failure: 1, Mismatch: 2, Missing: 1, Ambiguous: 1, Untraced: 1})
	})
	t.Run("transport precedes business", func(t *testing.T) {
		run(t, uncertain, &totals{Scope: "device", Service: "api", Cancelled: 1, Unknown: 2, Failed: 1})
	})
	t.Run("job", func(t *testing.T) {
		run(t, strings.Replace(valid, "gateway", "job", 1), &totals{Scope: "job", Service: "api", Success: 1})
	})
	for _, tc := range []struct{ name, from, to string }{
		{"wrong target source", `"web"`, `"jobs"`},
		{"unknown service", `"api"`, `"private-marker"`},
		{"missing last window", `"api"`, `"absent"`},
		{"empty last window", `"api"`, `"empty"`},
		{"stale evidence", "00:10", "00:05"},
		{"unknown scope", "gateway", "private-marker"},
		{"trace count", `"traces":1`, `"traces":2`},
		{"line count", `"lines":7`, `"lines":6`},
		{"missing candidates", `"candidates":1,`, ""},
		{"multiple with result", `"candidates":1`, `"candidates":2`},
		{"missing with result", `"candidates":1`, `"candidates":0`},
		{"negative candidates", one, `{"lines":7,"candidates":-1}`},
		{"delta outside window", `"before_us":0`, `"before_us":-300000001`},
		{"interval longer than window", `"before_us":0,"after_us":0`, `"before_us":200000000,"after_us":100000001`},
		{"invalid transport", `"transport":"ok"`, `"transport":"private-marker"`},
		{"missing delta", `"after_us":0,`, ""},
		{"missing transport", `"transport":"ok",`, ""},
		{"missing outcome", `,"outcome":"success"`, ""},
		{"unknown outcome", "success", "private-marker"},
		{"raw trace id", `"before_us":0`, `"before_us":0,"trace_id":"private-marker"`},
		{"out of range", one, `{"lines":7,"candidates":1000001}`},
	} {
		t.Run(tc.name, func(t *testing.T) { run(t, strings.Replace(valid, tc.from, tc.to, 1), nil) })
	}
}
