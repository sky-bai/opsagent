package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

const (
	appSample = `{"time":"2026-04-02T10:29:59+08:00","service":"shop","event":"other"}
{"time":"2026-04-02T10:30:00+08:00","service":"shop","event":"pool_timeout","msg":"secret","headers":{"Authorization":"secret"}}
{"time":"2026-04-02T11:00:00+08:00","service":"shop","event":"consumer_error"}
`
	hostSample = `{"service":"shop","start":"2026-04-02T02:43:00Z","end":"2026-04-02T02:43:01Z","cpu_pct":93,"memory_pct":45}`
	dbSample   = `{"service":"shop","start":"2026-04-02T10:30:00+08:00","minutes":30,"entry":"api","signals":{"db":{"in_use":98,"capacity":100,"wait_ms":500},"sql":{"previous_count":2,"count":42,"max_ms":1300}}}`
)

func localOutput(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	err := Run(context.Background(), args, &out)
	if err != nil || strings.Contains(out.String(), "secret") || out.Len() == 0 {
		t.Fatalf("unexpected error %v or unsafe output", err)
	}
	return out.String()
}

func TestJoinExports(t *testing.T) {
	access := nginxExportPath(t, nginxExport)
	app, host, db := nginxExportPath(t, appSample), nginxExportPath(t, hostSample), nginxExportPath(t, dbSample)
	args := []string{"diagnose", "-file", access, "-service", "shop", "-end", "2026-04-02T11:00:00+08:00", "-app-log", app, "-host-file", host, "-db-snapshot", db}
	text := localOutput(t, args...)
	for _, s := range []string{"CPU 93%", "连接等待超时 1", "优先排查数据库路径", "尚未确认"} {
		if !strings.Contains(text, s) {
			t.Errorf("missing %s", s)
		}
	}
	var r exportReport
	if err := json.Unmarshal([]byte(localOutput(t, append(args, "-json")...)), &r); err != nil {
		t.Fatal(err)
	}
	if r.Application == nil || r.Application.Outside != 2 || r.Application.PoolTimeouts != 1 || r.Application.ConsumerErrors != 0 || r.Host == nil || r.Host.CPUPercent != 93 || r.Report == nil || len(r.Report.Missing) != 0 || len(r.Report.Evidence) != 5 || len(r.Report.Findings) != 2 || !reflect.DeepEqual(r.Report.Findings[0].Sources, []string{"db", "sql"}) {
		t.Fatalf("unexpected report %+v", r)
	}
	// Optional evidence must remain missing when only application events are available.
	if err := json.Unmarshal([]byte(localOutput(t, append(args[:9:9], "-json")...)), &r); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.Report.Missing, []string{"host", "db", "sql"}) || r.Report.Evidence.get("logs").Values["pool_timeouts"] != 1 {
		t.Fatalf("missing groups %v", r.Report.Missing)
	}
}

func TestRejectMismatchedExports(t *testing.T) {
	args := []string{"diagnose", "-file", nginxExportPath(t, nginxExport), "-service", "shop", "-end", "2026-04-02T11:00:00+08:00"}
	for _, tc := range [][2]string{
		{"-app-log", strings.ReplaceAll(appSample, "shop", "secret")},
		{"-app-log", strings.ReplaceAll(appSample, "04-02", "04-01")},
		{"-host-file", strings.ReplaceAll(hostSample, "shop", "secret")},
		{"-host-file", strings.ReplaceAll(hostSample, "02:43", "01:43")},
		{"-host-file", strings.ReplaceAll(hostSample, "02:43:00", "02:59:59")},
		{"-host-file", strings.ReplaceAll(strings.ReplaceAll(hostSample, "02:43:00", "02:59:59"), "02:43:01", "03:00:00")},
		{"-db-snapshot", strings.ReplaceAll(dbSample, "shop", "secret")},
		{"-db-snapshot", strings.ReplaceAll(dbSample, "10:30", "10:29")},
		{"-db-snapshot", strings.Replace(dbSample, `"minutes":30`, `"minutes":15`, 1)},
		{"-db-snapshot", strings.Replace(dbSample, `"signals":{`, `"signals":{"secret":{},`, 1)},
		{"-db-snapshot", strings.Replace(dbSample, `"signals":{`, `"signals":{"host":{"cpu_pct":9,"memory_pct":5},`, 1)},
	} {
		var out bytes.Buffer
		err := Run(context.Background(), append(args, tc[0], nginxExportPath(t, tc[1])), &out)
		if err == nil || strings.Contains(err.Error(), "secret") || out.Len() != 0 {
			t.Fatalf("bad %s accepted or leaked details: %v", tc[0], err)
		}
	}
}

func TestProjectThenDiagnose(t *testing.T) {
	for _, source := range []string{"app", "nginx"} {
		data := appSample
		if source == "nginx" {
			data = nginxExport
		}
		path := nginxExportPath(t, data)
		params := []string{"-source", source, "-file", path}
		if source == "app" {
			params = append(params, "-service", "shop")
		}
		clean := localOutput(t, append([]string{"redact"}, params...)...)
		if strings.Contains(clean, "Authorization") || strings.Contains(clean, "/orders") {
			t.Fatal("metadata leaked")
		}
		diag := append([]string{"diagnose"}, params...)
		diag = append(diag, "-end", "2026-04-02T11:00:00+08:00")
		localOutput(t, diag...)
		diag = append(diag, "-json")
		before := localOutput(t, diag...)
		diag[4] = nginxExportPath(t, clean)
		if got := localOutput(t, diag...); got != before {
			t.Fatal("projection changed statistics")
		}
		params[3] = nginxExportPath(t, data+"secret-invalid\n")
		var out bytes.Buffer
		err := Run(context.Background(), append([]string{"redact"}, params...), &out)
		if err == nil || strings.Contains(err.Error(), "secret") || out.Len() != 0 {
			t.Fatal("bad projection emitted data")
		}
	}
}

func TestLocalExportFlags(t *testing.T) {
	for _, command := range []string{"redact", "sample-linux", "diagnose"} {
		var out bytes.Buffer
		if err := Run(context.Background(), []string{command, "--help"}, &out); !errors.Is(err, flag.ErrHelp) || !strings.Contains(out.String(), "service") {
			t.Fatalf("help %s: %v", command, err)
		}
	}
	path := nginxExportPath(t, nginxExport)
	for _, args := range [][]string{
		{"diagnose", "-file", path, "-app-log", path}, {"diagnose", "-file", path, "-host-file", ""},
		{"diagnose", "-source", "app", "-file", path, "-service", "shop", "-route", "/secret"},
		{"diagnose", "-file", path, "-end", "2026-04-02T11:00:00.1Z"},
		{"redact", "-source", "app", "-file", path}, {"redact", "-source", "nginx", "-service", "secret", "-file", path},
		{"redact", "-secret"}, {"sample-linux", "-service", "shop", "-interval", "30ms"}, {"sample-linux", "-interval", "secret"},
	} {
		var out bytes.Buffer
		err := Run(context.Background(), args, &out)
		if err == nil || strings.Contains(err.Error(), "secret") || out.Len() != 0 {
			t.Fatalf("invalid flags or unsafe error: %v", err)
		}
	}
	if runtime.GOOS != "linux" {
		if err := Run(context.Background(), []string{"sample-linux", "-service", "shop"}, &bytes.Buffer{}); err == nil {
			t.Fatal("unexpected live sampling")
		}
	}
}
