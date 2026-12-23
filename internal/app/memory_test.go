package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const poolReview = exampleDir + "reviews/pool.json"

func reviewFixture(t *testing.T) incidentReview {
	t.Helper()
	data, err := os.ReadFile(poolReview)
	if err != nil {
		t.Fatal(err)
	}
	r, _, err := builtins.parseReview(data)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func saveFixture(t *testing.T, path string, r incidentReview) error {
	t.Helper()
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	_, err = builtins.saveReview(path, bytes.NewReader(raw))
	return err
}

func TestMemoryReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.db")
	for i := 0; i < 2; i++ {
		if err := Run(context.Background(), []string{"memory", "save", "-db", path, "-review", poolReview}, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ env, name, prefix, state string }{
		{"lab", "mysql-pool", "api,logs", ""},
		{"lab", "mysql-pool", "api,logs,db", "available"},
		{"lab", "mysql-pool", "api,logs,db,mysql", "already_read"},
		{"lab", "slow", "api,logs,db", "not_allowed"},
		{"lab", "mysql-lock", "api,logs,db", ""},
		{"lab", "missing", "api,logs,db", ""},
		{"test", "mysql-pool", "api,logs,db", ""},
	} {
		var out bytes.Buffer
		err := Run(context.Background(), []string{"memory", "recall", "-db", path, "-env", tc.env, "-case", tc.name, "-after", tc.prefix}, &out)
		var v memoryView
		if err != nil || json.Unmarshal(out.Bytes(), &v) != nil || v.Leads == nil {
			t.Fatal(err, out.String())
		}
		base, err := replayNext(context.Background(), sample(t, tc.name), strings.Split(tc.prefix, ","), nil)
		got, _ := json.Marshal(v.Current)
		want, _ := json.Marshal(base.Observations)
		if err != nil || !bytes.Equal(got, want) || !slices.Equal(v.Allowed, base.Allowed) {
			t.Fatal("历史复盘污染了本次证据或候选", v)
		}
		if tc.state == "" {
			if len(v.Leads) != 0 {
				t.Fatal(tc, v)
			}
		} else if len(v.Leads) != 1 || v.Leads[0].ID != "incident-007" || v.Leads[0].CheckState != tc.state || len(v.Leads[0].Matched) != 2 {
			t.Fatal(tc, v)
		}
		if tc.state == "already_read" && (v.Current.get("mysql").Values["oldest_trx_ms"] != 800 || v.Current.has("mysql", "发现长事务")) {
			t.Fatal(v)
		}
	}
}

func TestMemoryValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invalid.db")
	for _, change := range []func(*incidentReview){
		func(r *incidentReview) { r.Status = "suspected" },
		func(r *incidentReview) { r.Verification = "  " },
		func(r *incidentReview) { r.Cause = "" },
		func(r *incidentReview) { r.Symptoms = nil },
		func(r *incidentReview) { r.Symptoms["logs"]["pool_timeouts"] = 0 },
		func(r *incidentReview) { r.Symptoms["db"]["in_use"] = 101 },
		func(r *incidentReview) { r.ValidUntil = r.ReviewedAt },
		func(r *incidentReview) { r.CheckTool = "restart" },
	} {
		r := reviewFixture(t)
		change(&r)
		if saveFixture(t, path, r) == nil {
			t.Fatal("错误复盘被接受", r)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("非法复盘不应建库")
	}
	r := reviewFixture(t)
	if err := saveFixture(t, path, r); err != nil {
		t.Fatal(err)
	}
	r.Cause = "改写"
	if saveFixture(t, path, r) == nil {
		t.Fatal("不应静默覆盖旧结论")
	}
}

func TestMemoryScopeAndTime(t *testing.T) {
	s := sample(t, "mysql-pool")
	step, err := replayNext(context.Background(), s, []string{"api", "logs", "db"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "history.db")
	for _, id := range []string{"older", "c", "b", "a", "expired", "future", "same-time", "other-service", "other-entry"} {
		r := reviewFixture(t)
		r.ID = id
		switch id {
		case "older":
			r.ReviewedAt = r.ReviewedAt.Add(-time.Hour)
		case "expired":
			r.ValidUntil = s.Start
		case "future":
			r.ReviewedAt = s.Start.Add(time.Minute)
		case "same-time":
			r.ReviewedAt = s.Start
		case "other-service":
			r.Service = "other"
		case "other-entry":
			r.Entry = "mq"
		}
		if err := saveFixture(t, path, r); err != nil {
			t.Fatal(err)
		}
	}
	hits, err := builtins.recall(path, "lab", s.Service, s.Entry, s.Start, step)
	if err != nil || len(hits) != 3 || hits[0].ID != "a" || hits[1].ID != "b" || hits[2].ID != "c" {
		t.Fatal(hits, err)
	}
	// 单独验证过滤，不让返回数量上限掩盖非目标记录。
	r := reviewFixture(t)
	raw, _ := json.Marshal(r)
	_, signals, err := builtins.parseReview(raw)
	if err != nil {
		t.Fatal(err)
	}
	if r.matches("lab", "other", s.Entry, s.Start, signals, step.Observations) ||
		r.matches("lab", s.Service, "mq", s.Start, signals, step.Observations) ||
		r.matches("lab", s.Service, s.Entry, r.ValidUntil, signals, step.Observations) ||
		r.matches("lab", s.Service, s.Entry, r.ReviewedAt, signals, step.Observations) {
		t.Fatal("环境、入口或时间越界")
	}
}

func TestMemoryIsolation(t *testing.T) {
	db := filepath.Join(t.TempDir(), "tasks.db")
	for _, args := range [][]string{
		{"memory", "recall", "-db", db, "-case", "mysql-pool", "-env", "lab", "-after", "api"},
		{"memory", "recall", "-db", db, "-case", "slow", "-env", "lab", "-after", "api", "-model", "demo"},
		{"memory", "save", "-db", db},
	} {
		if Run(context.Background(), args, io.Discard) == nil {
			t.Fatal(args)
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("查询不应创建数据库")
	}
	st, err := openTaskStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.restore(&alertHandler{now: time.Now}); err != nil {
		t.Fatal(err)
	}
	if err := st.db.Close(); err != nil {
		t.Fatal(err)
	}
	if saveFixture(t, db, reviewFixture(t)) == nil {
		t.Fatal("不应写入已有任务库")
	}
}
