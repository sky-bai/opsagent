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
	"time"
)

const fleetConfirmedExample = "../../examples/fleet/confirmed.json"

func TestFleetMemoryLearn(t *testing.T) {
	root := t.TempDir()
	dst := filepath.Join(root, "private-path.json")
	appendTo := filepath.Join(root, "new.json")
	args := []string{"casebook", "learn", "--file", fleetConfirmedExample, "--confirm", "KB-7101", "--out", dst}
	var out bytes.Buffer
	run := func(args []string, want int) {
		t.Helper()
		out.Reset()
		err := Run(context.Background(), args, &out)
		if err != nil || out.String() != fmt.Sprintf("{\"cases\":%d,\"schema\":1}\n", want) {
			t.Fatal(err, out.String())
		}
	}
	run(args, 1)
	info, err := os.Stat(dst)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal("snapshot was not private")
	}
	before, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	run([]string{"casebook", "learn", "--file", caseFixture(t, `{"schema":1,"cases":[`+validRecord+`]}`), "--base", dst, "--confirm", "KB-0001", "--out", appendTo}, 2)
	old, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(old, before) {
		t.Fatal("old snapshot changed")
	}
	run([]string{"casebook", "check", "--file", appendTo}, 2)
	for _, bad := range [][]string{args, append(args, "--out", appendTo), args[:6], append(args[:len(args):len(args)], "--confirm", "KB-7101")} {
		out.Reset()
		if err := Run(context.Background(), bad, &out); err == nil || out.Len() != 0 || strings.Contains(err.Error(), "private-path") {
			t.Fatal("unexpected overwrite or disclosure")
		}
	}
	old, err = os.ReadFile(dst)
	if err != nil || !bytes.Equal(old, before) {
		t.Fatal("overwritten on failure")
	}
}

func TestFleetMemoryRejects(t *testing.T) {
	root := t.TempDir()
	raw, err := os.ReadFile(fleetConfirmedExample)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(root, "private-marker")
	altered := func(from, to string) string { return caseFixture(t, strings.Replace(string(raw), from, to, 1)) }
	for _, tc := range []struct{ file, confirm, base string }{
		{fleetConfirmedExample, "", ""},
		{fleetConfirmedExample, "KB-7102", ""},
		{fleetConfirmedExample, "KB-7101", fleetConfirmedExample},
		{fleetConfirmedExample, "KB-7101", altered("confirmed", "revoked")},
		{altered("confirmed", "revoked"), "KB-7101", ""},
		{altered("confirmed", "draft"), "KB-7101", ""},
		{caseFixture(t, strings.ReplaceAll(strings.ReplaceAll(string(raw), "2025-", "9998-"), "2026-", "9999-")), "KB-7101", ""},
		{exampleCases, "KB-7101", ""},
		{caseFixture(t, `{"root_cause":"guess"}`), "KB-7101", ""},
	} {
		args := []string{"casebook", "learn", "--file", tc.file, "--out", dst}
		if tc.confirm != "" {
			args = append(args, "--confirm", tc.confirm)
		}
		if tc.base != "" {
			args = append(args, "--base", tc.base)
		}
		var out bytes.Buffer
		if err := Run(context.Background(), args, &out); err == nil || out.Len() != 0 || strings.Contains(err.Error(), "private") {
			t.Fatal("invalid case or path leaked")
		}
		files, err := os.ReadDir(root)
		if err != nil || len(files) != 0 {
			t.Fatal("orphaned snapshot")
		}
	}
}

func TestFleetMemoryScope(t *testing.T) {
	data, err := readExport("../../examples/fleet/windows.json", readFleet)
	if err != nil {
		t.Fatal(err)
	}
	r := data.analyze()
	r.Investigation = &fleetInvestigation{Rows: []fleetEvidence{{Service: "orders", Errors: 2, Redis: 2, MQ: 2}}}
	check := func(env, path string, n int) {
		t.Helper()
		hits, err := recallFleet(r, path, env)
		if err != nil || len(hits) != n {
			t.Fatal(err, hits)
		}
		raw, err := json.Marshal(hits)
		if err != nil || bytes.Contains(raw, []byte("Fictional")) || bytes.Contains(raw, []byte("past_cause")) || bytes.Contains(raw, []byte("verified_by")) {
			t.Fatal("private history leaked")
		}
		for _, hit := range hits {
			if hit.Service != "orders" || hit.Check != "check_cache" || hit.NextCheck == "" {
				t.Fatal(hit)
			}
		}
	}
	check("lab", fleetConfirmedExample, 1)
	check("prod", fleetConfirmedExample, 0)
	raw, err := os.ReadFile(fleetConfirmedExample)
	if err != nil {
		t.Fatal(err)
	}
	check("lab", caseFixture(t, strings.NewReplacer("redis", "rabbitmq", "check_cache", "check_queue").Replace(string(raw))), 0)
	check("lab", caseFixture(t, strings.Replace(string(raw), "confirmed", "revoked", 1)), 0)
	book, err := readCasebook(fleetConfirmedExample)
	if err != nil {
		t.Fatal(err)
	}
	c := book.Cases[0]
	for i := 2; i <= 5; i++ {
		c.ID = fmt.Sprintf("KB-710%d", i)
		book.Cases = append(book.Cases, c)
	}
	many, err := json.Marshal(book)
	if err != nil {
		t.Fatal(err)
	}
	check("lab", caseFixture(t, string(many)), 3)
	r.End = c.ValidUntil
	check("lab", fleetConfirmedExample, 0)
	r.End = c.ReviewedAt.Add(-time.Second)
	check("lab", fleetConfirmedExample, 0)
	r.End = c.ReviewedAt
	check("lab", fleetConfirmedExample, 1)
	r.Investigation.Rows[0].Errors++
	check("lab", fleetConfirmedExample, 0)
	r.Investigation = nil
	check("lab", fleetConfirmedExample, 0)
}

func recallFleet(r fleetReport, path, environment string) ([]fleetRecall, error) {
	if !alertLabel.MatchString(environment) || r.End.IsZero() {
		return nil, errCasebook
	}
	book, err := readCasebook(path)
	if err != nil {
		return nil, err
	}
	return matchFleetCases(r, book, environment), nil
}
