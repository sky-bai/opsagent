package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"slices"
	"strings"
	"testing"
)

func runHybrid(t *testing.T, args ...string) []hybridHit {
	t.Helper()
	var out bytes.Buffer
	if err := cli(context.Background(), append([]string{"hybrid"}, args...), &out); err != nil {
		t.Fatal(err)
	}
	var r hybridResult
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Hits == nil || strings.Contains(out.String(), "private-guide") {
		t.Fatal(err, out.String())
	}
	return r.Hits
}

func TestHybridRanks(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want []int
	}{
		{"exact", []int{1, 2}}, {"semantic", []int{3, 2}}, {"hybrid", []int{2, 1, 3}},
	} {
		h := runHybrid(t, "-mode", tc.mode)
		var got []int
		for _, item := range h {
			got = append(got, item.Number)
		}
		if !slices.Equal(got, tc.want) {
			t.Fatal(tc, h)
		}
	}
	hits := runHybrid(t, "-top", "1")
	if len(hits) != 1 {
		t.Fatal(hits)
	}
	h := hits[0]
	if h.Number != 2 || h.ExactRank != 2 || h.SemanticRank != 2 || !slices.Equal(h.Terms, []string{"1205"}) ||
		math.Abs(h.RRF-2.0/62) > 1e-12 || math.Abs(h.Cosine-1/math.Sqrt(2)) > 1e-12 ||
		!slices.Equal(h.Lines, []int{6, 7, 8, 9}) {
		t.Fatal(h)
	}
	hits = runHybrid(t)
	if hits[1].RRF != hits[2].RRF || hits[1].RRF != 1.0/61 || hits[1].SemanticRank != 0 || hits[2].ExactRank != 0 {
		t.Fatal(hits)
	}
}

func TestHybridQueries(t *testing.T) {
	for _, tc := range []struct {
		query   string
		numbers []int
	}{
		{"1205", []int{1, 2}}, {"1205 1205 hy000", []int{1, 2}}, {"订单更新一直等锁", []int{3, 2}},
		{"Error 1205 (HY000): Lock wait timeout exceeded", []int{2, 1, 3}},
		{"消息堆积", []int{4}}, {"11205", nil}, {"ERR_1205", nil}, {"未知", nil},
	} {
		var got []int
		for _, h := range runHybrid(t, "-query", tc.query) {
			got = append(got, h.Number)
		}
		if !slices.Equal(got, tc.numbers) {
			t.Fatal(tc, got)
		}
	}
	if len(runHybrid(t, "-query", "1205", "-mode", "semantic")) != 0 || len(runHybrid(t, "-query", "订单更新一直等锁", "-mode", "exact")) != 0 {
		t.Fatal("单通道未隔离")
	}
	if tokens := codeTerms("Error 1205 (hy000) HY000 11205 ERR_1205"); !slices.Equal(tokens, []string{"1205", "HY000", "11205", "ERR_1205"}) {
		t.Fatal(tokens)
	}
}

func TestHybridScope(t *testing.T) {
	for _, profile := range []string{"guest", "test", "payments", "earlier"} {
		for _, mode := range []string{"hybrid", "exact", "semantic"} {
			if hits := runHybrid(t, "-case", profile, "-mode", mode); len(hits) != 0 {
				t.Fatal(profile, mode, hits)
			}
		}
	}
	scope, _ := demoKnowledgeScope("prod")
	books := hybridBooks()
	books[0].body = "不可见的错误格式"
	extra := books[1]
	extra.meta.ID = "another"
	books = append(books, extra)
	query := "1205 等锁"
	var first []byte
	for i := 0; i < 2; i++ {
		result, err := hybridSearch(context.Background(), books, scope, query, "hybrid", 10)
		if err != nil || len(result.Hits) != 6 {
			t.Fatal(result, err)
		}
		raw, _ := json.Marshal(result)
		if i == 1 && !bytes.Equal(first, raw) {
			t.Fatal("顺序不稳定")
		}
		first = raw
		slices.Reverse(books)
	}
}

func TestHybridFlags(t *testing.T) {
	for _, args := range [][]string{{"-mode", "bad"}, {"-case", "bad"}, {"-top", "0"}, {"-top", "11"}, {"-query", " "}, {"-query", strings.Repeat("a", 1025)}, {"-group", "dba"}, {"-model", "x"}, {"extra"}} {
		if err := cli(context.Background(), append([]string{"hybrid"}, args...), io.Discard); err == nil {
			t.Fatal(args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := cli(ctx, []string{"hybrid"}, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
