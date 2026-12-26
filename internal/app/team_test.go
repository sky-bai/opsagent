package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestTeamComparison(t *testing.T) {
	owners := map[string]string{
		"api": "shared", "host": "shared", "logs": "cache database",
		"redis": "cache", "origin": "cache", "db": "database", "sql": "database",
	}
	for _, tc := range []struct{ scenario, first, tail string }{
		{"cache", "cache", "redis db origin sql"},
		{"cache", "database", "db redis sql origin"},
		{"control", "cache", "db sql"},
		{"control", "database", "db sql"},
		{"normal-hit", "cache", "redis db sql"},
		{"normal-hit", "database", "db redis sql"},
		{"missing", "cache", "redis db sql"},
		{"missing", "database", "db redis sql"},
	} {
		path := strings.Fields("api host logs " + tc.tail)
		for budget := 1; budget <= 7; budget++ {
			t.Run(tc.scenario+"/"+tc.first+"/"+strconv.Itoa(budget), func(t *testing.T) {
				args := []string{"-case", tc.scenario, "-budget", strconv.Itoa(budget)}
				wantSingle := readReplan(t, nil, args...)
				if tc.scenario == "cache" && tc.first == "cache" && budget == 5 {
					args = nil // Verify all three defaults.
				} else {
					args = append(args, "-first", tc.first)
				}
				var out bytes.Buffer
				if err := builtins.teamCLI(context.Background(), append(args, "-json"), &out); err != nil {
					t.Fatal(err)
				}
				var result struct {
					Case, First string
					Single      planRun
					Team        struct {
						Budget int `json:"read_budget"`
						Steps  []struct {
							Tool   string
							Owners []string
						}
						Pending []string
						Stop    string `json:"stop_reason"`
						Report  Report
					}
				}
				if err := json.Unmarshal(out.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if result.Case != tc.scenario || result.First != tc.first || !reflect.DeepEqual(result.Single, wantSingle) {
					t.Fatal("scenario, priority or offline baseline changed", result)
				}
				r := result.Team
				n := min(budget, len(path))
				if r.Budget != budget || len(r.Steps) != n || len(r.Report.Evidence) != n {
					t.Fatal("incorrect shared read count", r)
				}
				for i, tool := range path[:n] {
					step, obs := r.Steps[i], r.Report.Evidence[i]
					if step.Tool != tool || obs.Tool != tool || strings.Join(step.Owners, " ") != owners[tool] {
						t.Fatal("unexpected step or ownership", i, step, obs)
					}
					if i < 3 && !reflect.DeepEqual(obs, wantSingle.Report.Evidence[i]) {
						t.Fatal("initial observations differ", obs)
					}
				}
				stop := "read_budget"
				if n == len(path) {
					stop = "plan_complete"
				}
				missing := ""
				if tc.scenario == "missing" && slices.Contains(path[:n], "redis") {
					missing = "redis"
				}
				if r.Stop != stop || strings.Join(r.Report.Missing, " ") != missing {
					t.Fatal("incorrect stop or missing data", r)
				}
				if n >= 3 {
					want := slices.Clone(path[n:])
					if !slices.Contains(path[:n], "redis") {
						want = slices.DeleteFunc(want, func(tool string) bool { return tool == "origin" })
					}
					slices.Sort(want)
					slices.Sort(r.Pending)
					if !slices.Equal(want, r.Pending) {
						t.Fatalf("pending %v, want %v", r.Pending, want)
					}
				}
				for _, finding := range r.Report.Findings {
					for _, ref := range finding.Sources {
						if o := r.Report.Evidence.get(ref); o.Tool == "" || o.Missing {
							t.Fatal("finding without usable evidence", finding)
						}
					}
				}
			})
		}
	}
}

func TestTeamBoundary(t *testing.T) {
	for _, args := range []string{"-budget 0", "-budget 8", "-first other", "-case other", "-live", "-file x", "extra"} {
		if err := builtins.teamCLI(context.Background(), strings.Fields(args), io.Discard); err == nil {
			t.Fatal(args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var b bytes.Buffer
	if err := Run(ctx, []string{"team"}, &b); !errors.Is(err, context.Canceled) || b.Len() != 0 {
		t.Fatal(err, b.String())
	}
	if err := Run(context.Background(), []string{"team"}, &b); err != nil || b.Len() == 0 {
		t.Fatal(err)
	}
}

func TestSupervisorIsolation(t *testing.T) {
	for _, tc := range []struct{ fault, failed, other string }{
		{"cache", "redis", "db"}, {"database", "db", "redis"},
	} {
		var out bytes.Buffer
		if err := Run(context.Background(), []string{"team", "-json", "-fault", tc.fault}, &out); err != nil {
			t.Fatal(err)
		}
		var v struct{ Team teamRun }
		if json.Unmarshal(out.Bytes(), &v) != nil {
			t.Fatal("invalid output")
		}
		r := v.Team
		if r.Stop != "partial_failure" || len(r.Steps) != 5 || len(r.Report.Evidence) != 4 ||
			len(r.Report.Unavailable) != 1 || r.Report.Unavailable[0].Tool != tc.failed ||
			r.Report.Evidence.get(tc.failed).Tool != "" || r.Report.Evidence.get(tc.other).Tool == "" {
			t.Fatal(r)
		}
	}
	s, read, _ := builtins.planFixture("cache")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	_, err := supervise(ctx, s, func(k string) (Observation, error) {
		calls++
		if k == "redis" {
			cancel()
		}
		return read(k)
	}, 7, "cache")
	if !errors.Is(err, context.Canceled) || calls != 4 {
		t.Fatal(err, calls)
	}
	_, err = supervise(context.Background(), s, func(string) (Observation, error) {
		return Observation{Tool: "sql"}, nil
	}, 7, "cache")
	if err == nil {
		t.Fatal("mismatched observation accepted")
	}
}
