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
	"time"
)

// 本课用固定场景代替认证与告警系统。检索词不参与构造访问范围。
type knowledgeScope struct {
	Tenant      string    `json:"tenant"`
	Environment string    `json:"environment"`
	Service     string    `json:"service"`
	AsOf        time.Time `json:"as_of"`
	groups      []string
}

type runbookMeta struct {
	ID, Version                  string
	Tenant, Environment, Service string
	ReadGroup, Status            string
	From, Until                  time.Time
}

type runbook struct {
	meta runbookMeta
	body string
}

// 采用左闭右开的生效区间。撤销状态和读权限始终有效，回放时间只能决定版本。
func (m runbookMeta) visible(s knowledgeScope) bool {
	return m.ID != "" && m.Version != "" && m.Status == "published" &&
		m.Tenant != "" && m.Tenant == s.Tenant &&
		m.Environment != "" && m.Environment == s.Environment &&
		m.Service != "" && m.Service == s.Service &&
		m.ReadGroup != "" && slices.Contains(s.groups, m.ReadGroup) &&
		!s.AsOf.IsZero() && !m.From.IsZero() && !m.Until.IsZero() &&
		!s.AsOf.Before(m.From) && s.AsOf.Before(m.Until)
}

type knowledgeHit struct {
	Document    string `json:"document_id"`
	Version     string `json:"version"`
	Occurrences int    `json:"occurrences"`
	documentChunk
}

type knowledgeResult struct {
	Scope knowledgeScope `json:"scope"`
	Query string         `json:"query"`
	Hits  []knowledgeHit `json:"hits"`
}

func lookupRunbooks(ctx context.Context, books []runbook, scope knowledgeScope, query string, top int) (knowledgeResult, error) {
	result := knowledgeResult{Scope: scope, Query: query, Hits: []knowledgeHit{}}
	if strings.TrimSpace(query) == "" || top < 1 || top > 10 {
		return knowledgeResult{}, errors.New("需要非空 -find 和 1 到 10 之间的 -top")
	}
	for _, book := range books {
		if err := ctx.Err(); err != nil {
			return knowledgeResult{}, err
		}
		if !book.meta.visible(scope) {
			continue
		}
		// 整份手册共享一个范围。只对可见文档分块、匹配和排序。
		v := chunkView{Size: 100, Find: query}
		if err := v.sections(book.body); err != nil {
			return knowledgeResult{}, err
		}
		for _, chunk := range v.Chunks {
			result.Hits = append(result.Hits, knowledgeHit{Document: book.meta.ID, Version: book.meta.Version,
				Occurrences: strings.Count(chunk.Text, query), documentChunk: chunk})
		}
	}
	slices.SortFunc(result.Hits, func(a, b knowledgeHit) int {
		if c := cmp.Compare(b.Occurrences, a.Occurrences); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Document, b.Document); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Version, b.Version); c != 0 {
			return c
		}
		return cmp.Compare(a.Number, b.Number)
	})
	result.Hits = result.Hits[:min(top, len(result.Hits))]
	return result, nil
}

func knowledgeCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("knowledge", flag.ContinueOnError)
	fs.SetOutput(out)
	name := fs.String("case", "prod", "虚构回放场景 prod、test、payments、earlier、guest")
	query := fs.String("find", "连接池", "区分大小写的字面子串")
	top := fs.Int("top", 2, "最多返回几块，范围 1 到 10")
	if err := fs.Parse(args); err != nil {
		return err
	}
	scope, ok := demoKnowledgeScope(*name)
	if !ok || fs.NArg() != 0 {
		return errors.New("请使用 knowledge -h 查看预设场景和参数")
	}
	result, err := lookupRunbooks(ctx, demoRunbooks(), scope, *query, *top)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(result)
}
