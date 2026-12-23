package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	loopMaxRounds  = 3
	loopTokenLimit = 1200
	loopTimeout    = 40 * time.Second
)

// 每个分支决定只记录一次，单候选直接执行，执行结果按顺序保存在 report.evidence。
type loopRound struct {
	Decision
	Sources []ragSource   `json:"retrieved,omitempty"`
	Support []string      `json:"supporting_ids,omitempty"`
	Status  int           `json:"http_status,omitempty"`
	Call    *metricCall   `json:"call,omitempty"`
	Result  *metricResult `json:"result,omitempty"`
}

type loopResult struct {
	RAG             bool          `json:"rag,omitempty"`
	Rechecked       []finalReview `json:"rechecked,omitempty"`
	Functions       bool          `json:"functions,omitempty"`
	Mode            string        `json:"mode"`
	Provider        string        `json:"provider,omitempty"`
	Model           string        `json:"model,omitempty"`
	Requests        int           `json:"request_attempts"`
	KnownTokens     uint64        `json:"known_tokens"`
	UsageIncomplete bool          `json:"usage_incomplete,omitempty"`
	Disabled        string        `json:"disabled_reason,omitempty"`
	Rounds          []loopRound   `json:"rounds,omitempty"`
	Report          Report        `json:"report"`
}

// 离线演示只依赖已读信号，既不知道场景名，也不能访问快照。
func demoNext(_ context.Context, h History, allowed []string) (modelChoice, error) {
	next := allowed[0]
	switch {
	case h.has("logs", "等待连接超时") && slices.Contains(allowed, "db"):
		next = "db"
	case h.has("sql", "慢 SQL 增多") && slices.Contains(allowed, "mysql"):
		next = "mysql"
	case (h.has("db", "连接池等待") || h.has("api", "延迟升高")) && slices.Contains(allowed, "sql"):
		next = "sql"
	case h.has("db", "连接池等待") && slices.Contains(allowed, "mysql"):
		next = "mysql"
	}
	return modelChoice{Next: next}, nil
}

type loopSession struct {
	reviews                     []loopReview
	result                      loopResult
	reg                         *Registry
	transport                   http.RoundTripper
	live                        bool
	maxRounds, tokenLimit, used int
}

// 只在 run 遇到多个候选时调用。关闭模型后仍然完成剩余的基础只读检查。
func (l *loopSession) choose(ctx context.Context, h History, allowed []string) (string, error) {
	if allowed[0] == "finish" {
		return "finish", nil // 本课不开放基础排查以外的补查。
	}
	r := &l.result
	d := Decision{After: len(h), Allowed: allowed, Next: allowed[0], Source: "rules"}
	var call cloudRun
	var accepted *metricCall
	var sources []ragSource
	switch {
	case len(h) == 1 && h[0].Tool == "api" && slices.Contains(allowed, "logs"):
		d.Next = "logs" // 重现第三十课的起点，首次请求前先取回 API 和日志。
	case r.Disabled != "":
		d.Fallback = r.Disabled
	case l.used >= l.maxRounds:
		r.Disabled = "round_limit"
		d.Fallback = r.Disabled
	default:
		query := demoNext
		var key string
		if l.live {
			key = os.Getenv(ollamaCloud.keyEnv)
			if key == "" || strings.ContainsAny(key, " \t\r\n") {
				return "", errors.New("请在本机配置有效的 OLLAMA_API_KEY，勿写入参数或聊天")
			}
		}
		if r.Functions {
			if r.RAG {
				sources = loopSources(l.reviews, h, allowed)
			}
			query = l.functionQuery(key, &call, &accepted, sources)
		} else if l.live {
			query = l.reg.cloudQuery(ollamaCloud, key, l.transport, &call)
		}
		l.used++
		planner := newAlertPlanner(query)
		planner.timeout = cloudTimeout
		d = planner.decide(ctx, h, allowed)
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if d.Source != "model" {
			accepted = nil
		}
		if !l.live && d.Source == "model" {
			d.Source = "demo"
		}
		r.record(&d, call, l.tokenLimit)
	}
	round := loopRound{Decision: d, Status: call.Status, Call: accepted, Sources: sources}
	if accepted != nil {
		round.Support = supportingReviews(sources, accepted.Name)
	}
	r.Rounds = append(r.Rounds, round)
	return d.Next, nil
}

// 用量与动作分别处理。合法建议即使用量未知仍可采纳，但不再发起下一次请求。
func (r *loopResult) record(d *Decision, call cloudRun, tokenLimit int) {
	if d.Fallback == "unavailable" {
		d.Fallback = cloudFailure(call.Status)
	}
	r.Disabled = d.Fallback
	r.Requests += call.Requests
	if call.Requests > 0 {
		if call.Usage == nil {
			r.UsageIncomplete = true
			if r.Disabled == "" {
				r.Disabled = "usage_unknown"
			}
		} else {
			// 这是已用量的停止阈值，最后一次响应可能超过阈值。
			r.KnownTokens += uint64(call.Usage.Total)
			if r.Disabled == "" && r.KnownTokens >= uint64(tokenLimit) {
				r.Disabled = "token_limit"
			}
		}
	}
}

func (reg *Registry) loopCLI(ctx context.Context, args []string, out io.Writer, transport http.RoundTripper) error {
	fs := flag.NewFlagSet("loop", flag.ContinueOnError)
	fs.SetOutput(out)
	name := fs.String("case", "mysql-pool", "内置虚构场景")
	rag := fs.Bool("rag", false, "启用函数调用并逐轮检索内置虚构复盘，默认离线")
	functions := fs.Bool("functions", false, "用原生函数调用选择工具与指标，默认离线演示")
	live := fs.Bool("live", false, "使用 Ollama Cloud，最多三次可能计费的请求，默认离线演示")
	rounds := fs.Int("max-rounds", loopMaxRounds, "决策次数上限，1 到 3")
	tokens := fs.Int("token-limit", loopTokenLimit, "累计已知词元达到此值后不再请求，1 到 1200")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *rounds < 1 || *rounds > loopMaxRounds || *tokens < 1 || *tokens > loopTokenLimit {
		return errors.New("请使用 loop -h 查看单次排查的参数和预算范围")
	}
	s, err := reg.example(*name)
	if err != nil {
		return err
	}
	session := loopSession{reg: reg, transport: transport, live: *live, maxRounds: *rounds, tokenLimit: *tokens}
	result := &session.result
	result.RAG = *rag
	result.Functions = *functions || *rag
	if err := session.collect(ctx, s, *name); err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(result)
}

// collect 只负责完成本次排查，命令行与根因分析共用同一份证据。
func (session *loopSession) collect(ctx context.Context, s Snapshot, name string) error {
	result := &session.result
	if result.RAG {
		var err error
		session.reviews, err = session.reg.loopReviews(s)
		if err != nil {
			return err
		}
	}
	result.Mode = "offline_demo"
	if session.live {
		result.Mode = "live"
		result.Provider = ollamaCloud.command
		result.Model = ollamaCloud.model
	}
	ctx, cancel := context.WithTimeout(ctx, loopTimeout)
	defer cancel()
	read := s.read
	if result.Functions {
		read = session.functionReader(read)
	}
	h, err := run(ctx, s.plan(), read, session.choose)
	if err != nil {
		return err
	}
	if result.RAG {
		result.Rechecked = recheckReviews(session.reviews, result.Rounds, h)
	}
	result.Report = report(s, h)
	result.Report.Source = "内置虚构场景 " + name
	result.Report.Planner = "离线演示与规则"
	if session.live {
		result.Report.Planner = "Ollama Cloud 与规则"
	}
	return nil
}
