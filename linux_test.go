package main

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestLinuxReplay(t *testing.T) {
	for _, tc := range []struct{ scene, source, check string }{
		{"linux-disk", "linux", "设备"},
		{"linux-net", "network", "重传"},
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
			var route []string
			for _, o := range r.Evidence {
				route = append(route, o.Tool)
			}
			if strings.Join(route, " ") != "api host linux logs db sql network" ||
				r.Evidence.get("host").Values["cpu_pct"] != 20 || r.Evidence.get("api").Values["p95_ms"] != 3000 ||
				len(r.Missing) != 0 || len(r.Findings) != 1 || !slices.Equal(r.Findings[0].Sources, []string{tc.source}) ||
				!strings.Contains(r.Findings[0].Verify, tc.check) || r.String() != plain.String() {
				t.Fatal(plain.String())
			}
			t.Log(plain.String())
		})
	}
}

func TestLinuxSignals(t *testing.T) {
	for _, tc := range []struct {
		title                     string
		load, cpu, mem, io, await int
		want                      []string
	}{
		{"阈值下方", 399, 9, 9, 9, 19, nil},
		{"只有负载高", 400, 1, 2, 3, 4, []string{"1 分钟负载达到或超过逻辑 CPU 数"}},
		{"CPU 和内存压力", 100, 10, 10, 0, 1, []string{"CPU 调度压力升高", "内存压力升高"}},
		{"只有 I/O 压力", 100, 1, 2, 10, 19, []string{"I/O 压力升高"}},
		{"只有设备耗时高", 100, 1, 2, 9, 20, []string{"设备平均 I/O 耗时偏高"}},
		{"两类证据同时出现", 100, 1, 2, 10, 20, []string{"I/O 压力升高", "设备平均 I/O 耗时偏高"}},
	} {
		t.Run(tc.title, func(t *testing.T) {
			s := sample(t, "linux-disk")
			v := s.Signals["linux"]
			v["load1_x100"], v["cpu_some_pct"], v["memory_some_pct"] = tc.load, tc.cpu, tc.mem
			v["io_some_pct"], v["disk_await_ms"] = tc.io, tc.await
			o, err := s.read("linux")
			if err != nil || !slices.Equal(o.Signals, tc.want) {
				t.Fatal(o, err)
			}
			r := report(s, History{o})
			if len(tc.want) == 0 {
				if len(r.Findings) != 0 {
					t.Fatal(r.Findings)
				}
				return
			}
			if len(r.Findings) != 1 || r.Findings[0].Verify == "" ||
				strings.Contains(r.Findings[0].Verify, "慢请求的读写") != (tc.io >= 10 && tc.await >= 20) {
				t.Fatal(r.Findings)
			}
		})
	}
}

func TestLinuxInput(t *testing.T) {
	for _, tc := range []struct {
		key   string
		value int
	}{
		{"cpu_cores", 0}, {"cpu_some_pct", 101}, {"memory_some_pct", 101}, {"io_some_pct", 101}, {"disk_await_ms", -1}, {"load1_x100", -1}, {"extra", 1}, {"", 0},
	} {
		s := sample(t, "linux-disk")
		if tc.key == "" {
			delete(s.Signals["linux"], "cpu_some_pct")
		} else {
			s.Signals["linux"][tc.key] = tc.value
		}
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = load(bytes.NewReader(b)); err == nil || !strings.Contains(err.Error(), "linux") {
			t.Fatalf("%v → %v", tc, err)
		}
	}
}

func TestLinuxSingle(t *testing.T) {
	for _, scene := range []string{"linux-disk", "slow"} {
		var out bytes.Buffer
		if err := cli(context.Background(), []string{"-file", "examples/" + scene + ".json", "-tool", "linux", "-json"}, &out); err != nil {
			t.Fatal(err)
		}
		var r Report
		if err := json.Unmarshal(out.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		if len(r.Evidence) != 1 || r.Evidence[0].Tool != "linux" || len(r.Findings) != 0 || r.Status != "仅查询单项指标" {
			t.Fatal(r.String())
		}
		if scene == "slow" {
			if !r.Evidence[0].Missing || !slices.Equal(r.Missing, []string{"linux"}) || len(r.Evidence[0].Signals) != 0 {
				t.Fatal(r.String())
			}
		} else if !strings.Contains(r.String(), "8.50") || !strings.Contains(r.String(), "85ms") || len(r.Evidence[0].Signals) != 3 {
			t.Fatal(r.String())
		}
	}
}

// 保持接口和主机指标不变，只替换网络组，验证多个方向可以共存，且不重复读。
func TestLinuxCounterfactual(t *testing.T) {
	s := sample(t, "linux-disk")
	s.Signals["network"] = sample(t, "linux-net").Signals["network"]
	s.Signals["logs"]["upstream_errors"] = 1
	h, err := run(context.Background(), s.plan(), s.read, nil)
	if err != nil {
		t.Fatal(err)
	}
	var sources []string
	for _, f := range report(s, h).Findings {
		sources = append(sources, f.Sources...)
	}
	if !slices.Equal(sources, []string{"logs", "linux", "network"}) || len(h) != 7 {
		t.Fatal(h, sources)
	}
	t.Logf("两条触发路径只读取一次 network，保留多条线索 %v", sources)
	s.Signals["api"]["p95_ms"] = 130
	h, err = run(context.Background(), s.plan(), s.read, nil)
	if err != nil || len(h) != 1 || len(report(s, h).Findings) != 0 {
		t.Fatal(h, err)
	}
}

func TestLinuxRouting(t *testing.T) {
	s := sample(t, "linux-disk")
	api, err := s.read("api")
	if err != nil {
		t.Fatal(err)
	}
	host, err := s.read("host")
	if err != nil {
		t.Fatal(err)
	}
	before, after := History{api}, History{api, host}
	if slices.Contains(before.candidates(s.plan()), "linux") || !slices.Contains(after.candidates(s.plan()), "linux") {
		t.Fatal("查询 host 后才开放 linux")
	}
	selectLinux := func(context.Context, History, []string) (string, error) { return "linux", nil }
	h, err := run(context.Background(), s.plan(), s.read, selectLinux)
	if err == nil || len(h) != 1 || !strings.Contains(err.Error(), "候选范围外") {
		t.Fatal(h, err)
	}

	delete(s.Signals, "host")
	h, err = run(context.Background(), s.plan(), s.read, nil)
	r := report(s, h)
	if err != nil || !slices.Equal(r.Missing, []string{"host"}) || len(r.Findings) != 1 || !h.has("linux", "I/O 压力升高") {
		t.Fatal(r, err)
	}
	delete(s.Signals, "linux")
	delete(s.Signals, "network")
	h, err = run(context.Background(), s.plan(), s.read, nil)
	if err != nil || h.get("linux").Tool != "" || h.get("network").Tool != "" {
		t.Fatal(h, err)
	}
}

func TestLinuxAllTools(t *testing.T) {
	s := sample(t, "linux-disk")
	s.Signals["redis"] = sample(t, "redis").Signals["redis"]
	s.Signals["mysql"] = sample(t, "mysql-lock").Signals["mysql"]
	all := func(_ context.Context, _ History, options []string) (string, error) {
		return options[len(options)-1], nil
	}
	h, err := run(context.Background(), s.plan(), s.read, all)
	if err != nil || len(h) != len(builtins.names()) {
		t.Fatal(h, err)
	}
	for _, tool := range builtins.names() {
		if h.get(tool).Tool == "" {
			t.Fatalf("缺少 %s", tool)
		}
	}
}
