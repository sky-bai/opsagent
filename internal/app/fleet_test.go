package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fleetInput(rows ...string) string {
	return `{"schema":1,"start":"2026-01-01T00:00:00Z","minutes":5,"services":[` + strings.Join(rows, ",") + `]}`
}

func fleetServiceInput(name string, windows ...string) string {
	return fmt.Sprintf(`{"service":%q,"source":"app","windows":[%s]}`, name, strings.Join(windows, ","))
}

func fleetFile(t *testing.T, raw string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "private-marker.json")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func runFleetFile(t *testing.T, path string, valid bool) []byte {
	t.Helper()
	var out bytes.Buffer
	err := Run(context.Background(), []string{"fleet", "--file", path}, &out)
	if strings.Contains(out.String(), "private-marker") || err != nil && strings.Contains(err.Error(), "private-marker") {
		t.Fatal("input or path leaked")
	}
	if valid {
		if err != nil || !json.Valid(out.Bytes()) {
			t.Fatal("expected JSON report", err)
		}
	} else if err == nil || out.Len() != 0 {
		t.Fatal("invalid fleet input must fail without a partial report")
	}
	return out.Bytes()
}

const (
	fleetErrorWindow   = `{"lines":100,"labeled":100,"errors":5}`
	fleetCleanWindow   = `{"lines":100,"labeled":100,"errors":0}`
	fleetZeroWindow    = `{"lines":0,"labeled":0,"errors":0}`
	fleetPartialWindow = `{"lines":100,"labeled":99,"errors":0}`
)

func TestFleetWindowPriority(t *testing.T) {
	const (
		two       = `{"lines":80,"labeled":80,"errors":2}`
		twenty    = `{"lines":20,"labeled":20,"errors":0}`
		twentyOne = `{"lines":21,"labeled":21,"errors":0}`
	)
	// Expected output order. Insert rows in reverse to also exercise ties.
	cases := []struct{ name, state, a, b, c string }{
		{"z-recur", "recurring", fleetErrorWindow, fleetCleanWindow, two},
		{"a-gap", "errors", fleetErrorWindow, "null", fleetErrorWindow},
		{"b-incomplete", "errors", fleetErrorWindow, fleetPartialWindow, fleetErrorWindow},
		{"c-no-lines", "errors", fleetErrorWindow, fleetZeroWindow, fleetErrorWindow},
		{"d-persistent", "errors", fleetErrorWindow, fleetErrorWindow, two},
		{"e-error-drop", "errors", fleetCleanWindow, fleetErrorWindow, `{"lines":1,"labeled":1,"errors":1}`},
		{"a-drop", "volume_drop", "null", fleetErrorWindow, twenty},
		{"b-zero", "volume_drop", fleetCleanWindow, fleetErrorWindow, fleetZeroWindow},
		{"c-large", "volume_drop", fleetCleanWindow, `{"lines":1000000000,"labeled":1000000000,"errors":1}`, `{"lines":200000000,"labeled":200000000,"errors":0}`},
		{"a-missing", "missing", fleetCleanWindow, fleetErrorWindow, "null"},
		{"b-all-missing", "missing", "null", "null", "null"},
		{"a-empty", "empty", fleetErrorWindow, fleetCleanWindow, fleetZeroWindow},
		{"a-unlabeled", "unlabeled", fleetErrorWindow, fleetCleanWindow, fleetPartialWindow},
		{"a-no-prior-error", "quiet", fleetErrorWindow, fleetCleanWindow, twenty},
		{"b-not-drop", "quiet", fleetCleanWindow, fleetErrorWindow, twentyOne},
	}
	var rows []string
	for i := len(cases) - 1; i >= 0; i-- {
		tc := cases[i]
		rows = append(rows, fleetServiceInput(tc.name, tc.a, tc.b, tc.c))
	}
	var result struct {
		Root     string `json:"root_cause"`
		Services []struct {
			Service, Source, State string
			Next                   string `json:"next_check"`
			Windows                []json.RawMessage
		}
	}
	raw := runFleetFile(t, fleetFile(t, fleetInput(rows...)), true)
	if err := json.Unmarshal(raw, &result); err != nil || result.Root != "unknown" || len(result.Services) != len(cases) {
		t.Fatal("invalid report", err, result.Root, len(result.Services))
	}
	for i, v := range result.Services {
		tc := cases[i]
		if v.Service != tc.name || v.State != tc.state || v.Source != "app" || strings.TrimSpace(v.Next) == "" || len(v.Windows) != 3 {
			t.Fatalf("row %d got %q %q want %q %q", i, v.Service, v.State, tc.name, tc.state)
		}
		for j, w := range []string{tc.a, tc.b, tc.c} {
			if (string(v.Windows[j]) == "null") != (w == "null") {
				t.Fatalf("%s window %d changed missingness", tc.name, j)
			}
		}
	}
}

func TestFleetStrictInput(t *testing.T) {
	row := fleetServiceInput("orders", fleetCleanWindow, fleetErrorWindow)
	valid := fleetInput(row)
	change := func(a, b string) string { return strings.Replace(valid, a, b, 1) }
	bad := map[string]string{
		"name too long":         change("orders", strings.Repeat("a", 64)),
		"source too long":       change("app", strings.Repeat("a", 64)),
		"invalid start":         change("2026-01-01", "2026-02-30"),
		"missing minutes":       change(`"minutes":5,`, ""),
		"empty":                 "",
		"trailing":              valid + valid,
		"null services":         `{"schema":1,"start":"2026-01-01T00:00:00Z","minutes":5,"services":null}`,
		"empty services":        fleetInput(),
		"duplicate service":     fleetInput(row, strings.Replace(row, "app", "gateway", 1)),
		"empty name":            change("orders", ""),
		"invalid name":          change("orders", "/private-marker"),
		"invalid source":        change("app", "private-marker/"),
		"no source":             change(`"source":"app",`, ""),
		"unmatched windows":     fleetInput(row, fleetServiceInput("catalog", "null", "null", "null")),
		"one window":            fleetInput(fleetServiceInput("orders", fleetCleanWindow)),
		"13 windows":            fleetInput(fleetServiceInput("orders", strings.Repeat("null,", 12)+"null")),
		"schema":                change(`"schema":1`, `"schema":2`),
		"unaligned":             change("00:00:00Z", "00:00:01Z"),
		"minutes low":           change(`"minutes":5`, `"minutes":0`),
		"minutes high":          change(`"minutes":5`, `"minutes":61`),
		"duplicate root":        change(`"schema":`, `"schema":1,"schema":`),
		"duplicate service key": change(`"source":`, `"source":"app","source":`),
		"duplicate count":       change(`"errors":`, `"errors":0,"errors":`),
		"unknown root":          change(`"schema":`, `"private-marker":1,"schema":`),
		"unknown service key":   change(`"service":`, `"log":"private-marker","service":`),
		"unknown count":         change(`"errors":`, `"text":"private-marker","errors":`),
		"negative":              change(`"errors":0`, `"errors":-1`),
		"count overflow":        change(`"lines":100`, `"lines":1000000001`),
		"fraction":              change(`"lines":100`, `"lines":100.5`),
		"missing lines":         change(fleetCleanWindow, `{"labeled":0,"errors":0}`),
		"missing labeled":       change(fleetCleanWindow, `{"lines":0,"errors":0}`),
		"missing errors":        change(fleetCleanWindow, `{"lines":0,"labeled":0}`),
		"null count":            change(`"errors":0`, `"errors":null`),
		"too many labels":       change(`"labeled":100`, `"labeled":101`),
		"too many errors":       change(fleetCleanWindow, `{"lines":10,"labeled":1,"errors":2}`),
		"oversize":              valid + strings.Repeat(" ", (256<<10)+1-len(valid)),
	}
	for name, raw := range bad {
		t.Run(name, func(t *testing.T) { runFleetFile(t, fleetFile(t, raw), false) })
	}
	runFleetFile(t, t.TempDir(), false)
	path := fleetFile(t, valid)
	if err := os.Symlink(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	runFleetFile(t, path+".link", false)
}

func TestFleetLimits(t *testing.T) {
	rows := make([]string, 257)
	for i := range rows {
		rows[i] = fleetServiceInput(fmt.Sprintf("service-%03d", i), strings.Repeat("null,", 11)+fleetErrorWindow)
	}
	runFleetFile(t, fleetFile(t, fleetInput(rows...)), false)
	valid := strings.Replace(fleetInput(rows[:256]...), `"minutes":5`, `"minutes":60`, 1)
	runFleetFile(t, fleetFile(t, valid+strings.Repeat(" ", (256<<10)-len(valid))), true)
	const large = `{"lines":1000000000,"labeled":1000000000,"errors":1000000000}`
	runFleetFile(t, fleetFile(t, strings.Replace(fleetInput(fleetServiceInput("svc", large, large)), `"minutes":5`, `"minutes":1`, 1)), true)
}

// Even with a clean window, a gap between the errors breaks the evidence chain.
func TestFleetInterruptedRecurrence(t *testing.T) {
	for _, gap := range []string{"null", fleetPartialWindow} {
		for _, pair := range [][2]string{{gap, fleetCleanWindow}, {fleetCleanWindow, gap}} {
			row := fleetServiceInput("orders", fleetErrorWindow, pair[0], pair[1], fleetErrorWindow)
			raw := runFleetFile(t, fleetFile(t, fleetInput(row)), true)
			var report struct{ Services []struct{ State string } }
			if json.Unmarshal(raw, &report) != nil || len(report.Services) != 1 || report.Services[0].State != "errors" {
				t.Fatalf("unobserved interval counted as a recurrence: %v", pair)
			}
		}
	}
}

func TestFleetCoverageAndText(t *testing.T) {
	partial := `{"lines":12,"labeled":4,"errors":2}`
	raw := fleetInput(
		fleetServiceInput("orders", fleetCleanWindow, partial),
		fleetServiceInput("catalog", fleetZeroWindow, "null"),
		fleetServiceInput("edge", "null", fleetZeroWindow),
		fleetServiceInput("worker", fleetErrorWindow, fleetCleanWindow),
	)
	path := fleetFile(t, strings.Replace(raw, "00:00:00Z", "08:00:00+08:00", 1))
	var result struct {
		Start, End string
		Coverage   []map[string]int
		Counts     map[string]int
	}
	if err := json.Unmarshal(runFleetFile(t, path, true), &result); err != nil {
		t.Fatal(err)
	}
	if result.Start != "2026-01-01T00:00:00Z" || result.End != "2026-01-01T00:10:00Z" || len(result.Coverage) != 2 || result.Counts["errors"] != 1 || result.Counts["missing"] != 1 {
		t.Fatal(result)
	}
	for i, c := range result.Coverage {
		if c["reported"] != 3 || c["nonempty"] != 2 || c["fully_labeled"] != 2-i || c["with_errors"] != 1 {
			t.Fatal(result)
		}
	}
	var out bytes.Buffer
	args := []string{"fleet", "--file", path, "--format", "text"}
	if err := Run(context.Background(), args, &out); err != nil || !strings.Contains(out.String(), "2/4/12") || !strings.Contains(out.String(), "0/0/0 → —") {
		t.Fatal(err, out.String())
	}
	for _, extra := range [][]string{{"--file", path}, {"--format", "text"}, {"--ai"}, {"private-marker"}} {
		out.Reset()
		if err := Run(context.Background(), append(args, extra...), &out); err == nil || out.Len() != 0 || strings.Contains(err.Error(), "private-marker") {
			t.Fatal("ambiguous input")
		}
	}
}

func TestFleetExample(t *testing.T) {
	raw := runFleetFile(t, filepath.Join("..", "..", "examples", "fleet", "windows.json"), true)
	var r struct{ Services []struct{ State string } }
	if json.Unmarshal(raw, &r) != nil || len(r.Services) != 7 {
		t.Fatal("unexpected example report")
	}
	for i, expected := range []string{"recurring", "errors", "volume_drop", "missing", "empty", "unlabeled", "quiet"} {
		if r.Services[i].State != expected {
			t.Fatalf("example row %d: expected %s", i, expected)
		}
	}
}
