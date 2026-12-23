package main

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"testing"
)

func TestBudgetCLI(t *testing.T) {
	for _, tc := range []struct {
		limit int
		level string
		used  int
	}{
		{1000, "full", 957}, {957, "full", 957}, {956, "brief_tools", 565},
		{600, "brief_tools", 565}, {565, "brief_tools", 565}, {564, "summary", 547},
		{550, "summary", 547}, {547, "summary", 547}, {546, "", 0},
	} {
		var out bytes.Buffer
		err := cli(context.Background(), []string{"-case", "mysql-pool", "-after", "api,logs,host,db", "-context", "-budget-bytes", strconv.Itoa(tc.limit)}, &out)
		if tc.used == 0 {
			if err == nil || out.Len() != 0 {
				t.Fatal("超限时不能输出残缺上下文", err, out.String())
			}
			continue
		}
		var got budgetResult
		if err != nil || json.Unmarshal(out.Bytes(), &got) != nil || got.Original != 957 || got.Limit != tc.limit || got.Level != tc.level || got.Used != tc.used || got.Used != len(got.Context) || got.Used > tc.limit {
			t.Fatal(tc, err, out.String())
		}
		var v struct {
			H     []previewObservation `json:"observations"`
			Tools []toolDefinition     `json:"available_tools"`
		}
		if err := json.Unmarshal(got.Context, &v); err != nil {
			t.Fatal(err)
		}
		if len(v.H) != 4 || v.H[0].Values["previous_p95_ms"] != 120 || v.H[1].Values["pool_timeouts"] != 86 || !slices.Contains(v.H[1].Signals, "等待连接超时") || v.H[3].Values["wait_ms"] != 1450 || len(v.Tools) != 2 || v.Tools[0].Name != "sql" || v.Tools[1].Name != "mysql" {
			t.Fatal("关键证据或候选丢失", v)
		}
		for _, tool := range v.Tools {
			if tool.Description == "" || (len(tool.Returns) > 0) != (got.Level == "full") {
				t.Fatal(tool)
			}
		}
		if got.Level == "summary" {
			if v.H[2].Tool != "host" || v.H[2].Summary != "no_signal" || v.H[2].Values != nil {
				t.Fatal(v.H[2])
			}
		} else if v.H[2].Values["cpu_pct"] != 32 {
			t.Fatal(v.H[2])
		}
	}
}

// 对每个合法前缀寻找能容纳视图的最小预算，检查所有必须保留的记录。
func TestBudgetEvidence(t *testing.T) {
	for _, tc := range []struct{ name, prefix string }{
		{"missing", "api,logs,host,db"}, {"mysql-lock", "api,logs,host,db"},
		{"linux-disk", "api,host,linux,logs,db,sql"}, {"mysql-pool", "api,logs,host,db"},
		{"quiet", "api"},
	} {
		view := previewCase(t, tc.name, tc.prefix)
		before, _ := json.Marshal(view)
		lo, hi := 1, len(before)
		for lo < hi {
			mid := (lo + hi) / 2
			if _, err := fitContext(view, mid); err != nil {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		got, err := fitContext(view, lo)
		if err != nil || got.Used != lo {
			t.Fatal(tc, lo, got, err)
		}
		var payload struct {
			History []previewObservation `json:"observations"`
		}
		if json.Unmarshal(got.Context, &payload) != nil || len(payload.History) != len(view.Observations) {
			t.Fatal(string(got.Context))
		}
		for i, o := range view.Observations {
			actual := payload.History[i]
			if actual.Tool != o.Tool {
				t.Fatal(i, actual)
			}
			if i == 0 || i == len(view.Observations)-1 || o.Missing || len(o.Signals) > 0 || o.Tool == "logs" {
				want, _ := json.Marshal(o)
				kept, _ := json.Marshal(actual)
				if !bytes.Equal(want, kept) {
					t.Fatal(tc, i, string(want), string(kept))
				}
			}
		}
		after, _ := json.Marshal(view)
		if !bytes.Equal(before, after) {
			t.Fatal("压缩修改了原始上下文")
		}
	}
}

func TestBudgetScope(t *testing.T) {
	for _, args := range [][]string{
		{"-after", "api", "-budget-bytes", "1000"},
		{"-after", "api", "-context", "-budget-bytes", "0"},
		{"-after", "api", "-context", "-budget-bytes", "-1"},
		{"-after", "api", "-context", "-budget-bytes", "500", "-model", "demo"},
		{"-after", "api", "-context", "-budget-bytes", "500", "-prompt", "A"},
		{"-serve", "-budget-bytes", "500"},
	} {
		var out bytes.Buffer
		if err := cli(context.Background(), args, &out); err == nil || out.Len() != 0 {
			t.Fatal(args, out.String())
		}
	}
}
