package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const nginxExport = `{"time_iso8601":"2026-04-02T10:05:10+08:00","request_method":"GET","uri":"/orders/secret1","status":200,"request_time":0.120}
{"time_iso8601":"2026-04-02T10:43:00+08:00","request_method":"GET","uri":"/orders/secret2","status":503,"request_time":3.200}
`

func nginxExportPath(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "secret-access.log")
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDiagnoseNginx(t *testing.T) {
	path := nginxExportPath(t, nginxExport)
	args := []string{"diagnose", "--source", "nginx", "--file", path, "--duration", "30m"}
	var out bytes.Buffer
	if err := Run(context.Background(), args, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Nginx", "120", "3200", "5xx", "待补数据", "离线规则"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %s", want, &out)
		}
	}
	if strings.Contains(out.String(), "secret") {
		t.Fatal("text output leaked a path or URI")
	}

	filtered := nginxExport + `{"time_iso8601":"2026-04-02T10:44:00+08:00","request_method":"POST","uri":"/orders/secret3","status":200,"request_time":0.090}
{"time_iso8601":"2026-04-02T10:02:00+08:00","request_method":"GET","uri":"/health","status":200,"request_time":9.000}
{"time_iso8601":"2026-04-02T11:00:00+08:00","request_method":"GET","uri":"/orders/secret4","status":200,"request_time":6.000}
`
	args[4] = nginxExportPath(t, filtered)
	args = append(args, "--service", "shop", "--method", "GET", "--route", "/orders/:id", "--format", "json", "--end", "2026-04-02T11:00:00+08:00", "-json")
	out.Reset()
	if err := Run(context.Background(), args, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "secret") {
		t.Fatal("JSON output leaked a path or URI")
	}
	var got struct {
		Lines, Filtered int
		Outside         int `json:"outside_window"`
		Report          Report
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	r := got.Report
	if got.Lines != 5 || got.Filtered != 2 || got.Outside != 1 || r.Service != "shop" ||
		len(r.Findings) != 0 || len(r.Missing) == 0 || len(r.Evidence) == 0 {
		t.Fatalf("unexpected decision or counts: %s", &out)
	}
	api := r.Evidence[0]
	if api.Tool != "api" || api.Values["previous_p95_ms"] != 120 || api.Values["p95_ms"] != 3200 ||
		api.Values["requests"] != 1 || api.Values["errors_5xx"] != 1 {
		t.Fatalf("unexpected API evidence: %+v", api)
	}
}

func TestDiagnoseNginxLatencyPercentiles(t *testing.T) {
	// The current window has ten 80 ms, nine 130 ms and one 3200 ms request.
	const fast = `{"time_iso8601":"2026-04-02T10:42:00+08:00","request_method":"GET","uri":"/orders/1","status":200,"request_time":0.080}
`
	medium := strings.Replace(fast, "0.080", "0.130", 1)
	path := nginxExportPath(t, nginxExport+strings.Repeat(fast, 10)+strings.Repeat(medium, 9))
	args := []string{"diagnose", "-file", path, "-route", "/orders/:id"}
	var out bytes.Buffer
	if err := Run(context.Background(), args, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"P50 120 ms，P95 120 ms，P99 120 ms", "P50 80 ms，P95 130 ms，P99 3200 ms"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %s", want, &out)
		}
	}

	out.Reset()
	if err := Run(context.Background(), append(args, "-json"), &out); err != nil {
		t.Fatal(err)
	}
	type percentiles struct {
		P50 int `json:"p50_ms"`
		P95 int `json:"p95_ms"`
		P99 int `json:"p99_ms"`
	}
	var got struct{ Previous, Current percentiles }
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Previous != (percentiles{120, 120, 120}) || got.Current != (percentiles{80, 130, 3200}) {
		t.Fatalf("unexpected percentiles: %+v", got)
	}
}

func TestDiagnoseNginxRejectsUnsafeInput(t *testing.T) {
	path := nginxExportPath(t, nginxExport)
	link := path + ".symlink"
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	malformed := nginxExportPath(t, nginxExport+"secret-malformed\n")
	for _, args := range [][]string{
		{}, {"-source", "nginx"}, {"-source", "other", "-file", path},
		{"-file", path, "-duration", "30s"}, {"-file", path, "-duration", "secret"},
		{"-file", path, "-end", "secret"}, {"-file", path, "-format", "secret"},
		{"-file", path, "-live"}, {"-file", path, "secret"}, {"-file", malformed},
		{"-file", path + ".missing"}, {"-file", filepath.Dir(path)}, {"-file", link}, {"-file", os.DevNull},
	} {
		var out bytes.Buffer
		err := Run(context.Background(), append([]string{"diagnose"}, args...), &out)
		if err == nil || strings.Contains(err.Error(), "secret") || out.Len() != 0 {
			t.Fatalf("unexpected error or partial output: %v %q", err, &out)
		}
	}
}

func TestDiagnoseNginxHelpAndCancellation(t *testing.T) {
	var out bytes.Buffer
	if err := Run(context.Background(), []string{"diagnose", "-h"}, &out); !errors.Is(err, flag.ErrHelp) || !strings.Contains(out.String(), "-duration") {
		t.Fatalf("help: %v %q", err, &out)
	}
	out.Reset()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Run(ctx, []string{"diagnose", "-source", "nginx", "-file", "absent"}, &out); !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Fatalf("canceled: %v %q", err, &out)
	}
}

func TestDiagnoseNginxZeroBaseline(t *testing.T) {
	path := nginxExportPath(t, strings.Replace(nginxExport, "0.120", "0.000", 1))
	var out bytes.Buffer
	if err := Run(context.Background(), []string{"diagnose", "-file", path, "-json"}, &out); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Report     json.RawMessage
		SkipReason string `json:"skip_reason"`
		Previous   map[string]json.RawMessage
		Current    struct {
			P95MS int `json:"p95_ms"`
		}
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || string(got.Report) != "null" || got.SkipReason == "" || got.Current.P95MS != 3200 {
		t.Fatalf("want aggregates without diagnosis: %v %s", err, &out)
	}
	for _, key := range []string{"p50_ms", "p95_ms", "p99_ms"} {
		if string(got.Previous[key]) != "0" {
			t.Fatalf("expected explicit zero for previous.%s in %s", key, &out)
		}
	}
}
