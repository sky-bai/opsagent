package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const lockAlert = "订单更新一直等锁，Error 1205 (HY000) "

func runRerank(t *testing.T, query string, extra ...string) rerankResult {
	t.Helper()
	args := []string{"rerank", "-query", query}
	var out bytes.Buffer
	if err := cli(context.Background(), append(args, extra...), &out); err != nil {
		t.Fatal(err)
	}
	var result rerankResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Mode != "offline_rules" ||
		result.Query != query || result.Hits == nil || strings.Contains(out.String(), "private-guide") {
		t.Fatal(err, out.String())
	}
	return result
}

func TestRerankIntent(t *testing.T) {
	for _, tc := range []struct {
		suffix, intent string
		order, points  []int
	}{
		{"是什么意思？", "definition", []int{1, 2, 3}, []int{2, 0, 0}},
		{"先查什么？", "triage", []int{2, 3, 1}, []int{2, 1, 0}},
		{"咋回事？", "unknown", []int{2, 1, 3}, []int{0, 0, 0}},
		{"是什么意思，先查什么？", "unknown", []int{2, 1, 3}, []int{0, 0, 0}},
	} {
		query := lockAlert + tc.suffix
		before := runHybrid(t, "-query", query)
		after := runRerank(t, query, "-top", "3")
		if len(before) != 3 || len(after.Hits) != 3 || after.Intent != tc.intent || after.Candidates != 3 {
			t.Fatal(tc, after)
		}
		for i, h := range after.Hits {
			if before[i].Number != []int{2, 1, 3}[i] || h.Number != tc.order[i] || h.Points != tc.points[i] ||
				h.After != i+1 || h.Before < 1 || h.Before > 3 || h.Reason == "" ||
				!reflect.DeepEqual(before[h.Before-1], h.hybridHit) {
				t.Fatal(tc, h)
			}
		}
	}
}

func TestRerankCutoff(t *testing.T) {
	query := lockAlert + "是什么意思？"
	narrow := runRerank(t, query, "-candidates", "1")
	wide := runRerank(t, query, "-candidates", "3")
	if narrow.Candidates != 1 || len(narrow.Hits) != 1 || narrow.Hits[0].Number != 2 || narrow.Hits[0].Points != 0 ||
		wide.Candidates != 3 || len(wide.Hits) != 1 || wide.Hits[0].Number != 1 || wide.Hits[0].Before != 2 ||
		!slices.Equal(wide.Hits[0].Lines, []int{1, 2, 3, 4}) || !strings.Contains(wide.Hits[0].Text, "1205 表示等待获取锁超时") {
		t.Fatal(narrow, wide)
	}
	short := runRerank(t, "1205 出现后先查什么？")
	if short.Candidates != 2 || short.Hits[0].Number != 2 || short.Hits[0].Before != 2 {
		t.Fatal(short)
	}
}

func TestRerankEvidence(t *testing.T) {
	// 不能凭标题、固定块号或其他编号的定义给分。
	input := hybridResult{Query: "1205 是什么意思？", Hits: []hybridHit{
		{documentChunk: documentChunk{Number: 1, Text: "## 1205 表示超时\n核查：9999 表示其他问题"}, Terms: []string{"1205"}},
		{documentChunk: documentChunk{Number: 8, Text: "核查：1205 表示等待获取锁超时"}, Terms: []string{"1205"}},
	}}
	r, err := rerank(input, 2)
	if err != nil || len(r.Hits) != 2 || r.Hits[0].Number != 8 || r.Hits[1].Points != 0 || input.Hits[0].Number != 1 {
		t.Fatal(err, r)
	}
	h := runRerank(t, "HY000 是什么意思？")
	if len(h.Hits) != 1 || h.Hits[0].Points != 0 {
		t.Fatal(h)
	}
}

func TestRerankScope(t *testing.T) {
	for _, name := range []string{"guest", "test", "payments", "earlier"} {
		r := runRerank(t, lockAlert+"怎么排查？", "-case", name)
		if len(r.Hits) != 0 || r.Candidates != 0 {
			t.Fatal(name, r)
		}
	}
	if len(runRerank(t, "11205 是什么意思？").Hits) != 0 {
		t.Fatal("重排序添加了未召回的片段")
	}
}

func TestRerankFlags(t *testing.T) {
	for _, args := range [][]string{{"-query", " "}, {"-case", "bad"}, {"-top", "0"}, {"-top", "11"}, {"-candidates", "0"}, {"-candidates", "11"}, {"-model", "x"}, {"-group", "dba"}, {"extra"}} {
		if err := cli(context.Background(), append([]string{"rerank"}, args...), io.Discard); err == nil {
			t.Fatal(args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := cli(ctx, []string{"rerank"}, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
