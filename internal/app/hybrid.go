package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/sky-bai/opsagent/examples"
)

var lockGuide = examples.LockGuide()

func hybridBooks() []runbook {
	base := runbookMeta{ID: "lock-guide", Version: "v2", Tenant: "shop", Environment: "prod", Service: "orders-api",
		ReadGroup: "oncall", Status: "published", From: lessonTime(8), Until: lessonTime(15)}
	hidden := base
	hidden.ID, hidden.ReadGroup = "private-guide", "dba"
	return []runbook{{hidden, lockGuide}, {base, lockGuide}}
}

// 先切完整的 ASCII 标识符，再保留含数字的项。1205 不应命中 11205 或 ERR_1205。
var hybridTokenPattern = regexp.MustCompile(`[A-Za-z0-9_]+`)

func codeTerms(text string) []string {
	var result []string
	seen := map[string]bool{}
	for _, raw := range hybridTokenPattern.FindAllString(text, -1) {
		term := strings.ToUpper(raw)
		if !seen[term] && strings.ContainsAny(term, "0123456789") {
			result = append(result, term)
			seen[term] = true
		}
	}
	return result
}

// 本实验独立的三个手工概念轴，按锁竞争、连接池、消息积压排序。
// 仅复用第 24 课余弦计算，不与当时的向量库混用。
func conceptVector(text string) [3]float64 {
	text = strings.ToLower(text)
	var v [3]float64
	for i, words := range [][]string{
		{"等锁", "锁等待", "阻塞", "行锁", "lock wait timeout"},
		{"连接池", "借连接", "取连接"},
		{"积压", "堆积", "消费不过来"},
	} {
		for _, word := range words {
			if strings.Contains(text, word) {
				v[i] = 1
				break
			}
		}
	}
	return v
}

type hybridHit struct {
	Document string `json:"document_id"`
	Version  string `json:"version"`
	documentChunk
	Terms        []string `json:"matched_terms,omitempty"`
	Cosine       float64  `json:"cosine,omitempty"`
	ExactRank    int      `json:"exact_rank,omitempty"`
	SemanticRank int      `json:"semantic_rank,omitempty"`
	RRF          float64  `json:"rrf"`
}

type hybridResult struct {
	Scope knowledgeScope `json:"scope"`
	Query string         `json:"query"`
	Mode  string         `json:"mode"`
	Hits  []hybridHit    `json:"hits"`
}

func sourceOrder(a, b hybridHit) int {
	if c := cmp.Compare(a.Document, b.Document); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Version, b.Version); c != 0 {
		return c
	}
	return cmp.Compare(a.Number, b.Number)
}

// 没有上榜的通道不贡献分数，排名从 1 开始。
func reciprocal(rank int) float64 {
	if rank <= 0 {
		return 0
	}
	return 1 / (60 + float64(rank))
}

// 每个可见块只创建一条记录。先做两次独立排名，再汇总并截断。
func rankHybrid(hits []hybridHit) {
	slices.SortFunc(hits, func(a, b hybridHit) int {
		if c := cmp.Compare(len(b.Terms), len(a.Terms)); c != 0 {
			return c
		}
		return sourceOrder(a, b)
	})
	for i := range hits {
		if len(hits[i].Terms) > 0 {
			hits[i].ExactRank = i + 1
		}
	}
	slices.SortFunc(hits, func(a, b hybridHit) int {
		if c := cmp.Compare(b.Cosine, a.Cosine); c != 0 {
			return c
		}
		return sourceOrder(a, b)
	})
	for i := range hits {
		h := &hits[i]
		if h.Cosine > 0 {
			h.SemanticRank = i + 1
		}
		h.RRF = reciprocal(h.ExactRank) + reciprocal(h.SemanticRank)
	}
	slices.SortFunc(hits, func(a, b hybridHit) int {
		if c := cmp.Compare(b.RRF, a.RRF); c != 0 {
			return c
		}
		return sourceOrder(a, b)
	})
}

func hybridSearch(ctx context.Context, books []runbook, scope knowledgeScope, query, mode string, top int) (hybridResult, error) {
	if strings.TrimSpace(query) == "" || len(query) > 1024 || top < 1 || top > 10 ||
		(mode != "exact" && mode != "semantic" && mode != "hybrid") {
		return hybridResult{}, errors.New("请指定 1 到 1024 字节的非空查询、合法模式和 1 到 10 之间的 -top")
	}
	result := hybridResult{Scope: scope, Query: query, Mode: mode, Hits: []hybridHit{}}
	terms := codeTerms(query)
	q := conceptVector(query)
	for _, book := range books {
		if err := ctx.Err(); err != nil {
			return hybridResult{}, err
		}
		if !book.meta.visible(scope) {
			continue
		}
		v := chunkView{Size: 100}
		if err := v.sections(book.body); err != nil {
			return hybridResult{}, err
		}
		for _, chunk := range v.Chunks {
			h := hybridHit{Document: book.meta.ID, Version: book.meta.Version, documentChunk: chunk}
			if mode != "semantic" {
				words := codeTerms(chunk.Text)
				for _, term := range terms {
					if slices.Contains(words, term) {
						h.Terms = append(h.Terms, term)
					}
				}
			}
			if mode != "exact" {
				if score, ok := cosine(q, conceptVector(chunk.Text)); ok && score > 0 {
					h.Cosine = score
				}
			}
			if len(h.Terms) > 0 || h.Cosine > 0 {
				result.Hits = append(result.Hits, h)
			}
		}
	}
	rankHybrid(result.Hits)
	result.Hits = result.Hits[:min(top, len(result.Hits))]
	return result, nil
}

func hybridCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("hybrid", flag.ContinueOnError)
	fs.SetOutput(out)
	name := fs.String("case", "prod", "沿用第 27 课的虚构场景，只有 prod 有权读取本课手册")
	query := fs.String("query", "订单更新一直等锁，Error 1205 (HY000)", "故障描述或错误码")
	mode := fs.String("mode", "hybrid", "exact 精确标识符、semantic 教学向量、hybrid 两路融合")
	top := fs.Int("top", 3, "融合后最多保留 1 到 10 块")
	if err := fs.Parse(args); err != nil {
		return err
	}
	scope, ok := demoKnowledgeScope(*name)
	if !ok || fs.NArg() != 0 {
		return errors.New("请使用 hybrid -h 查看场景和参数")
	}
	result, err := hybridSearch(ctx, hybridBooks(), scope, *query, *mode, *top)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(result)
}
