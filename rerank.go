package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"slices"
	"strings"
)

// 离线教学策略。单一意图才调整顺序，未知或混合问法保留混合检索顺序。
func questionIntent(query string) string {
	contains := func(phrases ...string) bool {
		for _, phrase := range phrases {
			if strings.Contains(query, phrase) {
				return true
			}
		}
		return false
	}
	definition := contains("什么意思", "含义", "如何理解", "代表什么")
	triage := contains("先查", "优先排查", "怎么排查", "如何排查", "先看什么")
	if definition == triage {
		return "unknown"
	}
	if definition {
		return "definition"
	}
	return "triage"
}

type rerankedHit struct {
	hybridHit
	Before int    `json:"original_rank"`
	After  int    `json:"final_rank"`
	Points int    `json:"rule_points"`
	Reason string `json:"reason"`
}

type rerankResult struct {
	Scope      knowledgeScope `json:"scope"`
	Query      string         `json:"query"`
	Mode       string         `json:"mode"`
	Intent     string         `json:"intent"`
	Candidates int            `json:"candidate_count"`
	Hits       []rerankedHit  `json:"hits"`
}

// 只在核查行寻找能回答问题的证据，不靠块号或原始名次指定答案。
func passagePoints(intent string, hit hybridHit) (int, string) {
	if intent == "unknown" {
		return 0, "意图不明确，保留原序"
	}
	best := 0
	reason := "没有命中本课的回答线索"
	for _, line := range strings.Split(hit.Text, "\n") {
		check, ok := strings.CutPrefix(line, "核查：")
		if !ok {
			continue
		}
		if intent == "definition" {
			term, meaning, found := strings.Cut(check, "表示")
			if found && strings.TrimSpace(meaning) != "" && slices.Contains(hit.Terms, strings.ToUpper(strings.TrimSpace(term))) {
				return 2, "核查行直接解释了匹配的标识符"
			}
		}
		if intent == "triage" && (strings.Contains(check, "对齐") || strings.Contains(check, "找出") || strings.Contains(check, "比较")) {
			if len(hit.Terms) > 0 {
				return 2, "有核查动作，且片段命中查询标识符"
			}
			best, reason = 1, "有核查动作，未命中查询标识符"
		}
	}
	return best, reason
}

// 只接收已经过权限过滤并截断的候选，稳定排序让同分项沿用 RRF 顺序。
func rerank(input hybridResult, top int) (rerankResult, error) {
	if top < 1 || top > 10 {
		return rerankResult{}, errors.New("-top 须在 1 到 10 之间")
	}
	result := rerankResult{Scope: input.Scope, Query: input.Query, Mode: "offline_rules", Intent: questionIntent(input.Query), Candidates: len(input.Hits), Hits: []rerankedHit{}}
	for i, hit := range input.Hits {
		points, reason := passagePoints(result.Intent, hit)
		result.Hits = append(result.Hits, rerankedHit{hybridHit: hit, Before: i + 1, Points: points, Reason: reason})
	}
	slices.SortStableFunc(result.Hits, func(a, b rerankedHit) int { return cmp.Compare(b.Points, a.Points) })
	result.Hits = result.Hits[:min(top, len(result.Hits))]
	for i := range result.Hits {
		result.Hits[i].After = i + 1
	}
	return result, nil
}

func rerankCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("rerank", flag.ContinueOnError)
	fs.SetOutput(out)
	name := fs.String("case", "prod", "沿用混合检索的虚构场景")
	query := fs.String("query", "订单更新一直等锁，Error 1205 (HY000) 是什么意思？", "故障现象与问题")
	candidates := fs.Int("candidates", 3, "混合检索交给重排序的候选上限，1 到 10")
	top := fs.Int("top", 1, "重排序后最多展示几条，1 到 10")
	if err := fs.Parse(args); err != nil {
		return err
	}
	scope, ok := demoKnowledgeScope(*name)
	if !ok || fs.NArg() != 0 || *candidates < 1 || *candidates > 10 {
		return errors.New("请检查 -case 和 -candidates（1 到 10），不要附加多余参数")
	}
	initial, err := hybridSearch(ctx, hybridBooks(), scope, *query, "hybrid", *candidates)
	if err != nil {
		return err
	}
	result, err := rerank(initial, *top)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(result)
}
