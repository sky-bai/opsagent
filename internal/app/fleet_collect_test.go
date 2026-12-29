package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const collectFixture = "../../examples/fleet/collect.json"

func TestFleetCollectRoundTrip(t *testing.T) {
	ctx := context.Background()
	invoke := func(mode string, more ...string) string {
		t.Helper()
		var out bytes.Buffer
		args := append([]string{"collect", "--config", collectFixture, "--mode", mode}, more...)
		if err := fleetCLI(ctx, args, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	var plan []aggregateQuery
	var calls atomic.Int32
	const row = `{"service":"api","lines":"300","labeled":"300","errors":"21","p0":"0","p1":"20","p2":"1","p3":"0"}` + "\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		if i >= len(plan) || r.URL.Query().Get("query") != plan[i].Query || r.Header.Get("Authorization") != "Bearer test-secret" || r.Method != "GET" {
			t.Error("unexpected query")
			http.Error(w, "error", 400)
			return
		}
		if i != 1 {
			_, _ = w.Write([]byte(row))
		}
	}))
	defer server.Close()
	t.Setenv("OPSAGENT_VL_LAB_URL", server.URL)
	t.Setenv("OPSAGENT_VL_LAB_TOKEN", "test-secret")
	raw := invoke("plan")
	if json.Unmarshal([]byte(raw), &plan) != nil || len(plan) != 3 || strings.Contains(raw, "test-secret") || strings.Contains(raw, server.URL) || calls.Load() != 0 {
		t.Fatal("unsafe plan")
	}
	var results []aggregateResponse
	for i, q := range plan {
		a := aggregateResponse{ID: q.ID, Complete: true, Body: row}
		if i == 1 {
			a.Body = ""
		}
		results = append(results, a)
	}
	dir := t.TempDir()
	save := func(name string, data any) string {
		t.Helper()
		b, err := json.Marshal(data)
		path := filepath.Join(dir, name)
		if err != nil || os.WriteFile(path, b, 0600) != nil {
			t.Fatal("fixture")
		}
		return path
	}
	offline := invoke("import", "--responses", save("rows", results))
	if calls.Load() != 0 || invoke("read") != offline || calls.Load() != 3 {
		t.Fatal("direct and offline paths disagree")
	}
	d, err := readInvestigation(strings.NewReader(offline))
	if err != nil || len(d.Series) != 5 {
		t.Fatal(err)
	}
	report, err := d.prepare()
	if err != nil || len(report.Cases) != 2 || !report.Cases[0].Episode.Steps[1].Gap {
		t.Fatal("missing window filled or zero series lost")
	}
	focus := report.Cases[0].ID
	t.Setenv("OLLAMA_API_KEY", "")
	var out bytes.Buffer
	if err := fleetCLI(ctx, []string{"investigate", "--file", save("input", d), "--review", "ollama-cloud", "--case", focus, "--review-dir", dir}, &out); err != nil {
		t.Fatal(err)
	}
	var r investigationReport
	if json.Unmarshal(out.Bytes(), &r) != nil || r.Quality.Requests != 0 || r.Quality.ToolChecks != 1 || r.Cases[0].Investigation.Stop != "only_baseline" || r.Cases[0].ElapsedMS != nil {
		t.Fatal("unexpected cloud spend")
	}
	if _, err = os.Stat(filepath.Join(dir, focus+".claim")); !os.IsNotExist(err) {
		t.Fatal("premature paid claim")
	}
	for _, bad := range []aggregateResponse{{plan[0].ID, false, row}, {"wrong", true, row}, {plan[0].ID, true, row + row}} {
		results[0] = bad
		out.Reset()
		if err := fleetCLI(ctx, []string{"collect", "--config", collectFixture, "--mode", "import", "--responses", save("bad", results)}, &out); err == nil || out.Len() != 0 {
			t.Fatal("accepted invalid responses")
		}
	}
}

func TestFleetCollectValidateBeforeReading(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	t.Setenv("OPSAGENT_VL_LAB_URL", srv.URL)
	t.Setenv("OPSAGENT_VL_MISSING_URL", "")
	path := filepath.Join(t.TempDir(), "input")
	fixture, err := os.ReadFile(collectFixture)
	if err != nil {
		t.Fatal(err)
	}
	cases := []string{
		strings.Replace(string(fixture), `"windows": 3`, `"windows": 13`, 1),
		strings.Replace(string(fixture), `"schema": 1`, `"schema": 1,"schema": 1`, 1),
		strings.Replace(string(fixture), `"source":`, `"endpoint":"https://example.invalid","source":`, 1),
		strings.Replace(string(fixture), `"source":`, `"token":"secret","source":`, 1),
		strings.Replace(string(fixture), `"LAB"`, `"../LAB"`, 1),
		strings.Replace(string(fixture), "}\n  ]", `},{"source":"b","profile":"MISSING","services":["worker"]}]`, 1),
	}
	for i, s := range cases {
		if err = os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		if err = collectCLI(context.Background(), []string{"--mode", "read", "--config", path}, &b); err == nil || hits.Load() != 0 || b.Len() > 0 {
			t.Fatal(i, err)
		}
	}
}
