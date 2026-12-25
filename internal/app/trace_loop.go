package app

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/sky-bai/opsagent/pkg/correlation"
)

//go:embed trace_samples.jsonl
var traceSamples string

type traceRequest struct {
	Target   string `json:"target"`
	Duration int64  `json:"duration_ms"`
	Status   int    `json:"status"`
	traceID  string
}

type traceNode struct {
	Target   string `json:"target"`
	Parent   string `json:"parent,omitempty"`
	Service  string `json:"service"`
	Attempt  int    `json:"attempt,omitempty"`
	Status   int    `json:"status,omitempty"`
	Duration int64  `json:"duration_ms"`
}

type traceAction struct {
	Name   string `json:"name"`
	Target string `json:"target,omitempty"`
}

type traceRound struct {
	Allowed []traceAction `json:"allowed"`
	Call    *traceAction  `json:"call,omitempty"`
	Nodes   []traceNode   `json:"nodes,omitempty"`
	Detail  any           `json:"detail,omitempty"`
}

type traceResult struct {
	Mode       string         `json:"mode"`
	Candidates []traceRequest `json:"candidates"`
	Rounds     []traceRound   `json:"rounds"`
	Requests   int            `json:"request_attempts"`
	Tokens     int            `json:"known_tokens"`
	Stop       string         `json:"stop_reason"`
	Next       string         `json:"next_check,omitempty"`
}

func traceCandidates(name string) ([]traceRequest, error) {
	slow := traceRequest{"r1", 5000, 200, strings.Repeat("c", 32)}
	retry := traceRequest{"r2", 1100, 200, strings.Repeat("a", 32)}
	normal := traceRequest{"r3", 120, 200, ""}
	batch := []traceRequest{retry, slow, normal}
	switch name {
	case "parallel", "sql", "missing":
	case "retry":
		batch = []traceRequest{retry, normal}
	case "quiet":
		batch = []traceRequest{normal}
	default:
		return nil, errors.New("未知链路样例")
	}
	eligible := []traceRequest{}
	for _, req := range batch {
		if req.traceID != "" && (req.Duration >= 1000 || req.Status >= 500) {
			eligible = append(eligible, req)
		}
	}
	slices.SortFunc(eligible, func(a, b traceRequest) int { return cmp.Compare(b.Duration, a.Duration) })
	return eligible, nil
}

func inspectTrace(req traceRequest) ([]traceNode, error) {
	report, err := correlation.Replay(strings.NewReader(traceSamples), req.traceID)
	if err != nil {
		return nil, err
	}
	if len(report.Steps) == 0 || report.Steps[0].Duration != req.Duration || report.Steps[0].Status != req.Status {
		return nil, errors.New("网关记录与链路不符")
	}
	nodes := make([]traceNode, 0, len(report.Steps))
	for _, s := range report.Steps {
		n := traceNode{Target: fmt.Sprintf("n%d", s.Number), Service: s.Service, Attempt: s.Attempt, Status: s.Status, Duration: s.Duration}
		if s.Parent != 0 {
			n.Parent = fmt.Sprintf("n%d", s.Parent)
		}
		nodes = append(nodes, n)
	}
	return nodes, nil
}

// 节点编号只在本次已读链路中有效。候选取决于实际返回的节点，不读场景名。
func traceMenu(reqs []traceRequest, nodes []traceNode) []traceAction {
	var actions []traceAction
	if len(nodes) == 0 {
		for _, r := range reqs {
			actions = append(actions, traceAction{"inspect_trace", r.Target})
		}
	}
	for _, n := range nodes {
		switch {
		case n.Service == "mysql" && n.Duration >= 1000:
			actions = append(actions, traceAction{"db_timing", n.Target})
		case n.Service == "orders" && n.Status >= 500:
			actions = append(actions, traceAction{"attempt_error", n.Target})
		}
	}
	return append(actions, traceAction{Name: "finish"})
}

type dbTiming struct {
	Pool      int `json:"pool_wait_ms"`
	Statement int `json:"statement_ms"`
	Other     int `json:"other_ms"`
}

// 独立的虚构明细。不能从父子时间差推算连接等待，也不能跨链路复用 n2、n3。
func traceDetail(name, request string, action traceAction) (any, string) {
	if request == "r2" && action == (traceAction{"attempt_error", "n2"}) {
		return map[string]string{"error_class": "upstream_timeout"}, "核对第一次尝试的上游耗时和超时配置"
	}
	if request == "r1" && action == (traceAction{"db_timing", "n3"}) {
		var timing dbTiming
		switch name {
		case "parallel":
			timing = dbTiming{3000, 800, 200}
		case "sql":
			timing = dbTiming{100, 3700, 200}
		default:
			return nil, "补采同次调用的连接等待与语句计时"
		}
		if timing.Pool > timing.Statement {
			return timing, "核对连接池占用和连接持有时长"
		}
		return timing, "核对同次语句的锁等待和执行计划"
	}
	return nil, "核对明细与链路节点的关联"
}

func traceLoopCLI(ctx context.Context, args []string, out io.Writer, transport http.RoundTripper) error {
	fs := flag.NewFlagSet("trace-loop", flag.ContinueOnError)
	fs.SetOutput(out)
	name := fs.String("case", "parallel", "内置虚构场景 parallel / sql / retry / missing / quiet")
	live := fs.Bool("live", false, "使用 Ollama Cloud，最多两次可能计费的请求")
	limit := fs.Int("max-rounds", 2, "决策轮数，1 到 2")
	tokens := fs.Int("token-limit", loopTokenLimit, "累计已知词元达到此值不再请求，1 到 1200")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *limit < 1 || *limit > 2 || *tokens < 1 || *tokens > loopTokenLimit {
		return errors.New("请使用 trace-loop -h 查看参数范围")
	}
	reqs, err := traceCandidates(*name)
	if err != nil {
		return err
	}
	r := traceResult{Mode: "offline_demo", Candidates: reqs, Rounds: []traceRound{}, Stop: "no_candidates"}
	key := ""
	if *live {
		r.Mode = "live"
		if len(reqs) > 0 {
			key = os.Getenv(ollamaCloud.keyEnv)
			if key == "" || strings.ContainsAny(key, " \t\r\n") {
				return errors.New("请在本机设置有效的 OLLAMA_API_KEY")
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, loopTimeout)
	defer cancel()
	if len(reqs) > 0 {
		if err := r.collectTrace(ctx, *name, key, *limit, *tokens, transport); err != nil {
			return err
		}
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

func (r *traceResult) collectTrace(ctx context.Context, name, key string, limit, tokens int, transport http.RoundTripper) error {
	var nodes []traceNode
	var request string
	for len(r.Rounds) < limit {
		if err := ctx.Err(); err != nil {
			return err
		}
		menu := traceMenu(r.Candidates, nodes)
		r.Rounds = append(r.Rounds, traceRound{Allowed: menu})
		round := &r.Rounds[len(r.Rounds)-1]
		action, run, stop := r.chooseTrace(ctx, key, menu, transport)
		r.Requests += run.Requests
		if run.Usage != nil {
			if run.Usage.Total > math.MaxInt-r.Tokens {
				r.Stop = "usage_unknown"
				return nil
			}
			r.Tokens += run.Usage.Total
		}
		if stop != "" {
			r.Stop = stop
			return nil
		}
		if !slices.Contains(menu, action) {
			r.Stop = "invalid_call"
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		round.Call = &action
		switch action.Name {
		case "finish":
			r.Stop = "finish"
			return nil
		case "inspect_trace":
			request = action.Target
			i := slices.IndexFunc(r.Candidates, func(c traceRequest) bool { return c.Target == request })
			var err error
			nodes, err = inspectTrace(r.Candidates[i])
			if err != nil {
				return err
			}
			round.Nodes = nodes
			r.Stop = "round_limit"
			r.Next = "仅有链路摘要，需补查对应节点的明细"
		default:
			round.Detail, r.Next = traceDetail(name, request, action)
			r.Stop = "checked"
			if round.Detail == nil {
				r.Stop = "insufficient_evidence"
			}
			return nil
		}
		if key != "" && run.Usage == nil {
			r.Stop = "usage_unknown"
			return nil
		}
		if r.Tokens >= tokens {
			r.Stop = "token_limit"
			return nil
		}
	}
	return nil
}
