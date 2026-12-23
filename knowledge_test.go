package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestKnowledgeCLI(t *testing.T) {
	for _, tc := range []struct {
		profile, query, id, version string
		count, first, frequency     int
	}{
		{"prod", "连接池", "orders-guide", "v2", 2, 1, 3},
		{"test", "连接池", "lab-guide", "v2", 1, 1, 4},
		{"payments", "连接池", "payments-guide", "v2", 1, 1, 4},
		{"earlier", "连接池", "orders-guide", "v1", 1, 1, 4},
		{"prod", "MySQL", "orders-guide", "v2", 1, 2, 1},
		{"guest", "连接池", "", "", 0, 0, 0},
		{"prod", "数据库专用", "", "", 0, 0, 0},
	} {
		var out bytes.Buffer
		if err := cli(context.Background(), []string{"knowledge", "-case", tc.profile, "-find", tc.query}, &out); err != nil {
			t.Fatal(err)
		}
		var result knowledgeResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Hits == nil || len(result.Hits) != tc.count {
			t.Fatal(tc, err, out.String())
		}
		for i, h := range result.Hits {
			if h.Document != tc.id || h.Version != tc.version || h.Occurrences != tc.frequency || h.Number != tc.first+i {
				t.Fatal(tc, h)
			}
			if h.Document == "orders-guide" && h.Version == "v2" && h.Number == 2 && !slices.Equal(h.Lines, []int{1, 2, 4, 5}) {
				t.Fatal(h)
			}
		}
		for _, hidden := range []string{"dba-guide", "retired-guide", "other-guide", "oncall", "read_group", "groups"} {
			if strings.Contains(out.String(), hidden) {
				t.Fatal("结果泄露过滤信息", hidden)
			}
		}
	}
}

func TestKnowledgeBeforeRanking(t *testing.T) {
	scope, _ := demoKnowledgeScope("prod")
	books := demoRunbooks()
	var allowed, blocked int
	for _, b := range books {
		if b.meta.visible(scope) {
			allowed++
			continue
		}
		if strings.Count(b.body, "连接池") != 4 {
			t.Fatal(b.meta.ID)
		}
		blocked++
	}
	if allowed != 1 || blocked != 7 {
		t.Fatal(allowed, blocked)
	}
	// 若先解析再过滤，这份无权读取的无效正文会使合法查询也失败。
	books = append(books, runbook{meta: runbookMeta{ID: "private"}, body: "无法分块"})
	for i := 0; i < 2; i++ {
		v, err := lookupRunbooks(context.Background(), books, scope, "连接池", 1)
		if err != nil || len(v.Hits) != 1 || v.Hits[0].Number != 1 || v.Hits[0].Occurrences != 3 {
			t.Fatal(v, err)
		}
		slices.Reverse(books)
	}
}

func TestKnowledgeTime(t *testing.T) {
	scope, _ := demoKnowledgeScope("prod")
	for _, tc := range []struct {
		at      time.Time
		version string
	}{
		{lessonTime(8).Add(-time.Nanosecond), "v1"},
		{lessonTime(8).UTC(), "v2"},
		{lessonTime(15).Add(-time.Nanosecond), "v2"},
		{lessonTime(15), "v3"},
		{lessonTime(22), ""},
		{time.Time{}, ""},
	} {
		scope.AsOf = tc.at
		result, err := lookupRunbooks(context.Background(), demoRunbooks(), scope, "连接池", 10)
		if err != nil || (tc.version == "") != (len(result.Hits) == 0) {
			t.Fatal(tc, err, result)
		}
		for _, h := range result.Hits {
			if h.Version != tc.version || h.Document != "orders-guide" {
				t.Fatal(tc, h)
			}
		}
	}
}

func TestKnowledgeScope(t *testing.T) {
	scope, _ := demoKnowledgeScope("prod")
	m := runbookMeta{ID: "guide", Version: "v1", Tenant: "shop", Environment: "prod", Service: "orders-api",
		Status: "published", ReadGroup: "oncall", From: lessonTime(1), Until: lessonTime(15)}
	if !m.visible(scope) {
		t.Fatal(m)
	}
	for _, change := range []func(*runbookMeta){
		func(x *runbookMeta) { x.ID = "" }, func(x *runbookMeta) { x.Version = "" },
		func(x *runbookMeta) { x.Tenant = "" }, func(x *runbookMeta) { x.Environment = "" },
		func(x *runbookMeta) { x.Service = "" }, func(x *runbookMeta) { x.Status = "draft" },
		func(x *runbookMeta) { x.ReadGroup = "" }, func(x *runbookMeta) { x.From = time.Time{} },
		func(x *runbookMeta) { x.Until = time.Time{} }, func(x *runbookMeta) { x.Until = x.From },
	} {
		copyMeta := m
		change(&copyMeta)
		if copyMeta.visible(scope) {
			t.Fatal(copyMeta)
		}
	}
	scope.AsOf = lessonTime(7)
	scope.groups = nil
	if m.visible(scope) {
		t.Fatal("回放不能恢复已失去的权限")
	}
}

func TestKnowledgeFlags(t *testing.T) {
	for _, args := range [][]string{{"-case", "unknown"}, {"-top", "0"}, {"-top", "11"}, {"-find", " "}, {"-group", "dba"}, {"-tenant", "other"}, {"-model", "x"}, {"extra"}} {
		if err := cli(context.Background(), append([]string{"knowledge"}, args...), io.Discard); err == nil {
			t.Fatal(args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := cli(ctx, []string{"knowledge"}, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
