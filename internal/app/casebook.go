package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The file is an operator-reviewed snapshot, independent of mutable monitor
// history and of the older teaching fixtures. Never serialize it as evidence.
type casebook struct {
	Schema int            `json:"schema"`
	Cases  []reviewedCase `json:"cases"`
}

type reviewedCase struct {
	ID          string    `json:"id"`
	Revision    int       `json:"revision"`
	Environment string    `json:"environment"`
	Service     string    `json:"service"`
	Status      string    `json:"status"`
	ReviewedAt  time.Time `json:"reviewed_at"`
	ValidUntil  time.Time `json:"valid_until"`
	Signals     []string  `json:"signals"`
	PastCause   string    `json:"past_cause"`
	VerifiedBy  string    `json:"verified_by"`
	Check       string    `json:"check"`
}

// A case selects an existing read-only instruction. Free text cannot supply
// commands, model instructions or a recommendation in the monitoring report.
var caseChecks = map[string]struct{ signal, instruction string }{
	"compare_stages": {"latency", "对比慢请求与正常请求的分段耗时，核实未覆盖的时间。"},
	"compare_status": {"http", "核对同一请求在网关与应用的响应状态和返回位置。"},
	"check_outcomes": {"business", "核对业务码映射和失败分类，比较慢请求与其他请求的业务结果。"},
	"check_errors":   {"application", "对照关联错误、响应时间和处理结果，确认错误是否已被处理。"},
	"check_db_wait":  {"mysql", "对齐 MySQL 调用、连接等待和锁等待区间，检查是否重叠。"},
	"check_cache":    {"redis", "对照 Redis 调用耗时、缓存未命中和回源时段。"},
	"check_queue":    {"rabbitmq", "核对 RabbitMQ 发布确认等待与本次请求的时间关系。"},
}
var caseID = regexp.MustCompile(`^KB-[0-9]{4,10}$`)
var errCasebook = errors.New("请检查案例库文件、格式、编号、范围、时间、信号及检查方向（最多 128 条、64 KiB）")

func validCaseSignals(signals []string) bool {
	if len(signals) == 0 || len(signals) > len(caseChecks) {
		return false
	}
	for i, s := range signals {
		if slices.Contains(signals[:i], s) {
			return false
		}
		known := false
		for _, v := range caseChecks {
			if v.signal == s {
				known = true
				break
			}
		}
		if !known {
			return false
		}
	}
	return true
}

func readCasebook(path string) (*casebook, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSnapshotBytes {
		return nil, errCasebook
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errCasebook
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxSnapshotBytes+1))
	var book casebook
	if err != nil || len(raw) > maxSnapshotBytes || decodePolicy(raw, &book) != nil ||
		book.Schema != 1 || book.Cases == nil || len(book.Cases) > 128 {
		return nil, errCasebook
	}
	seen := make(map[string]bool)
	for _, c := range book.Cases {
		check, ok := caseChecks[c.Check]
		if !caseID.MatchString(c.ID) || seen[c.ID] || c.Revision < 1 || c.Revision > 999999 ||
			!alertLabel.MatchString(c.Environment) || !servicePattern.MatchString(c.Service) ||
			(c.Status != "confirmed" && c.Status != "revoked") || c.ReviewedAt.IsZero() || !c.ValidUntil.After(c.ReviewedAt) ||
			!validCaseSignals(c.Signals) || !ok || !slices.Contains(c.Signals, check.signal) ||
			strings.TrimSpace(c.PastCause) == "" || len(c.PastCause) > 1024 || strings.TrimSpace(c.VerifiedBy) == "" || len(c.VerifiedBy) > 1024 {
			return nil, errCasebook
		}
		seen[c.ID] = true
		slices.Sort(c.Signals)
	}
	// Sort once per immutable snapshot, never once per route.
	slices.SortFunc(book.Cases, func(a, b reviewedCase) int {
		if n := cmp.Compare(len(b.Signals), len(a.Signals)); n != 0 {
			return n
		}
		if n := b.ReviewedAt.Compare(a.ReviewedAt); n != 0 {
			return n
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return &book, nil
}

type caseReference struct {
	direction string   // Local only. Never infer ownership from a stored report.
	Cited     bool     `json:"cited,omitempty"`
	ID        string   `json:"id"`
	Revision  int      `json:"revision"`
	Matched   []string `json:"matched_signals"`
	NextCheck string   `json:"next_check"`
}

func (c reviewedCase) reference() caseReference {
	return caseReference{direction: caseChecks[c.Check].signal, ID: c.ID, Revision: c.Revision, Matched: slices.Clone(c.Signals), NextCheck: caseChecks[c.Check].instruction}
}

func (book *casebook) find(env, service string, at time.Time, signals []string) []reviewedCase {
	return book.search(env, service, at, signals, nil)
}

func casebookCLI(ctx context.Context, args []string, out io.Writer) error {
	if len(args) > 0 && args[0] == "learn" {
		return learnCasebookCLI(ctx, args[1:], out)
	}
	usage := errors.New("请使用 casebook check、search、audit 或 learn 的 -h 帮助")
	if len(args) == 0 || args[0] != "check" && args[0] != "search" && args[0] != "audit" {
		return usage
	}
	fs := flag.NewFlagSet("casebook "+args[0], flag.ContinueOnError)
	var path, env, service, asOf, query string
	var explain bool
	days := "30"
	singleString(fs, &path, "file", "已脱敏的本地案例库 JSON")
	if args[0] != "check" {
		singleString(fs, &env, "env", "精确环境标签")
		singleString(fs, &service, "service", "精确服务标签")
		singleString(fs, &asOf, "as-of", "固定回放时间 RFC3339")
	}
	if args[0] == "audit" {
		singleString(fs, &days, "within-days", "即将到期的天数，1 至 365，默认 30")
	}
	if args[0] == "search" {
		fs.BoolVar(&explain, "explain", false, "解释当前范围内的筛选结果及缺少的信号")
		singleString(fs, &query, "signals", "逗号分隔的当前信号，如 latency,http")
	}
	if err := parseLocal(ctx, fs, args[1:], out); err != nil {
		return err
	}
	book, err := readCasebook(path)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	if args[0] == "check" {
		return enc.Encode(map[string]int{"schema": book.Schema, "cases": len(book.Cases)})
	}
	at, err := time.Parse(time.RFC3339, asOf)
	if err != nil || at.IsZero() || !alertLabel.MatchString(env) || !servicePattern.MatchString(service) {
		return usage
	}
	if args[0] == "audit" {
		n, err := strconv.Atoi(days)
		if err != nil || n < 1 || n > 365 {
			return usage
		}
		return enc.Encode(book.audit(env, service, at, n))
	}
	signals := strings.Split(query, ",")
	if !validCaseSignals(signals) {
		return usage
	}
	// Only an explicit local search shows the past narrative.
	type historicalHit struct {
		caseReference
		PastCause  string `json:"past_cause"`
		VerifiedBy string `json:"verified_by"`
	}
	hits := []historicalHit{}
	var details *caseExplanation
	result := map[string]any{"root_cause": "unknown"}
	if explain {
		details = &caseExplanation{Missing: []missingCase{}}
		result["explanation"] = details
	}
	for _, c := range book.search(env, service, at, signals, details) {
		hits = append(hits, historicalHit{c.reference(), c.PastCause, c.VerifiedBy})
	}
	result["historical_cases"] = hits
	return enc.Encode(result)
}
