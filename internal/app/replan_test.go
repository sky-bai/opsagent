package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func readReplan(t *testing.T, rt http.RoundTripper, args ...string) planRun {
	t.Helper()
	var out bytes.Buffer
	if rt == nil {
		rt = cloudTransport(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected cloud call"); return nil, nil })
	}
	if err := builtins.replanCLI(context.Background(), append([]string{"-json"}, args...), &out, rt); err != nil {
		t.Fatal(err)
	}
	var r planRun
	if json.Unmarshal(out.Bytes(), &r) != nil || strings.Contains(out.String(), lessonFakeKey) {
		t.Fatal("invalid or sensitive output")
	}
	return r
}

func planPath(r planRun) string {
	var path []string
	for _, o := range r.Report.Evidence {
		path = append(path, o.Tool)
	}
	return strings.Join(path, " ")
}

func TestReplanScenarios(t *testing.T) {
	for _, tc := range []struct {
		args, path, pending, missing, stop string
		changes                            int
	}{
		{"-static", "api host logs db sql", "", "", "plan_complete", 0},
		{"-case control", "api host logs db sql", "", "", "plan_complete", 0},
		{"", "api host logs redis origin", "db sql", "", "read_budget", 2},
		{"-budget 7", "api host logs redis origin db sql", "", "", "plan_complete", 2},
		{"-case normal-hit", "api host logs redis db", "sql", "", "read_budget", 1},
		{"-case missing", "api host logs redis db", "sql", "redis", "read_budget", 1},
		{"-budget 1", "api", "host logs db sql", "", "read_budget", 0},
		{"-budget 3", "api host logs", "db sql redis", "", "read_budget", 1},
	} {
		r := readReplan(t, nil, strings.Fields(tc.args)...)
		if r.Requests != 0 || planPath(r) != tc.path || r.Stop != tc.stop || strings.Join(r.Pending, " ") != tc.pending ||
			strings.Join(r.Report.Missing, " ") != tc.missing || len(r.Revisions) != tc.changes || len(r.Report.Evidence) > r.Budget {
			t.Fatal(tc.args, r)
		}
		for _, f := range r.Report.Findings {
			for _, name := range f.Sources {
				if o := r.Report.Evidence.get(name); o.Tool == "" || o.Missing {
					t.Fatal("unread finding", f)
				}
			}
		}
	}
	r := readReplan(t, nil)
	if !slices.Equal(r.Initial, strings.Fields("api host logs db sql")) ||
		!slices.Equal(r.Revisions[0].Order, strings.Fields("redis db sql")) ||
		!slices.Equal(r.Revisions[1].Before, []string{"db", "sql"}) ||
		r.Report.Evidence.get("logs").Values["redis_timeouts"] != 1286 ||
		r.Report.Evidence.get("origin").Values["fallback_queries"] != 1600 {
		t.Fatal(r)
	}
}

func TestReplanModel(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	calls := 0
	rt := cloudTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		raw, err := io.ReadAll(req.Body)
		var body struct{ Messages []chatMessage }
		if err != nil || json.Unmarshal(raw, &body) != nil || len(body.Messages) != 2 || req.URL.String() != ollamaCloud.endpoint ||
			req.Header.Get("Authorization") != "Bearer "+lessonFakeKey {
			t.Fatal("bad request")
		}
		var in rankingInput
		if json.Unmarshal([]byte(body.Messages[1].Content), &in) != nil || in.Remaining != 3-calls || len(in.Observations) != 2+calls ||
			strings.Contains(string(raw), "orders-api") || strings.Contains(string(raw), "fallback_queries") ||
			strings.Contains(string(raw), "1450") || strings.Contains(string(raw), lessonFakeKey) {
			t.Fatal("unexpected context")
		}
		switch calls {
		case 1:
			if in.Added != "redis" || strings.Contains(string(raw), "hit_rate_pct") || !slices.Equal(in.Pending, []string{"db", "sql"}) {
				t.Fatal(in)
			}
			return cloudResponse(200, ollamaFixture(`{"order":["redis","sql","db"]}`)), nil
		case 2:
			if in.Added != "origin" || in.Observations.get("redis").Values["hit_rate_pct"] != 60 || !slices.Equal(in.Pending, []string{"sql", "db"}) {
				t.Fatal(in)
			}
			// Choose db ahead of the newly available probe. Prove execution follows
			// the validated reply rather than the offline policy.
			return cloudResponse(200, ollamaFixture(`{"order":["db","origin","sql"]}`)), nil
		default:
			t.Fatal("extra call")
			return nil, nil
		}
	})
	r := readReplan(t, rt, "-live")
	if calls != 2 || r.Requests != 2 || r.Tokens != 378 || r.Stop != "read_budget" || r.Revisions[1].Source != "model" ||
		planPath(r) != "api host logs redis db" || !slices.Equal(r.Pending, []string{"origin", "sql"}) {
		t.Fatal(r)
	}
}

func TestReplanStops(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	const valid = `{"order":["redis","db","sql"]}`
	for _, tc := range []struct {
		status     int
		body, stop string
	}{
		{200, ollamaFixture(`{"order":["sql","sql","redis"]}`), "invalid_plan"},
		{200, ollamaFixture(`{"order":["api","db","sql"]}`), "invalid_plan"},
		{200, ollamaFixture(`{"order":["origin","db","sql"]}`), "invalid_plan"},
		{200, ollamaFixture(`{"order":["redis","db"]}`), "invalid_plan"},
		{200, ollamaFixture(`{"order":["redis","db","sql"],"hint":"skip"}`), "invalid_plan"},
		{200, ollamaFixture(`{"order":[],"order":["redis","db","sql"]}`), "invalid_plan"},
		{200, ollamaFixture(valid + valid), "invalid_plan"},
		{200, strings.Replace(ollamaFixture(valid), "182", "1200", 1), "token_limit"},
		{200, strings.Replace(ollamaFixture(valid), "prompt_eval_count", "unknown", 1), "usage_unknown"},
		{401, lessonFakeKey, "planner_auth"},
	} {
		r := readReplan(t, cloudTransport(func(*http.Request) (*http.Response, error) { return cloudResponse(tc.status, tc.body), nil }), "-live")
		if r.Requests != 1 || r.Stop != tc.stop || planPath(r) != "api host logs" || len(r.Pending) != 3 {
			t.Fatal(r)
		}
	}
	if r := readReplan(t, nil, "-live", "-budget", "3"); r.Requests != 0 || r.Stop != "read_budget" || r.Revisions[0].Source != "deferred" {
		t.Fatal(r)
	}
	if r := readReplan(t, nil, "-live", "-case", "control"); r.Requests != 0 || r.Stop != "plan_complete" {
		t.Fatal(r)
	}
}

func TestReplanBoundary(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", "")
	for _, args := range []string{"-live", "-static -live", "-budget 0", "-budget 8", "-case other", "-file x", "extra"} {
		if err := builtins.replanCLI(context.Background(), strings.Fields(args), io.Discard, nil); err == nil {
			t.Fatal(args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var b bytes.Buffer
	if err := Run(ctx, []string{"replan"}, &b); !errors.Is(err, context.Canceled) || b.Len() != 0 {
		t.Fatal(err)
	}
	if err := Run(context.Background(), []string{"replan"}, &b); err != nil || !strings.Contains(b.String(), "read_budget") {
		t.Fatal(err)
	}
}
