package main

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestMySQLReplay(t *testing.T) {
	for _, tc := range []struct {
		scene string
		want  []string
		check string
	}{
		{"mysql-pool", []string{"db"}, "连接占用"},
		{"mysql-lock", []string{"sql", "mysql"}, "阻塞"},
	} {
		t.Run(tc.scene, func(t *testing.T) {
			var raw, plain bytes.Buffer
			if err := cli(context.Background(), []string{"-case", tc.scene, "-json"}, &raw); err != nil {
				t.Fatal(err)
			}
			if err := cli(context.Background(), []string{"-case", tc.scene}, &plain); err != nil {
				t.Fatal(err)
			}
			var r Report
			if err := json.Unmarshal(raw.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
			var route, refs []string
			for _, o := range r.Evidence {
				route = append(route, o.Tool)
			}
			for _, f := range r.Findings {
				refs = append(refs, strings.Join(f.Sources, "+"))
			}
			if strings.Join(route, " ") != "api host logs db sql mysql" || !slices.Equal(refs, tc.want) ||
				len(r.Missing) > 0 || r.String() != plain.String() || !strings.Contains(plain.String(), tc.check) ||
				r.Status != "发现排查线索，根因尚未确认" {
				t.Fatal(plain.String())
			}
			t.Log(plain.String())
		})
	}
}

func TestMySQLSignals(t *testing.T) {
	for _, tc := range []struct {
		age, waiters, wait int
		want               []string
	}{
		{0, 0, 0, nil},
		{59999, 1, 999, nil},
		{60000, 0, 0, []string{"发现长事务"}},
		{1500, 1, 1000, []string{"锁等待时间较长"}},
		{60000, 3, 1000, []string{"发现长事务", "锁等待时间较长"}},
	} {
		s := sample(t, "mysql-lock")
		v := s.Signals["mysql"]
		v["oldest_trx_ms"], v["lock_waiters"], v["max_lock_wait_ms"] = tc.age, tc.waiters, tc.wait
		o, err := s.read("mysql")
		if err != nil || o.Missing || !slices.Equal(o.Signals, tc.want) {
			t.Fatal(o, err)
		}
		r := report(s, History{o})
		if len(tc.want) == 0 {
			if len(r.Findings) != 0 {
				t.Fatal(r.Findings)
			}
			continue
		}
		if len(r.Findings) != 1 || !slices.Equal(r.Findings[0].Sources, []string{"mysql"}) ||
			strings.Contains(r.Findings[0].Verify, "阻塞") != (tc.wait >= 1000) {
			t.Fatal(r.Findings)
		}
	}
}

func TestMySQLInput(t *testing.T) {
	for _, tc := range []struct {
		key string
		n   int
	}{
		{"oldest_trx_ms", 2199}, {"lock_waiters", 0}, {"lock_waiters", -1}, {"extra", 1}, {"", 0},
	} {
		s := sample(t, "mysql-lock")
		if tc.key == "" {
			delete(s.Signals["mysql"], "max_lock_wait_ms")
		} else {
			s.Signals["mysql"][tc.key] = tc.n
		}
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = load(bytes.NewReader(b)); err == nil || !strings.Contains(err.Error(), "mysql") {
			t.Fatalf("%v → %v", tc, err)
		}
	}
}

func TestMySQLSingle(t *testing.T) {
	for _, scene := range []string{"mysql-lock", "slow"} {
		var out bytes.Buffer
		if err := cli(context.Background(), []string{"-file", "examples/" + scene + ".json", "-tool", "mysql", "-json"}, &out); err != nil {
			t.Fatal(err)
		}
		var r Report
		if err := json.Unmarshal(out.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		if len(r.Evidence) != 1 || r.Evidence[0].Tool != "mysql" || len(r.Findings) != 0 || r.Status != "仅查询单项指标" {
			t.Fatal(r.String())
		}
		if scene == "slow" {
			if !r.Evidence[0].Missing || !slices.Equal(r.Missing, []string{"mysql"}) || len(r.Evidence[0].Signals) != 0 {
				t.Fatal(r.String())
			}
		} else if len(r.Evidence[0].Signals) != 2 || r.Evidence[0].Values["max_lock_wait_ms"] != 2200 {
			t.Fatal(r.String())
		}
	}
}

// 固定同一个异常入口，区分“候选已开放”“单项未采到”和“整组不适用”。
func TestMySQLRouting(t *testing.T) {
	s := sample(t, "mysql-lock")
	s.Signals["sql"]["count"] = 3
	api, _ := s.read("api")
	db, _ := s.read("db")
	before := History{api}
	after := History{api, db}
	if slices.Contains(before.candidates(s.plan()), "mysql") || !slices.Contains(after.candidates(s.plan()), "mysql") {
		t.Fatal("应在读取数据库相关观察后开放 mysql")
	}
	h, err := run(context.Background(), s.plan(), s.read, nil)
	if err != nil || !h.has("mysql", "锁等待时间较长") || len(report(s, h).Findings) != 1 {
		t.Fatal(h, err)
	}
	s.Signals["api"]["p95_ms"] = 150
	h, err = run(context.Background(), s.plan(), s.read, nil)
	if err != nil || len(h) != 1 {
		t.Fatal(h, err)
	}

	// 5xx 告警可由规划器在常规排查后补查 mysql。缺少可选组时拒绝越界选择。
	s.Signals["api"]["errors_5xx"] = 200
	choose := func(_ context.Context, h History, options []string) (string, error) {
		if !slices.Contains(options, "finish") {
			return options[0], nil
		}
		if h.get("mysql").Tool == "" {
			return "mysql", nil
		}
		if slices.Contains(options, "mysql") {
			t.Fatal("重复开放 mysql")
		}
		return "finish", nil
	}
	h, err = run(context.Background(), s.plan(), s.read, choose)
	if err != nil || len(h) != 4 || h[3].Tool != "mysql" {
		t.Fatal(h, err)
	}
	delete(s.Signals, "mysql")
	h, err = run(context.Background(), s.plan(), s.read, choose)
	if err == nil || !strings.Contains(err.Error(), "候选范围外") || len(h) != 3 {
		t.Fatal(h, err)
	}
}

func TestMySQLAndRedis(t *testing.T) {
	s := sample(t, "mysql-lock")
	s.Signals["redis"] = sample(t, "redis").Signals["redis"]
	all := func(_ context.Context, _ History, options []string) (string, error) {
		return options[len(options)-1], nil
	}
	h, err := run(context.Background(), s.plan(), s.read, all)
	if err != nil || len(h) != 9 || h.get("linux").Tool != "" {
		t.Fatal(h, err)
	}
	for _, tool := range s.plan().tools() {
		if h.get(tool).Tool == "" {
			t.Fatalf("缺少 %s", tool)
		}
	}
}

func TestMySQLPool(t *testing.T) {
	for _, tc := range []struct {
		inUse, wait    int
		full, pressure bool
	}{
		{89, 100, false, false}, {90, 100, false, true}, {100, 99, true, false}, {100, 100, true, true},
	} {
		s := sample(t, "mysql-pool")
		v := s.Signals["db"]
		v["in_use"], v["wait_ms"] = tc.inUse, tc.wait
		db, err := s.read("db")
		h := History{db}
		if err != nil || h.has("db", "采样时连接池已满") != tc.full || h.has("db", "连接池等待") != tc.pressure ||
			(len(report(s, h).Findings) > 0) != tc.pressure {
			t.Fatal(tc, db, err)
		}
	}
}
