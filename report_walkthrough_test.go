package main

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// 实战 04：将观察到的信号直接交给 report，单独看报告规则。
// 这组用例刻意不调 run，避免把工具选择规则和报告规则混在一起。
func TestReportSignals(t *testing.T) {
	s := sample(t, "slow")
	for _, tc := range []struct {
		label         string
		db, sql, logs bool
		want          string
	}{
		{"三种信号同时出现", true, true, true, "db+sql"},
		{"连接池和慢查询", true, true, false, "db+sql"},
		{"仅连接池", true, false, false, "db"},
		{"仅慢查询", false, true, false, "sql"},
		{"仅日志超时", false, false, true, "logs"},
		{"日志超时和慢查询", false, true, true, "logs,sql"},
		{"连接池和日志超时", true, false, true, "db"},
		{"没有数据库线索", false, false, false, ""},
	} {
		t.Run(tc.label, func(t *testing.T) {
			h := History{{Tool: "api", Signals: []string{"延迟升高"}}}
			for _, item := range []struct {
				name, signal string
				on           bool
			}{
				{"logs", "等待连接超时", tc.logs}, {"db", "连接池等待", tc.db}, {"sql", "慢 SQL 增多", tc.sql},
			} {
				o := Observation{Tool: item.name}
				if item.on {
					o.Signals = []string{item.signal}
				}
				h = append(h, o)
			}
			r := report(s, h)
			var refs []string
			for _, f := range r.Findings {
				refs = append(refs, strings.Join(f.Sources, "+"))
				if f.Verify == "" || f.Hypothesis == "" || len(f.Sources) == 0 {
					t.Fatal("发现缺少方向、来源或验证动作")
				}
				t.Logf("[%s] %s → %s", strings.Join(f.Sources, " + "), f.Hypothesis, f.Verify)
			}
			if strings.Join(refs, ",") != tc.want {
				t.Fatalf("实际 %v，预期 %s", refs, tc.want)
			}
			t.Logf("%d 条线索，%s", len(r.Findings), r.Status)
		})
	}
}

// 保留从快照到工具选择再到报告的完整链路，比较状态优先级。
func TestReportPriority(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func(Snapshot)
		status  string
		count   int
		missing []string
	}{
		{"slow", nil, "发现排查线索，根因尚未确认", 1, nil},
		{"slow", func(s Snapshot) { delete(s.Signals, "host") }, "证据不完整，请先补齐同一时间窗的数据", 1, []string{"host"}},
		{"slow", func(s Snapshot) {
			s.Signals["db"]["wait_ms"] = 0
			s.Signals["logs"]["pool_timeouts"] = 0
			s.Signals["sql"]["count"] = 3
		}, "入口指标异常，现有证据无法定位，请补充请求链路", 0, nil},
		{"missing", nil, "证据不完整，请先补齐同一时间窗的数据", 0, []string{"logs", "db", "sql"}},
		{"quiet", nil, "入口指标未触发演示阈值，尚未排查其他环节", 0, nil},
		{"mq", nil, "发现排查线索，根因尚未确认", 2, nil},
	} {
		t.Run(tc.name+"_"+tc.status, func(t *testing.T) {
			s := sample(t, tc.name)
			if tc.change != nil {
				tc.change(s)
			}
			h, err := run(context.Background(), s.plan(), s.read, nil)
			if err != nil {
				t.Fatal(err)
			}
			r := report(s, h)
			t.Logf("已查 %d 项，缺失 %v，线索 %d 条 → %s", len(h), r.Missing, len(r.Findings), r.Status)
			if !slices.Equal(r.Missing, tc.missing) || r.Status != tc.status || len(r.Findings) != tc.count {
				t.Fatal(r.String())
			}
			if len(tc.missing) > 0 && tc.count == 1 && !slices.Equal(r.Findings[0].Sources, []string{"db", "sql"}) {
				t.Fatal(r.Findings)
			}
		})
	}
}

// 对照完整报告和 -tool 单项查询，检查同一结论的两种输出表示。
func TestReportOutput(t *testing.T) {
	for _, tool := range []string{"", "db"} {
		args := []string{"-case", "slow"}
		if tool != "" {
			args = append(args, "-tool", tool)
		}
		var plain, raw bytes.Buffer
		if err := cli(context.Background(), args, &plain); err != nil {
			t.Fatal(err)
		}
		if err := cli(context.Background(), append(args, "-json"), &raw); err != nil {
			t.Fatal(err)
		}
		var r Report
		if err := json.Unmarshal(raw.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		if r.String() != plain.String() {
			t.Fatal("从 JSON 恢复的报告与文本不一致")
		}
		if tool == "db" && (r.Status != "仅查询单项指标" || len(r.Findings) != 0 || !r.Evidence.has("db", "连接池等待") || bytes.Contains(raw.Bytes(), []byte(`"findings"`))) {
			t.Fatal(raw.String())
		}
		if tool == "" && (len(r.Findings) != 1 || !strings.Contains(plain.String(), "[db + sql]")) {
			t.Fatal(plain.String())
		}
		t.Logf("文本回放一致\n%s", plain.String())
	}
}
