package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestCompare(t *testing.T) {
	var out bytes.Buffer
	if err := Run(context.Background(), []string{"compare"}, &out); err != nil {
		t.Fatal(err)
	}
	var r comparison
	if json.Unmarshal(out.Bytes(), &r) != nil || r.Budget != 5 || len(r.Rows) != 16 {
		t.Fatal("bad comparison")
	}
	totals := map[string][2]int{}
	for _, row := range r.Rows {
		if len(row.Path) != 5 || row.Requests != 0 || row.Tokens != 0 {
			t.Fatal(row)
		}
		n := totals[row.Strategy]
		if row.Follow {
			n[0]++
		}
		if row.Coverage {
			n[1]++
		}
		totals[row.Strategy] = n
	}
	for k, n := range map[string][2]int{"static": {1, 1}, "offline": {4, 3}, "team:cache": {3, 4}, "team:database": {3, 4}} {
		if totals[k] != n {
			t.Fatal(k, totals)
		}
	}
	for _, args := range []string{"-budget 0", "-live", "-models a,b", "-live -models a,a", "-live -models a,b,c"} {
		if err := Run(context.Background(), append([]string{"compare"}, strings.Fields(args)...), io.Discard); err == nil {
			t.Fatal(args)
		}
	}
}

func TestCompareModelRouting(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	calls := map[string]int{}
	rt := cloudTransport(func(req *http.Request) (*http.Response, error) {
		var body struct {
			Model    string
			Messages []chatMessage
		}
		if req.URL.String() != ollamaCloud.endpoint || json.NewDecoder(req.Body).Decode(&body) != nil || len(body.Messages) != 2 {
			t.Fatal("route")
		}
		calls[body.Model]++
		var in rankingInput
		if json.Unmarshal([]byte(body.Messages[1].Content), &in) != nil {
			t.Fatal("missing input")
		}
		order := append([]string{in.Added}, in.Pending...)
		if body.Model == "fixture-b" && in.Added == "origin" {
			order = []string{"db", "origin", "sql"}
		}
		raw, _ := json.Marshal(map[string][]string{"order": order})
		return cloudResponse(200, ollamaFixture(string(raw))), nil
	})
	var out bytes.Buffer
	err := builtins.compareCLI(context.Background(), []string{"-live", "-models", "fixture-a,fixture-b"}, &out, rt)
	var r comparison
	if err != nil || json.Unmarshal(out.Bytes(), &r) != nil || len(r.Rows) != 24 || calls["fixture-a"] != 4 || calls["fixture-b"] != 4 ||
		strings.Contains(out.String(), lessonFakeKey) {
		t.Fatal(err, calls)
	}
	if !r.Rows[4].Follow || r.Rows[4].Coverage || r.Rows[5].Follow || !r.Rows[5].Coverage || r.Rows[5].Tokens == 0 {
		t.Fatal(r.Rows[4:6])
	}
}
