package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/sky-bai/opsagent/internal/app"
)

func TestPublishedReports(t *testing.T) {
	path := filepath.Join("..", "..", output)
	if err := generate(path, true); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw, ok := bytes.CutPrefix(data, []byte("window.OPS_REPORTS = "))
	if !ok {
		t.Fatal("missing browser assignment")
	}
	raw, ok = bytes.CutSuffix(raw, []byte(";\n"))
	if !ok {
		t.Fatal("missing assignment terminator")
	}
	var reports map[string]app.Report
	if err := json.Unmarshal(raw, &reports); err != nil {
		t.Fatal(err)
	}
	for name, r := range reports {
		if r.Planner != "离线规则" || r.Source != "模拟数据 "+name || len(r.Evidence) == 0 {
			t.Fatalf("expected offline evidence for %q", name)
		}
		for _, f := range r.Findings {
			for _, src := range f.Sources {
				observed := slices.ContainsFunc(r.Evidence, func(o app.Observation) bool {
					return o.Tool == src && !o.Missing
				})
				if !observed {
					t.Fatalf("%s: finding cites unavailable %s", name, src)
				}
			}
		}
	}
	if f := reports["slow"].Findings; len(f) == 0 || !slices.Equal(f[0].Sources, []string{"db", "sql"}) {
		t.Fatal("slow must cite database and SQL evidence")
	}
	if r := reports["quiet"]; len(r.Evidence) != 1 || r.Evidence[0].Tool != "api" || len(r.Missing)+len(r.Findings) != 0 {
		t.Fatal("quiet must stop after the entry check")
	}
	if r := reports["missing"]; len(r.Findings) != 0 || !slices.Equal(r.Missing, []string{"logs", "db", "sql"}) {
		t.Fatal("missing data must be explicit without a diagnosis")
	}
}

func TestCheckDoesNotWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reports.js")
	if err := generate(path, false); err != nil {
		t.Fatal(err)
	}
	if err := generate(path, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("stale"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := generate(path, true); err == nil {
		t.Fatal("accepted stale reports")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "stale" {
		t.Fatalf("check modified stale data: %v", err)
	}
}
