package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// 第 11 个工具只存在于测试里。与 linux 的设备耗时不同，这里读的是空间占用。
type diskSpaceTool struct{}

func (diskSpaceTool) Spec() ToolSpec {
	return ToolSpec{
		Name: "diskspace", Description: "磁盘空间", Optional: true,
		Fields:   []metric{{"used_pct", "空间使用率", "%", 100}},
		Priority: func(p Plan, h History) int { return when(30, h.get("host").Tool != "" && entryAlert(p, h)) },
		Verify:   "核对服务挂载点、剩余空间和写入失败记录。",
	}
}

func (diskSpaceTool) Execute(v map[string]int) []string {
	if v["used_pct"] >= 90 {
		return []string{"磁盘空间紧张"}
	}
	return nil
}

func TestRegistryExtension(t *testing.T) {
	reg, err := NewRegistry(append(builtinTools(), diskSpaceTool{})...)
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.names()) != 11 || len(builtins.names()) != 10 {
		t.Fatal("注册表应相互独立")
	}
	call := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := reg.cli(context.Background(), args, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if !strings.Contains(call("-tools"), "diskspace\t磁盘空间") || !strings.Contains(call("-case", "slow", "-tool", "diskspace"), "缺少数据") {
		t.Fatal("发现或单查失败")
	}
	s, err := reg.example("slow")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.plan().tools(), "diskspace") {
		t.Fatal("没有数据的可选工具参与了自动排查")
	}
	file := filepath.Join(t.TempDir(), "disk.json")
	for _, pct := range []int{89, 90, 101} {
		s.Signals["diskspace"] = map[string]int{"used_pct": pct}
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := load(bytes.NewReader(raw)); err == nil {
			t.Fatal("默认目录不应接受临时工具")
		}
		if pct > 100 {
			if _, err := reg.load(bytes.NewReader(raw)); err == nil {
				t.Fatal("拒绝超过 100% 的使用率")
			}
			continue
		}
		if err := os.WriteFile(file, raw, 0600); err != nil {
			t.Fatal(err)
		}
		text := call("-file", file)
		if !strings.Contains(text, "4. [diskspace] 空间使用率") || strings.Contains(text, "核对服务挂载点") != (pct >= 90) {
			t.Fatal(text)
		}
		if pct == 90 {
			t.Log(text)
		}
	}
	options := History{{Tool: "api", Signals: []string{"延迟升高"}}, {Tool: "host"}}.candidates(s.plan())
	prompt, err := reg.describe(options)
	if err != nil || !slices.Equal(options, []string{"logs", "diskspace", "db", "sql"}) || !strings.Contains(prompt, "diskspace 磁盘空间") {
		t.Fatal(prompt, err)
	}
	t.Log("同优先级保持注册顺序", prompt)
}

func TestRegistryRoute(t *testing.T) {
	s := sample(t, "linux-disk")
	plan := s.plan()
	t.Log("注册", builtins.names(), "本次可查", plan.tools())
	var history History
	for _, want := range []string{"api", "host logs db sql network", "linux logs db sql network"} {
		opts := history.candidates(plan)
		if strings.Join(opts, " ") != want {
			t.Fatalf("候选 %v，预期 %s", opts, want)
		}
		o, err := s.read(opts[0])
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("候选 %v → 读取 %s → %v", opts, o.Tool, o.Signals)
		history = append(history, o)
	}
	h, err := run(context.Background(), plan, s.read, func(_ context.Context, _ History, opts []string) (string, error) {
		opts[0] = "linux" // 即使本地替身改动了收到的切片，也不能改写 run 的白名单。
		return "linux", nil
	})
	if err == nil || len(h) != 1 {
		t.Fatal("提前执行了 linux", h, err)
	}
	t.Log("第二轮提前选择 linux", err, "已读取", len(h), "次")
}

func TestRegistryDefinitions(t *testing.T) {
	var empty *diskSpaceTool
	for _, tools := range [][]Tool{{nil}, {empty}, {redisTool{}, redisTool{}}} {
		if _, err := NewRegistry(tools...); err == nil {
			t.Fatal("应拒绝空工具或重名")
		}
	}
	for _, change := range []func(*ToolSpec){
		func(s *ToolSpec) { s.Name = "finish" },
		func(s *ToolSpec) { s.Name = "bad name" },
		func(s *ToolSpec) { s.Description = " " },
		func(s *ToolSpec) { s.Fields = nil },
		func(s *ToolSpec) { s.Fields = append(s.Fields, s.Fields[0]) },
		func(s *ToolSpec) { s.Fields[0].max = -1 },
	} {
		spec := diskSpaceTool{}.Spec()
		change(&spec)
		if _, err := NewRegistry(metricTool{spec: spec}); err == nil {
			t.Fatal(spec)
		}
	}
	if _, err := builtins.describe([]string{"unknown"}); err == nil {
		t.Fatal("未知工具不能写入提示")
	}
}

func TestRegistryIsolation(t *testing.T) {
	spec := diskSpaceTool{}.Spec()
	spec.Entry = true
	spec.Validate = func(v map[string]int) error { v["used_pct"] = 1; return nil }
	reg := mustRegistry(metricTool{spec: spec, check: func(v map[string]int, flag func(bool, string)) {
		flag(v["used_pct"] == 95, "原值正确")
		v["used_pct"] = 0
	}})
	spec.Fields[0].key = "changed"
	reg.names()[0] = "changed"
	s, err := reg.load(strings.NewReader(`{"service":"demo","start":"2026-01-08T19:00:00+08:00","entry":"diskspace","minutes":1,"signals":{"diskspace":{"used_pct":95}}}`))
	if err != nil {
		t.Fatal(err)
	}
	h, err := run(context.Background(), s.plan(), s.read, nil)
	if err != nil || !h.has("diskspace", "原值正确") || h[0].Values["used_pct"] != 95 {
		t.Fatal(h, err)
	}
	h[0].Values["used_pct"] = 42
	if s.Signals["diskspace"]["used_pct"] != 95 {
		t.Fatal("快照被改写")
	}
}
