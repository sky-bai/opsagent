package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
)

// Only this experiment adds a fictional Redis timeout counter and a separate
// application counter for queries tagged as cache fallbacks. Neither changes
// the public snapshot schema or the production tool registry.
func (reg *Registry) planFixture(name string) (Snapshot, Reader, error) {
	s, err := reg.example("slow")
	if err != nil {
		return Snapshot{}, nil, err
	}
	timeouts := 1286
	switch name {
	case "cache", "normal-hit", "missing":
	case "control":
		timeouts = 0
	default:
		return Snapshot{}, nil, errors.New("未知重规划场景")
	}
	if name != "missing" {
		// A fictional group scoped to this order window. Do not join a
		// catalog service snapshot to an order service incident.
		s.Signals["redis"] = map[string]int{"memory_pct": 95, "hit_rate_pct": 60, "connected_clients": 500}
		if name == "normal-hit" {
			s.Signals["redis"]["hit_rate_pct"] = 98
		}
	}
	read := func(tool string) (Observation, error) {
		if tool == "origin" {
			return Observation{Tool: tool, Values: map[string]int{"previous_fallback_queries": 80, "fallback_queries": 1600}, Signals: []string{"带缓存回源标记的查询增多"}}, nil
		}
		o, err := s.read(tool)
		if err == nil && tool == "logs" && !o.Missing {
			o.Values["redis_timeouts"] = timeouts
			if timeouts > 0 {
				o.Signals = append(o.Signals, "Redis 请求超时")
			}
		}
		return o, err
	}
	return s, read, nil
}

type planRevision struct {
	After   int      `json:"after_reads"`
	Trigger string   `json:"trigger"`
	Before  []string `json:"before"`
	Added   string   `json:"added"`
	Order   []string `json:"order"`
	Source  string   `json:"source"`
}

type planRun struct {
	model     string         // an explicit comparison can override the default without mutating the provider
	Mode      string         `json:"mode"`
	Initial   []string       `json:"initial"`
	Budget    int            `json:"read_budget"`
	Revisions []planRevision `json:"revisions,omitempty"`
	Pending   []string       `json:"pending"`
	Stop      string         `json:"stop_reason"`
	Requests  int            `json:"request_attempts"`
	Tokens    uint64         `json:"known_tokens"`
	Report    Report         `json:"report"`
}

// Each new branch has one specific prerequisite. A missing observation can
// never authorize a further probe.
func unlocked(o Observation) (string, string) {
	if !o.Missing {
		switch {
		case o.Tool == "logs" && o.Values["redis_timeouts"] > 0:
			return "redis", "日志出现 Redis 超时"
		case o.Tool == "redis" && slices.Contains(o.Signals, "Redis 缓存命中率低"):
			return "origin", "Redis 命中率偏低，核对应用回源量"
		}
	}
	return "", ""
}

type rankingInput struct {
	Observations History  `json:"observations"`
	Remaining    int      `json:"reads_left"`
	Pending      []string `json:"pending"`
	Added        string   `json:"new_check"`
}

const rankPrompt = `你负责只读排查。根据已读证据和剩余读取次数调整检查优先级。db 查连接池，sql 查慢查询，redis 查缓存，origin 查带缓存回源标记的数据库查询量。只输出 JSON 对象，唯一字段 order 为字符串数组，完整排列 pending 与 new_check，每个检查恰好一次，最值得验证的排在最前。禁止新增、重复、删除或返回解释。`

// Accept exactly {"order":[...]} with each candidate once, including
// rejection of duplicate object keys, trailing JSON and completed actions.
func checkedOrder(raw string, allowed []string) ([]string, error) {
	d := json.NewDecoder(strings.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil, errModelOutput
	}
	if tok, err := d.Token(); err != nil || tok != "order" {
		return nil, errModelOutput
	}
	var order []string
	if d.Decode(&order) != nil || len(order) != len(allowed) {
		return nil, errModelOutput
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return nil, errModelOutput
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errModelOutput
	}
	for _, name := range allowed {
		if !slices.Contains(order, name) {
			return nil, errModelOutput
		}
	}
	return order, nil
}

func (r *planRun) revise(ctx context.Context, h History, added, trigger, key string, rt http.RoundTripper) (string, error) {
	before := slices.Clone(r.Pending)
	allowed := append(slices.Clone(before), added)
	change := planRevision{After: len(h), Trigger: trigger, Before: before, Added: added, Order: allowed}
	stop := ""
	switch {
	case len(h) >= r.Budget:
		change.Source = "deferred"
	case len(before) == 0:
		change.Source = "single"
	case r.Mode != "live":
		change.Order = append([]string{added}, before...)
		change.Source = "rules"
	default:
		var call cloudRun
		input := rankingInput{h, r.Budget - len(h), before, added}
		model := r.model
		if model == "" {
			model = ollamaCloud.model
		}
		raw, err := askRankedModel(ctx, key, rt, &call, analysisRequest{prompt: rankPrompt, input: input}, model)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		r.Requests += call.Requests
		if call.Usage != nil {
			r.Tokens += uint64(call.Usage.Total)
		}
		order, parseErr := checkedOrder(raw, allowed)
		switch {
		case err != nil || parseErr != nil:
			change.Source = "rejected"
			stop = "invalid_plan"
			if err != nil && !errors.Is(err, errModelOutput) {
				stop = "planner_" + cloudFailure(call.Status)
			}
		case call.Usage == nil:
			change.Source = "deferred"
			stop = "usage_unknown"
		default:
			change.Order = order
			change.Source = "model"
			if r.Tokens >= loopTokenLimit {
				stop = "token_limit"
			}
		}
	}
	r.Pending = change.Order
	r.Revisions = append(r.Revisions, change)
	return stop, nil
}

func (r *planRun) execute(ctx context.Context, s Snapshot, read Reader, key string, rt http.RoundTripper) error {
	r.Initial = []string{"api", "host", "logs", "db", "sql"}
	r.Pending = slices.Clone(r.Initial)
	var h History
	for len(r.Pending) > 0 && r.Stop == "" {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(h) >= r.Budget {
			r.Stop = "read_budget"
			break
		}
		name := r.Pending[0]
		if h.get(name).Tool != "" {
			return errors.New("重复读取")
		}
		o, err := read(name)
		if err != nil {
			return err
		}
		if o.Tool != name {
			return errors.New("返回的证据与请求不一致")
		}
		h = append(h, o)
		r.Pending = r.Pending[1:]
		added, trigger := unlocked(o)
		if r.Mode == "static" || added == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		r.Stop, err = r.revise(ctx, h, added, trigger, key, rt)
		if err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.Stop == "" {
		r.Stop = "plan_complete"
	}
	r.Report = report(s, h)
	r.Report.Source = "虚构订单排查实验"
	r.Report.Planner = r.Mode
	if h.has("logs", "Redis 请求超时") {
		r.Report.Findings = append(r.Report.Findings, Finding{"日志记录到 Redis 超时", []string{"logs"}, "按请求关联缓存调用、重试及回源时段。"})
	}
	if h.has("origin", "带缓存回源标记的查询增多") {
		r.Report.Findings = append(r.Report.Findings, Finding{"低命中率与回源查询增多同时出现", []string{"redis", "origin"}, "核实同一慢请求上的缓存未命中、回源 SQL 与连接等待，不能从窗口计数确认因果。"})
	}
	if len(r.Pending) > 0 {
		r.Report.Status = "排查提前停止，尚有未读检查，根因未确认"
	}
	return nil
}

func (reg *Registry) replanCLI(ctx context.Context, args []string, out io.Writer, rt http.RoundTripper) error {
	fs := flag.NewFlagSet("replan", flag.ContinueOnError)
	fs.SetOutput(out)
	name := fs.String("case", "cache", "内置虚构样例 cache、control、normal-hit、missing")
	fixed := fs.Bool("static", false, "固定初始计划，不插入新检查")
	live := fs.Bool("live", false, "仅发送已读虚构观测与待查项给 Ollama Cloud，最多两次可能计费的请求")
	budget := fs.Int("budget", 5, "工具读取硬上限（含缺失），1 到 7")
	asJSON := fs.Bool("json", false, "打印完整记录")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *budget < 1 || *budget > 7 || (*live && *fixed) {
		return errors.New("请使用 replan -h 查看参数")
	}
	s, read, err := reg.planFixture(*name)
	if err != nil {
		return err
	}
	r := planRun{Mode: "offline", Budget: *budget}
	key := ""
	if *fixed {
		r.Mode = "static"
	}
	if *live {
		r.Mode = "live"
		key = os.Getenv(ollamaCloud.keyEnv)
		if key == "" || strings.ContainsAny(key, " \t\r\n") {
			return errors.New("请在本机配置 OLLAMA_API_KEY，勿通过参数或聊天提供")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, loopTimeout)
	defer cancel()
	if err := r.execute(ctx, s, read, key, rt); err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s (%s)  %v\n", *name, r.Mode, r.Initial)
	for i, o := range r.Report.Evidence {
		fmt.Fprintf(&b, "%d. %s  %v", i+1, o.Tool, o.Values)
		if o.Missing {
			fmt.Fprint(&b, " 缺少数据")
		}
		fmt.Fprintln(&b)
		for _, c := range r.Revisions {
			if c.After == i+1 {
				fmt.Fprintf(&b, "   %s  %v + %s → %v [%s]\n", c.Trigger, c.Before, c.Added, c.Order, c.Source)
			}
		}
	}
	fmt.Fprintf(&b, "停止 %s  读取 %d/%d  待查 %v  缺失 %v  模型请求 %d\n%s\n", r.Stop, len(r.Report.Evidence), r.Budget, r.Pending, r.Report.Missing, r.Requests, r.Report.Status)
	for _, f := range r.Report.Findings {
		fmt.Fprintf(&b, "  %s  %s\n", f.Hypothesis, f.Verify)
	}
	_, err = b.WriteTo(out)
	return err
}
