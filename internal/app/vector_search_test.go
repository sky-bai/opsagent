package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestVectorCosine(t *testing.T) {
	for _, tc := range []struct {
		a, b demoVector
		want float64
		ok   bool
	}{
		{demoVector{1, 2, 0}, demoVector{2, 4, 0}, 1, true},
		{demoVector{1, 0, 0}, demoVector{0, 0, 1}, 0, true},
		{demoVector{}, demoVector{0, 0, 1}, 0, false},
		{demoVector{1, 0, 0}, demoVector{}, 0, false},
		{demoVector{math.NaN(), 0, 0}, demoVector{1, 0, 0}, 0, false},
	} {
		if v, ok := cosine(tc.a, tc.b); ok != tc.ok || math.Abs(v-tc.want) > 1e-10 {
			t.Fatal(tc, v, ok)
		}
	}
	if v := symptomVector(map[string][]string{"host": {"CPU 高"}}); v != (demoVector{}) {
		t.Fatal(v)
	}
}

func TestVectorSearch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cases.db")
	ctx := context.Background()
	for _, file := range []string{"pool", "slow-query", "upstream"} {
		if err := Run(ctx, []string{"memory", "save", "-db", path, "-review", exampleDir + "reviews/" + file + ".json"}, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	get := func(after string, args ...string) vectorView {
		t.Helper()
		var out bytes.Buffer
		err := Run(ctx, append([]string{"memory", "search", "-db", path, "-env", "lab", "-case", "mysql-pool", "-after", after}, args...), &out)
		var view vectorView
		if err != nil || json.Unmarshal(out.Bytes(), &view) != nil || view.Space != "manual-demo-v1" || view.Hits == nil || strings.Contains(out.String(), "confirmed_cause") {
			t.Fatal(err, out.String())
		}
		step, err := replayNext(ctx, sample(t, "mysql-pool"), strings.Split(after, ","), nil)
		if err != nil || !reflect.DeepEqual(view.Current, step.Observations) || !reflect.DeepEqual(view.Allowed, step.Allowed) {
			t.Fatal("检索改变了当轮证据或工具", view, step)
		}
		return view
	}
	for _, tc := range []struct{ after, first, second, check string }{
		{"api,logs", "pending", "pending", "not_allowed"},
		{"api,logs,db", "matched", "pending", "available"},
		{"api,logs,db,sql", "matched", "not_observed", "available"},
		{"api,logs,db,mysql", "matched", "pending", "already_read"},
	} {
		hits := get(tc.after, "-query", "wait").Hits
		if len(hits) != 2 || hits[0].ID != "incident-007" || hits[1].ID != "incident-008" ||
			math.Abs(hits[0].Score-0.99503719) > 1e-7 || math.Abs(hits[1].Score-0.77395730) > 1e-7 ||
			hits[0].Evidence != tc.first || hits[1].Evidence != tc.second || hits[0].CheckState != tc.check {
			t.Fatal(tc, hits)
		}
	}
	if hits := get("api,logs", "-query", "timeout").Hits; len(hits) != 0 {
		t.Fatal(hits)
	}
	if hits := get("api,logs", "-query", "timeout", "-min-score", "0.7").Hits; len(hits) != 2 || hits[0].ID != "incident-007" || hits[1].ID != "incident-009" || hits[0].Score != hits[1].Score {
		t.Fatal(hits)
	}
	if hits := get("api,logs", "-query", "upstream", "-min-score", "1").Hits; len(hits) != 1 || hits[0].Evidence != "not_observed" || hits[0].Score != 1 {
		t.Fatal(hits)
	}
	if hits := get("api,logs", "-query", "wait", "-top", "1").Hits; len(hits) != 1 || hits[0].ID != "incident-007" {
		t.Fatal(hits)
	}
	if hits := get("api,logs", "-query", "wait", "-env", "test").Hits; len(hits) != 0 {
		t.Fatal(hits)
	}
}

func TestVectorScope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cases.db")
	s := sample(t, "mysql-pool")
	for _, id := range []string{"other-service", "other-entry", "future", "expired", "unmapped", "valid"} {
		r := reviewFixture(t)
		r.ID = id
		switch id {
		case "other-service":
			r.Service = "other"
		case "other-entry":
			r.Entry = "mq"
		case "future":
			r.ReviewedAt = s.Start
		case "expired":
			r.ValidUntil = s.Start
		case "unmapped":
			r.Symptoms = map[string]map[string]int{"logs": {"pool_timeouts": 0, "upstream_errors": 0, "consumer_errors": 1}}
		}
		if err := saveFixture(t, path, r); err != nil {
			t.Fatal(id, err)
		}
	}
	view, err := builtins.search(path, "lab", s, replayStep{}, searchOptions{query: "wait", top: 3})
	if err != nil || len(view.Hits) != 1 || view.Hits[0].ID != "valid" {
		t.Fatal(err, view)
	}
	signals := map[string][]string{"db": {"连接池等待"}, "logs": {"等待连接超时"}}
	h := History{{Tool: "db", Missing: true}}
	if evidenceState(signals, h) != "pending" || evidenceState(signals, append(h, Observation{Tool: "logs"})) != "not_observed" {
		t.Fatal("缺失和未观察到必须区分")
	}
}

func TestVectorFlags(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cases.db")
	if err := saveFixture(t, path, reviewFixture(t)); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"-query", "unknown"}, {"-query", "wait", "-min-score", "NaN"}, {"-query", "wait", "-min-score", "-0.1"}, {"-query", "wait", "-min-score", "1.1"}, {"-query", "wait", "-top", "0"}, {"-query", "wait", "-top", "4"}, {"-query", "wait", "-model", "x"}} {
		if Run(context.Background(), append([]string{"memory", "search", "-db", path, "-env", "lab", "-case", "mysql-pool", "-after", "api,logs"}, args...), io.Discard) == nil {
			t.Fatal(args)
		}
	}
}
