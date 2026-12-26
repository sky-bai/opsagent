package app

import (
	"fmt"
	"strings"
	"time"
)

type Finding struct {
	Hypothesis string   `json:"hypothesis"`
	Sources    []string `json:"sources"`
	Verify     string   `json:"verify"`
}
type Report struct {
	Decisions   []Decision `json:"decisions,omitempty"`
	Source      string     `json:"source"`
	Planner     string     `json:"planner"`
	Service     string     `json:"service"`
	Window      string     `json:"window"`
	Status      string     `json:"status"`
	Evidence    History    `json:"evidence"`
	Missing     []string   `json:"missing,omitempty"`
	Unavailable []ToolGap  `json:"unavailable,omitempty"`
	Findings    []Finding  `json:"findings,omitempty"`
}

func report(s Snapshot, h History) Report {
	end := s.Start.Add(time.Duration(s.Minutes) * time.Minute)
	r := Report{Service: s.Service, Window: s.Start.Format(time.RFC3339) + " ～ " + end.Format(time.RFC3339), Evidence: h}
	for _, o := range h {
		if o.Missing {
			r.Missing = append(r.Missing, o.Tool)
		}
	}
	add := func(direction, verify string, refs ...string) {
		r.Findings = append(r.Findings, Finding{direction, refs, verify})
	}
	if h.has("db", "连接池等待") && h.has("sql", "慢 SQL 增多") {
		add("连接池等待与慢 SQL 增多同时出现，优先排查数据库路径", "对照慢请求的连接等待与 SQL 执行耗时，再查锁等待和事务持续时间。", "db", "sql")
	} else if h.has("db", "连接池等待") && h.has("db", "采样时连接池已满") {
		add("采样时连接池已满，窗口内存在连接等待压力", "按请求对齐取连接耗时和连接占用时长，检查事务边界、连接释放和并发峰值。", "db")
	} else if h.has("db", "连接池等待") || h.has("logs", "等待连接超时") {
		ref := "db"
		if !h.has("db", "连接池等待") {
			ref = "logs"
		}
		add("存在连接等待压力", "检查连接占用时长、长事务和连接释放情况。", ref)
	}
	if h.has("sql", "慢 SQL 增多") && !h.has("db", "连接池等待") {
		add("慢 SQL 数量增加，需核实是否涉及异常请求", "按请求追踪编号定位 SQL 指纹，对比调用次数与单次耗时。", "sql")
	}
	if mysql := h.get("mysql"); len(mysql.Signals) > 0 {
		var checks []string
		if h.has("mysql", "发现长事务") {
			checks = append(checks, "核对事务开始时间和提交边界，检查是否在事务内等待外部调用。")
		}
		if h.has("mysql", "锁等待时间较长") {
			checks = append(checks, "比对等锁事务与阻塞事务的 ID，核实慢请求是否在等待链上。")
		}
		add(strings.Join(mysql.Signals, "、"), strings.Join(checks, ""), "mysql")
	}
	if redis := h.get("redis"); len(redis.Signals) > 0 {
		var checks []string
		if h.has("redis", "Redis 内存使用率高") {
			checks = append(checks, "核对内存预算和同窗的键淘汰量。")
		}
		if h.has("redis", "Redis 缓存命中率低") {
			checks = append(checks, "对照同窗的缓存未命中次数与数据库请求量，再查慢请求的回源耗时。")
		}
		add(strings.Join(redis.Signals, "、"), strings.Join(checks, ""), "redis")
	}
	if h.has("logs", "上游请求报错") {
		add("上游依赖可能影响当前请求", "用同一批请求的追踪编号对照上游状态码与耗时。", "logs")
	}
	if h.has("mq", "积压增长") {
		if h.has("mq", "生产快于消费") {
			add("消费速率低于生产速率，队列积压增长", "分区对比积压量和消费耗时，检查消费者在线数与重试。", "mq")
		} else {
			add("积压增长，当前速率不足以解释整个窗口", "核对采样时间及各分区消费进度。", "mq")
		}
	}
	if h.has("logs", "消费者报错") {
		add("消费失败可能拖慢处理", "检查失败类型、重试次数和下游耗时。", "logs")
	}
	if linux := h.get("linux"); len(linux.Signals) > 0 {
		var checks []string
		if h.has("linux", "CPU 调度压力升高") {
			checks = append(checks, "查看各核利用率、运行队列及容器 CPU 限额。")
		}
		if h.has("linux", "内存压力升高") {
			checks = append(checks, "对照可用内存、回收和换页活动。")
		}
		ioHigh := h.has("linux", "I/O 压力升高")
		slowDevice := h.has("linux", "设备平均 I/O 耗时偏高")
		switch {
		case ioHigh && slowDevice:
			checks = append(checks, "对齐慢请求的读写时段与目标设备的队列和耗时，确认发起 I/O 的进程。")
		case ioHigh:
			checks = append(checks, "定位等待 I/O 的任务，检查其他设备及采样时间。")
		case slowDevice:
			checks = append(checks, "核对设备请求量及服务使用的挂载点，确认业务是否受影响。")
		}
		if len(checks) == 0 {
			checks = append(checks, "分开查看可运行任务与不可中断睡眠任务，核对负载来源。")
		}
		add(strings.Join(linux.Signals, "、"), strings.Join(checks, ""), "linux")
	}
	if len(h.get("network").Signals) > 0 {
		add("网络路径存在异常信号", "对比两端带宽、丢包和重传的时间曲线，区分链路异常与出口容量限制。", "network")
	}
	if len(h.get("host").Signals) > 0 {
		add("主机资源使用率高", "按进程查看资源使用和限流记录，与请求变慢的时间对齐。", "host")
	}
	if o := h.get("outcomes"); len(o.Signals) > 0 {
		add(strings.Join(o.Signals, "、"), outcomeVerify, "outcomes")
	}
	if h.apiAtLimit() {
		api := h.get("api")
		add(strings.Join(api.Signals, "、"), fmt.Sprintf("前窗 P95 %d ms，当前窗 P95 %d ms，阈值 %d ms。核对样本量和路由，再对照慢请求与失败请求的链路。", api.Values["previous_p95_ms"], api.Values["p95_ms"], s.registry.apiP95MS), "api")
	}
	for _, o := range h {
		if verify := s.registry.byName[o.Tool].Verify; !o.Missing && len(o.Signals) > 0 && verify != "" {
			add(strings.Join(o.Signals, "、"), verify, o.Tool)
		}
	}
	switch {
	case len(r.Missing) > 0:
		r.Status = "证据不完整，请先补齐同一时间窗的数据"
	case len(r.Findings) > 0:
		r.Status = "发现排查线索，根因尚未确认"
	case len(h.get(s.Entry).Signals) > 0:
		r.Status = "入口指标异常，现有证据无法定位，请补充请求链路"
	default:
		r.Status = "入口指标未触发演示阈值，尚未排查其他环节"
	}
	return r
}

func (r Report) String() string {
	return r.text(builtins)
}

func (r Report) text(reg *Registry) string {
	var b strings.Builder
	fmt.Fprintf(&b, "OpsAgent · %s · %s · %s\n%s\n%s\n\n查询记录\n", r.Service, r.Source, r.Planner, r.Window, r.Status)
	for i, o := range r.Evidence {
		fmt.Fprintf(&b, "%d. [%s] %s\n", i+1, o.Tool, o.textWith(reg))
	}
	if len(r.Missing) > 0 {
		fmt.Fprintf(&b, "\n待补数据  %s\n", strings.Join(r.Missing, "、"))
	}
	if len(r.Unavailable) > 0 {
		fmt.Fprintln(&b, "\n未取得的工具结果与补查方法")
		for _, gap := range r.Unavailable {
			fmt.Fprintf(&b, "[%s] %s\n  → %s\n", gap.Tool, gap.Reason, gap.Verify)
		}
	}
	if len(r.Findings) > 0 {
		fmt.Fprintln(&b, "\n排查方向与验证方法")
	}
	for _, f := range r.Findings {
		fmt.Fprintf(&b, "[%s] %s\n  → %s\n", strings.Join(f.Sources, " + "), f.Hypothesis, f.Verify)
	}
	return b.String()
}
