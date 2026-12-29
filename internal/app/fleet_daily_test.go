package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeDayExport(t *testing.T, dir, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func dayOutput(t *testing.T, dir string, extra ...string) []byte {
	t.Helper()
	var out bytes.Buffer
	args := []string{"fleet", "daily", "--dir", dir, "--date", "2026-01-01"}
	if err := Run(context.Background(), append(args, extra...), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "private-marker") {
		t.Fatal("filename leaked")
	}
	return out.Bytes()
}

func dayJSON(t *testing.T, dir string, extra ...string) fleetDailyReport {
	t.Helper()
	var r fleetDailyReport
	if err := json.Unmarshal(dayOutput(t, dir, append(extra, "--format", "json")...), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestFleetDailyWalkthrough(t *testing.T) {
	dir := t.TempDir()
	raw, err := os.ReadFile("../../examples/fleet/windows.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"private-marker.json", "another.json"} {
		writeDayExport(t, dir, name, string(raw))
	}
	writeDayExport(t, dir, "empty.txt", "ignored")
	r := dayJSON(t, dir)
	if r.Status != "partial" || r.Files != 2 || r.Duplicates != 19 || r.Errors != 23 || len(r.Sources) != 7 || r.RootCause != "unknown" {
		t.Fatal(r)
	}
	s := r.Sources[0]
	if s.Service != "payments" || s.Errors != 11 || s.Peak != 8 || s.PeakStart != "2026-01-01T00:10:00Z" || s.Missing != 1430 || s.ErrorWindows != 2 || s.Windows != 2 {
		t.Fatal(s)
	}
	if r.Sources[1].Service != "orders" || r.Sources[4].Service != "catalog" || r.Lines-r.Labeled != 5 || r.Sources[6].Empty != 1 {
		t.Fatal(r)
	}
	md := string(dayOutput(t, dir))
	for _, part := range []string{"# 故障日报", "2026-01-01", "partial", "23 行错误", "优先核查 `payments`", "1430"} {
		if !strings.Contains(md, part) {
			t.Fatal(part, md)
		}
	}
	if string(dayOutput(t, dir)) != md {
		t.Fatal("unstable report")
	}
}

func TestFleetDailyTimezonesAndNulls(t *testing.T) {
	dir := t.TempDir()
	a := `{"lines":10,"labeled":10,"errors":3}`
	b := `{"lines":0,"labeled":0,"errors":0}`
	sample := fleetInput(fleetServiceInput("api", a, "null", b))
	writeDayExport(t, dir, "night.json", strings.Replace(sample, "2026-01-01T00:00:00Z", "2025-12-31T15:55:00Z", 1))
	writeDayExport(t, dir, "first.json", strings.Replace(fleetInput(fleetServiceInput("api", a, b)), "00:00:00Z", "00:00:00+08:00", 1))
	writeDayExport(t, dir, "other.json", strings.Replace(strings.Replace(sample, "00:00:00Z", "00:00:00+08:00", 1), `"app"`, `"other"`, 1))
	writeDayExport(t, dir, "null.json", fleetInput(fleetServiceInput("gone", "null", "null")))
	r := dayJSON(t, dir, "--tz", "Asia/Shanghai")
	if r.Errors != 6 || r.Files != 4 || len(r.Sources) != 3 || r.Duplicates != 1 || r.Sources[0].Source != "app" || r.Sources[0].PeakStart != "2026-01-01T00:00:00+08:00" || r.Sources[0].Missing != 1430 || r.Sources[2].Missing != 1440 {
		t.Fatal(r)
	}
	r = dayJSON(t, dir)
	if r.Errors != 0 || r.Files != 1 || len(r.Sources) != 1 || r.Sources[0].Service != "gone" || r.Status != "partial" {
		t.Fatal(r)
	}
}

func TestFleetDailyCalendar(t *testing.T) {
	now := time.Date(2026, 1, 1, 16, 15, 0, 0, time.UTC)
	for _, tc := range []struct {
		date, zone, want string
		minutes          int
	}{
		{"", "Asia/Shanghai", "2026-01-01", 1440},
		{"", "UTC", "2025-12-31", 1440},
		{"2026-03-08", "America/New_York", "2026-03-08", 1380},
		{"2026-11-01", "America/New_York", "2026-11-01", 1500},
	} {
		r, err := fleetDay(tc.date, tc.zone, now)
		if err != nil || r.Minutes != tc.minutes || r.Date != tc.want {
			t.Fatal(tc, r, err)
		}
	}
}

func TestFleetDailyRepeatedWallTime(t *testing.T) {
	dir := t.TempDir()
	w := `{"lines":50,"labeled":50,"errors":2}`
	s := fleetInput(fleetServiceInput("api", w, w))
	for _, offset := range []string{"-04:00", "-05:00"} {
		writeDayExport(t, dir, "hour"+offset[:3]+".json", strings.Replace(s, "2026-01-01T00:00:00Z", "2026-11-01T01:00:00"+offset, 1))
	}
	var out bytes.Buffer
	args := []string{"--dir", dir, "--date", "2026-11-01", "--tz", "America/New_York", "--format", "json"}
	if err := fleetDailyCLI(context.Background(), args, &out); err != nil {
		t.Fatal(err)
	}
	var r fleetDailyReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Errors != 8 || r.Duplicates != 0 || r.Sources[0].Missing != 1480 || r.Sources[0].PeakStart != "2026-11-01T01:00:00-04:00" {
		t.Fatal(r)
	}
}

func TestFleetDailyWholeDay(t *testing.T) {
	dir := t.TempDir()
	w := `{"lines":1000000000,"labeled":1000000000,"errors":1000000000}`
	rows := strings.Split(strings.TrimSuffix(strings.Repeat(w+"|", 12), "|"), "|")
	sample := strings.Replace(fleetInput(fleetServiceInput("api", rows...)), `"minutes":5`, `"minutes":60`, 1)
	writeDayExport(t, dir, "b.json", strings.Replace(sample, "00:00:00Z", "12:00:00Z", 1))
	writeDayExport(t, dir, "a.json", sample)
	r := dayJSON(t, dir)
	if r.Status != "complete" || r.Errors != 24_000_000_000 || r.Sources[0].PeakStart != "2026-01-01T00:00:00Z" || r.Sources[0].Missing != 0 {
		t.Fatal(r)
	}
	missing := strings.Replace(sample, w, `{"lines":10,"labeled":9,"errors":8}`, 1)
	writeDayExport(t, dir, "a.json", missing)
	r = dayJSON(t, dir)
	if r.Status != "partial" || r.Lines-r.Labeled != 1 || r.Sources[0].Missing != 0 {
		t.Fatal(r)
	}
}

func TestFleetDailyRejectsConflictsAndPrivateInputs(t *testing.T) {
	w := `{"lines":10,"labeled":10,"errors":1}`
	sample := fleetInput(fleetServiceInput("api", w, w))
	reject := func(args ...string) {
		t.Helper()
		var out bytes.Buffer
		err := fleetDailyCLI(context.Background(), args, &out)
		if err == nil || strings.Contains(err.Error(), "private-marker") || out.Len() > 0 {
			t.Fatal(err, out.String())
		}
	}
	for _, bad := range []string{
		strings.Replace(sample, `"errors":1`, `"errors":2`, 1),
		strings.Replace(sample, "00:00:00Z", "00:02:00Z", 1),
		strings.Replace(sample, "00:00:00Z", "23:57:00Z", 1),
		strings.Replace(sample, "2026-01-01T00:00:00Z", "2025-12-31T23:57:00Z", 1),
		strings.Replace(sample, `"schema":1`, `"schema":1,"schema":1`, 1),
		sample + strings.Repeat(" ", fleetMaxBytes+1),
		`{"private-marker":"no"}`,
	} {
		dir := t.TempDir()
		writeDayExport(t, dir, "original.json", sample)
		writeDayExport(t, dir, "private-marker.json", bad)
		reject("--dir", dir, "--date", "2026-01-01")
	}
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "private-marker")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	reject("--dir", link+"/")
	if err := os.Symlink(filepath.Join(dir, "secret"), filepath.Join(dir, "private-marker.json")); err != nil {
		t.Fatal(err)
	}
	reject("--dir", dir)
	dir = t.TempDir()
	for _, args := range [][]string{{"--date", "2026-02-29"}, {"--date", "9999-12-31"}, {"--tz", "Local"}, {"--tz", "private-marker"}, {"--tz", "UTC", "--tz", "UTC"}, {"--format", "text"}, {"--review", "ollama-cloud"}} {
		reject(append([]string{"--dir", dir}, args...)...)
	}
	reject()
}

func TestFleetDailyNoDataAndLimits(t *testing.T) {
	dir := t.TempDir()
	if r := dayJSON(t, dir); r.Status != "no_data" || len(r.Sources) != 0 || r.Files != 0 {
		t.Fatal(r)
	}
	if !strings.Contains(string(dayOutput(t, dir)), "缺少当天窗口") {
		t.Fatal("no coverage warning")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var b bytes.Buffer
	if err := fleetDailyCLI(ctx, []string{"--dir", dir}, &b); !errors.Is(err, context.Canceled) || b.Len() != 0 {
		t.Fatal(err)
	}
	rows := make([]string, fleetDailySources)
	for i := range rows {
		rows[i] = fleetServiceInput(fmt.Sprintf("s%d", i), "null", "null")
	}
	writeDayExport(t, dir, "a.json", fleetInput(rows...))
	if got := dayJSON(t, dir); len(got.Sources) != fleetDailySources {
		t.Fatal(len(got.Sources))
	}
	writeDayExport(t, dir, "b.json", fleetInput(fleetServiceInput("extra", "null", "null")))
	if err := fleetDailyCLI(context.Background(), []string{"--dir", dir, "--date", "2026-01-01"}, &b); err == nil || b.Len() != 0 {
		t.Fatal(err)
	}
}
