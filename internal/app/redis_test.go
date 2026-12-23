package app

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestRedisSignals(t *testing.T) {
	for _, tc := range []struct {
		name        string
		memory, hit int
		want        []string
	}{
		{"命中率等于边界", 89, 80, nil},
		{"仅内存", 90, 81, []string{"Redis 内存使用率高"}},
		{"仅命中率", 89, 79, []string{"Redis 缓存命中率低"}},
		{"同时触发", 95, 60, []string{"Redis 内存使用率高", "Redis 缓存命中率低"}},
		{"有效零命中率", 0, 0, []string{"Redis 缓存命中率低"}},
		{"百分比上限", 100, 100, []string{"Redis 内存使用率高"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := sample(t, "redis")
			v := s.Signals["redis"]
			v["memory_pct"], v["hit_rate_pct"] = tc.memory, tc.hit
			o, err := s.read("redis")
			if err != nil || o.Missing || !slices.Equal(o.Signals, tc.want) {
				t.Fatalf("o=%+v err=%v", o, err)
			}
			r := report(s, History{o})
			if len(tc.want) == 0 {
				if len(r.Findings) != 0 {
					t.Fatal(r.Findings)
				}
				return
			}
			if len(r.Findings) != 1 || !slices.Equal(r.Findings[0].Sources, []string{"redis"}) || r.Findings[0].Verify == "" {
				t.Fatal(r.Findings)
			}
			t.Log(o.text(), r.Findings[0].Verify)
		})
	}
}

func TestRedisInput(t *testing.T) {
	for _, tc := range []struct {
		key   string
		value int
		omit  bool
	}{
		{"memory_pct", 101, false}, {"hit_rate_pct", 101, false}, {"connected_clients", -1, false},
		{"hit_rate_pct", 0, true}, {"other", 1, false},
	} {
		s := sample(t, "redis")
		v := s.Signals["redis"]
		if tc.omit {
			delete(v, tc.key)
		} else {
			v[tc.key] = tc.value
		}
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = load(bytes.NewReader(b)); err == nil || !strings.Contains(err.Error(), "redis") {
			t.Fatalf("%v → %v", v, err)
		}
	}
}

func TestRedisCLI(t *testing.T) {
	query := func(args ...string) Report {
		t.Helper()
		var out bytes.Buffer
		if err := Run(context.Background(), append(args, "-json"), &out); err != nil {
			t.Fatal(err)
		}
		var r Report
		if err := json.Unmarshal(out.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	full := query("-case", "redis")
	var route []string
	for _, o := range full.Evidence {
		route = append(route, o.Tool)
	}
	if strings.Join(route, " ") != "api host logs db sql redis" || len(full.Missing) != 0 || len(full.Findings) != 1 ||
		!slices.Equal(full.Findings[0].Sources, []string{"redis"}) || !strings.Contains(full.Findings[0].Verify, "未命中") ||
		!strings.Contains(full.Findings[0].Verify, "淘汰") {
		t.Fatal(full.String())
	}
	single := query("-file", exampleDir+"redis.json", "-tool", "redis")
	if len(single.Evidence) != 1 || len(single.Findings) != 0 || len(single.Evidence[0].Signals) != 2 ||
		!strings.Contains(single.String(), "95%") || !strings.Contains(single.String(), "60%") || !strings.Contains(single.String(), "500 个") {
		t.Fatal(single.String())
	}
	missing := query("-case", "slow", "-tool", "redis")
	if len(missing.Evidence) != 1 || !missing.Evidence[0].Missing || len(missing.Evidence[0].Signals) != 0 ||
		!slices.Equal(missing.Missing, []string{"redis"}) || len(missing.Findings) != 0 {
		t.Fatal(missing.String())
	}
}

// 只改变入口信号，Redis 数值始终异常。规则路径不能提前根据这些数值做决定。
func TestRedisRouting(t *testing.T) {
	s := sample(t, "redis")
	s.Signals["api"]["p95_ms"] = 130
	h, err := run(context.Background(), s.plan(), s.read, nil)
	if err != nil || len(h) != 1 || h[0].Tool != "api" {
		t.Fatal(h, err)
	}

	s.Signals["api"]["errors_5xx"] = 200
	h, err = run(context.Background(), s.plan(), s.read, nil)
	if err != nil || len(h) != 3 || h.get("redis").Tool != "" {
		t.Fatal(h, err)
	}

	// 5xx 异常完成基本排查后，模拟规划器选择补查一次 redis。
	choose := func(_ context.Context, prior History, options []string) (string, error) {
		if !slices.Contains(options, "finish") {
			return options[0], nil
		}
		if prior.get("redis").Tool == "" {
			return "redis", nil
		}
		if slices.Contains(options, "redis") {
			t.Fatal("已读的 redis 不应重复进入候选")
		}
		return "finish", nil
	}
	h, err = run(context.Background(), s.plan(), s.read, choose)
	if err != nil || len(h) != 4 || h[3].Tool != "redis" || h[3].Missing {
		t.Fatal(h, err)
	}

	delete(s.Signals, "redis")
	h, err = run(context.Background(), s.plan(), s.read, choose)
	if err == nil || !strings.Contains(err.Error(), "候选范围外") || len(h) != 3 {
		t.Fatalf("应在读取缺失的可选工具前拒绝越界选择，h=%v err=%v", h, err)
	}
}
