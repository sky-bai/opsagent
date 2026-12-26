package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

// A specialist sees the shared log and its own observations only. It cannot
// call the reader, grant itself extra budget or inspect the fixture.
type specialist struct {
	Role  string   `json:"role"`
	Queue []string `json:"pending"`
	Seen  []string `json:"seen"`
	Lead  string   `json:"lead"`
}

func (a *specialist) observe(o Observation) {
	a.Seen = append(a.Seen, o.Tool)
	a.Queue = a.Queue[1:]
	if o.Missing {
		a.Lead = "缺少观测，不能判断该项正常"
		return
	}
	switch a.Role {
	case "cache":
		if next, _ := unlocked(o); next != "" {
			a.Queue = append(a.Queue, next)
		}
		switch o.Tool {
		case "logs":
			if len(a.Queue) > 0 {
				a.Lead = "有缓存超时，核实缓存命中率"
			}
		case "redis":
			a.Lead = "未观察到低命中率，仍需核实超时"
			if len(a.Queue) > 0 {
				a.Lead = "命中率偏低，核实回源量"
			}
		case "origin":
			a.Lead = "低命中率伴随回源增多，核实同一批慢请求"
		}
	case "database":
		if o.Tool == "logs" && o.Values["pool_timeouts"] > 0 {
			a.Lead = "有连接等待超时，核实池占用"
		}
		if o.Tool == "db" && o.Values["in_use"] > 0 {
			a.Lead = "已取得连接池观测，核实慢查询"
		}
		if o.Tool == "sql" && o.Values["count"] > o.Values["previous_count"] {
			a.Lead = "慢查询增多，核实与连接占用的时间关系"
		}
	}
}

type teamStep struct {
	Tool   string   `json:"tool"`
	Owners []string `json:"owners"`
}
type teamRun struct {
	Budget  int           `json:"read_budget"`
	Steps   []teamStep    `json:"steps"`
	Agents  [2]specialist `json:"agents"`
	Pending []string      `json:"pending"`
	Stop    string        `json:"stop_reason"`
	Review  string        `json:"review"`
	Report  Report        `json:"report"`
}

// Interleave only work that has actually been unlocked. Both agents request
// the same log. Distribute that reading once, keeping the initial priority.
func (r *teamRun) schedule(turn int) []teamStep {
	var plan []teamStep
	for _, tool := range []string{"api", "host"}[min(len(r.Steps), 2):] {
		plan = append(plan, teamStep{tool, []string{"shared"}})
	}
	var q [2][]string
	for i := range q {
		q[i] = r.Agents[i].Queue
	}
	if len(q[0]) > 0 && q[0][0] == "logs" {
		plan = append(plan, teamStep{"logs", []string{"cache", "database"}})
		for i := range q {
			q[i] = q[i][1:]
		}
	}
	for len(q[0])+len(q[1]) > 0 {
		if len(q[turn]) > 0 {
			plan = append(plan, teamStep{q[turn][0], []string{r.Agents[turn].Role}})
			q[turn] = q[turn][1:]
		}
		turn = 1 - turn
	}
	return plan
}

func supervise(ctx context.Context, s Snapshot, read Reader, budget int, first string) (teamRun, error) {
	r := teamRun{Budget: budget, Agents: [2]specialist{
		{Role: "cache", Queue: []string{"logs"}, Lead: "暂无缓存异常证据"},
		{Role: "database", Queue: []string{"logs", "db", "sql"}, Lead: "待查数据库路径"},
	}, Pending: []string{}}
	turn := 0
	if first == "database" {
		turn = 1
	}
	var h History
	var gaps []ToolGap
	for {
		if err := ctx.Err(); err != nil {
			return teamRun{}, err
		}
		plan := r.schedule(turn)
		if len(plan) == 0 {
			r.Stop = "plan_complete"
			break
		}
		if len(r.Steps) >= budget {
			r.Stop = "read_budget"
			for _, p := range plan {
				r.Pending = append(r.Pending, p.Tool)
			}
			break
		}
		step := plan[0]
		r.Steps = append(r.Steps, step)
		o, err := read(step.Tool)
		if ctx.Err() != nil {
			return teamRun{}, ctx.Err()
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return teamRun{}, err
		}
		if err != nil {
			if len(step.Owners) != 1 || step.Owners[0] == "shared" {
				return teamRun{}, errors.New("共享观测不可用")
			}
			gaps = append(gaps, ToolGap{step.Tool, "读取失败", "恢复数据源后重新核实此分支"})
		} else {
			if o.Tool != step.Tool || h.get(o.Tool).Tool != "" {
				return teamRun{}, errors.New("重复或不匹配的工具响应")
			}
			h = append(h, o)
		}
		for i := range r.Agents {
			a := &r.Agents[i]
			if len(a.Queue) == 0 || a.Queue[0] != step.Tool {
				continue
			}
			if err != nil {
				a.Lead = "读取失败，终止本分支"
				a.Queue = nil
			} else {
				a.observe(o)
			}
			if len(step.Owners) == 1 {
				turn = 1 - i
			}
		}
	}
	r.Report = report(s, h)
	r.Report.Source, r.Report.Planner = "虚构订单排查实验", "team"
	r.Report.Unavailable = gaps
	r.Review = "按请求核实各分支线索，根因未确认"
	switch {
	case len(gaps) > 0:
		r.Review = "部分分支不可用，保留其他证据，恢复后补查"
		r.Stop = "partial_failure"
	case h.has("redis", "Redis 缓存命中率低") && h.has("db", "连接池等待"):
		r.Review = "两条解释并存，按请求对齐缓存未命中、回源和连接等待，因果方向未定"
	case h.has("logs", "Redis 请求超时") && h.get("redis").Values["hit_rate_pct"] >= 80:
		r.Review = "超时与高命中率可并存，检查超时请求是否计入命中率分母"
	}
	if len(gaps) > 0 || len(r.Pending) > 0 {
		r.Report.Status = "排查不完整，根因未确认"
	}
	return r, nil
}

func (reg *Registry) teamCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("team", flag.ContinueOnError)
	fs.SetOutput(out)
	name := fs.String("case", "cache", "cache、control、normal-hit 或 missing")
	budget := fs.Int("budget", 5, "每组共享读取上限，1～7")
	first := fs.String("first", "cache", "优先分支 cache 或 database")
	fault := fs.String("fault", "", "仅对协作组注入 cache 或 database 读取失败")
	asJSON := fs.Bool("json", false, "输出两组完整记录")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *budget < 1 || *budget > 7 || (*first != "cache" && *first != "database") ||
		(*fault != "" && *fault != "cache" && *fault != "database") {
		return errors.New("请使用 team -h 查看参数")
	}
	s, read, err := reg.planFixture(*name)
	if err != nil {
		return err
	}
	one := planRun{Mode: "offline", Budget: *budget}
	if err := one.execute(ctx, s, read, "", nil); err != nil {
		return err
	}
	team, err := supervise(ctx, s, func(tool string) (Observation, error) {
		if (*fault == "cache" && tool == "redis") || (*fault == "database" && tool == "db") {
			return Observation{}, errors.New("模拟分支不可用")
		}
		return read(tool)
	}, *budget, *first)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			Case   string  `json:"case"`
			First  string  `json:"first"`
			Fault  string  `json:"fault,omitempty"`
			Single planRun `json:"single"`
			Team   teamRun `json:"team"`
		}{*name, *first, *fault, one, team})
	}
	var b strings.Builder
	fmt.Fprintf(&b, "场景 %s  每组预算 %d  协作组注入失败 %q\n单体", *name, *budget, *fault)
	for _, o := range one.Report.Evidence {
		fmt.Fprint(&b, " ", o.Tool)
	}
	fmt.Fprintf(&b, "  待查 %v\n协作", one.Pending)
	for _, p := range team.Steps {
		fmt.Fprint(&b, " ", p.Tool)
	}
	fmt.Fprintf(&b, "  待查 %v  缺失 %v  %s\n", team.Pending, team.Report.Missing, team.Stop)
	for _, a := range team.Agents {
		fmt.Fprintf(&b, "%s 已读 %v  %s\n", a.Role, a.Seen, a.Lead)
	}
	fmt.Fprintln(&b, team.Review)
	_, err = io.WriteString(out, b.String())
	return err
}
