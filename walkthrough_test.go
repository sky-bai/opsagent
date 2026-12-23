package main

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// 用真实 run 返回的历史前缀，重建每次读取前的规则候选。只适用于离线规则路径。
func TestWalkthrough(t *testing.T) {
	for _, tc := range []struct {
		scene string
		want  []string
	}{
		{"slow", []string{"api", "host logs db sql", "logs db sql", "db sql", "sql"}},
		{"errors", []string{"api", "host logs", "logs", "network"}},
		{"missing", []string{"api", "host logs db sql", "logs db sql", "db sql", "sql"}},
		{"quiet", []string{"api"}},
	} {
		t.Run(tc.scene, func(t *testing.T) {
			s := sample(t, tc.scene)
			h, err := run(context.Background(), s.plan(), s.read, nil)
			if err != nil || len(h) != len(tc.want) {
				t.Fatalf("history=%+v err=%v", h, err)
			}
			for i, o := range h {
				options := h[:i].candidates(s.plan())
				t.Logf("第 %d 轮  候选 %v → %s  缺失=%t  信号=%v", i+1, options, o.Tool, o.Missing, o.Signals)
				if strings.Join(options, " ") != tc.want[i] || options[0] != o.Tool {
					t.Fatalf("预期候选 %q，离线模式应读取首项", tc.want[i])
				}
			}
			if next := h.candidates(s.plan()); len(next) != 0 {
				t.Fatalf("离线结束时仍有候选 %v", next)
			}
			t.Logf("候选为空，结束。共读取 %d 次，未配置规划器", len(h))
		})
	}
}

// 用普通函数替代模型，观察 run 在哪些时刻真正询问规划器。
func TestWalkthroughPlanner(t *testing.T) {
	s := sample(t, "slow")
	calls := 0
	choose := func(_ context.Context, h History, options []string) (string, error) {
		calls++
		name := options[len(options)-1]
		if slices.Contains(options, "finish") {
			name = "finish"
		}
		t.Logf("询问 %d  已读 %d 项  候选 %v → %s", calls, len(h), options, name)
		return name, nil
	}
	h, err := run(context.Background(), s.plan(), s.read, choose)
	if err != nil {
		t.Fatal(err)
	}
	var route []string
	for _, o := range h {
		route = append(route, o.Tool)
	}
	t.Logf("读取路径 %v，规划器调用 %d 次", route, calls)
	if calls != 4 || strings.Join(route, " ") != "api sql db logs host" {
		t.Fatal("请对照候选变化检查规划器调用时机和读取顺序")
	}
}
