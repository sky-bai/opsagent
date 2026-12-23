package main

import "errors"

var builtins = mustRegistry(builtinTools()...)

func mustRegistry(tools ...Tool) *Registry {
	r, err := NewRegistry(tools...)
	if err != nil {
		panic(err)
	}
	return r
}

// 多个指标工具共享收集信号的逻辑。阈值仅用于教学。
type metricTool struct {
	spec  ToolSpec
	check func(v map[string]int, flag func(bool, string))
}

func (t metricTool) Spec() ToolSpec { return t.spec }
func (t metricTool) Execute(v map[string]int) []string {
	var signals []string
	t.check(v, func(match bool, label string) {
		if match {
			signals = append(signals, label)
		}
	})
	return signals
}

func when(rank int, match bool) int {
	if match {
		return rank
	}
	return 0
}

func entryAlert(p Plan, h History) bool { return len(h.get(p.Entry).Signals) > 0 }
func databaseHint(h History) bool {
	return h.has("api", "延迟升高") || h.has("logs", "等待连接超时")
}

// 注册顺序也决定补查顺序。各工具的触发条件只使用已读证据和指标组是否存在。
func builtinTools() []Tool {
	return []Tool{
		metricTool{
			spec: ToolSpec{
				Name: "api", Description: "接口延迟与错误率",
				Fields: []metric{{"previous_p95_ms", "前窗 P95", "ms", 0}, {"p95_ms", "当前 P95", "ms", 0}, {"requests", "请求", "次", 0}, {"errors_5xx", "5xx", "次", 0}},
				Entry:  true,
				Validate: func(v map[string]int) error {
					if v["requests"] == 0 || v["errors_5xx"] > v["requests"] || v["previous_p95_ms"] == 0 {
						return errors.New("请求数、5xx 数或 P95 基线无效")
					}
					return nil
				},
			},
			check: func(v map[string]int, flag func(bool, string)) {
				flag(v["p95_ms"] >= 500 && float64(v["p95_ms"])/float64(v["previous_p95_ms"]) >= 2, "延迟升高")
				flag(float64(v["errors_5xx"])/float64(v["requests"]) >= 0.01, "5xx 比例偏高")
			},
		},
		metricTool{
			spec: ToolSpec{
				Name: "host", Description: "主机资源使用率",
				Fields: []metric{{"cpu_pct", "CPU", "%", 100}, {"memory_pct", "内存", "%", 100}},
				Priority: func(p Plan, h History) int {
					return when(10, entryAlert(p, h))
				},
			},
			check: func(v map[string]int, flag func(bool, string)) {
				flag(v["cpu_pct"] >= 90, "CPU 使用率高")
				flag(v["memory_pct"] >= 90, "内存使用率高")
			},
		},
		metricTool{
			spec: ToolSpec{
				Name: "logs", Description: "错误日志计数",
				Fields: []metric{{"pool_timeouts", "等待连接超时", "条", 0}, {"upstream_errors", "上游错误", "条", 0}, {"consumer_errors", "消费失败", "条", 0}},
				Priority: func(p Plan, h History) int {
					return when(30, entryAlert(p, h) && p.Entry != "network")
				},
			},
			check: func(v map[string]int, flag func(bool, string)) {
				flag(v["pool_timeouts"] > 0, "等待连接超时")
				flag(v["upstream_errors"] > 0, "上游请求报错")
				flag(v["consumer_errors"] > 0, "消费者报错")
			},
		},
		metricTool{
			spec: ToolSpec{
				Name: "db", Description: "数据库连接池",
				Fields: []metric{{"in_use", "占用连接", "", 0}, {"capacity", "连接上限", "", 0}, {"wait_ms", "获取连接 P95", "ms", 0}},
				Validate: func(v map[string]int) error {
					if v["capacity"] == 0 || v["in_use"] > v["capacity"] {
						return errors.New("连接池容量无效")
					}
					return nil
				},
				Priority: func(p Plan, h History) int {
					return when(40, databaseHint(h))
				},
			},
			check: func(v map[string]int, flag func(bool, string)) {
				flag(v["in_use"] == v["capacity"], "采样时连接池已满")
				flag(float64(v["in_use"])/float64(v["capacity"]) >= 0.9 && v["wait_ms"] >= 100, "连接池等待")
			},
		},
		metricTool{
			spec: ToolSpec{
				Name: "sql", Description: "慢查询统计",
				Fields: []metric{{"previous_count", "前窗慢 SQL", "条", 0}, {"count", "当前慢 SQL", "条", 0}, {"max_ms", "最慢耗时", "ms", 0}},
				Priority: func(p Plan, h History) int {
					return when(60, databaseHint(h) || h.has("db", "连接池等待"))
				},
			},
			check: func(v map[string]int, flag func(bool, string)) {
				flag(v["count"] >= 10 && v["count"] >= 2*v["previous_count"], "慢 SQL 增多")
			},
		},
		metricTool{
			spec: ToolSpec{
				Name: "mq", Description: "消息积压",
				Fields: []metric{{"previous_lag", "期初积压", "条", 0}, {"lag", "期末积压", "条", 0}, {"in_per_s", "生产", "条/s", 0}, {"out_per_s", "消费", "条/s", 0}},
				Entry:  true,
			},
			check: func(v map[string]int, flag func(bool, string)) {
				flag(v["lag"] > v["previous_lag"], "积压增长")
				flag(v["in_per_s"] > v["out_per_s"], "生产快于消费")
			},
		},
		metricTool{
			spec: ToolSpec{
				Name: "network", Description: "网络出口与丢包",
				Fields: []metric{{"egress_mbps", "出口", "Mbps", 0}, {"limit_mbps", "出口上限", "Mbps", 0}, {"loss_pct", "丢包", "%", 100}, {"rtt_ms", "往返时延", "ms", 0}},
				Entry:  true,
				Validate: func(v map[string]int) error {
					if v["limit_mbps"] == 0 {
						return errors.New("出口上限必须大于零")
					}
					return nil
				},
				Priority: func(p Plan, h History) int {
					if h.has("logs", "上游请求报错") {
						return 50
					}
					return when(90, p.present["network"] && h.has("api", "延迟升高"))
				},
			},
			check: func(v map[string]int, flag func(bool, string)) {
				flag(float64(v["egress_mbps"])/float64(v["limit_mbps"]) >= 0.9, "出口接近上限")
				flag(v["loss_pct"] > 0, "观测到丢包")
			},
		},
		redisTool{},
		metricTool{
			spec: ToolSpec{
				Name: "mysql", Description: "MySQL 事务与锁等待",
				Fields: []metric{
					{"oldest_trx_ms", "最老活跃事务时长", "ms", 0},
					{"lock_waiters", "等锁事务", " 个", 0},
					{"max_lock_wait_ms", "最长当前锁等待", "ms", 0},
				},
				Optional: true,
				Validate: func(v map[string]int) error {
					// 同一时刻、同一事务集合。等待可以刚开始，取整为 0 ms。
					if v["lock_waiters"] == 0 && v["max_lock_wait_ms"] != 0 {
						return errors.New("mysql 没有等锁事务时 max_lock_wait_ms 必须为 0")
					}
					if v["max_lock_wait_ms"] > v["oldest_trx_ms"] {
						return errors.New("mysql 当前锁等待不能超过最老活跃事务时长")
					}
					return nil
				},
				Priority: func(p Plan, h History) int {
					checked := h.get("db").Tool != "" || h.get("sql").Tool != ""
					return when(70, checked && (databaseHint(h) || h.has("db", "连接池等待") || h.has("sql", "慢 SQL 增多")))
				},
			},
			check: func(v map[string]int, flag func(bool, string)) {
				flag(v["oldest_trx_ms"] >= 60_000, "发现长事务")
				flag(v["lock_waiters"] > 0 && v["max_lock_wait_ms"] >= 1_000, "锁等待时间较长")
			},
		},
		metricTool{
			spec: ToolSpec{
				Name: "linux", Description: "Linux 负载、资源压力与设备耗时",
				Fields: []metric{
					{"cpu_cores", "逻辑 CPU", " 个", 0},
					{"load1_x100", "1 分钟负载", "", 0},
					{"cpu_some_pct", "CPU 压力", "%", 100},
					{"memory_some_pct", "内存压力", "%", 100},
					{"io_some_pct", "I/O 压力", "%", 100},
					{"disk_await_ms", "设备平均 I/O 耗时", "ms", 0},
				},
				Optional: true,
				Validate: func(v map[string]int) error {
					if v["cpu_cores"] == 0 {
						return errors.New("linux.cpu_cores 必须大于零")
					}
					return nil
				},
				Priority: func(p Plan, h History) int {
					return when(20, entryAlert(p, h) && h.get("host").Tool != "")
				},
			},
			check: func(v map[string]int, flag func(bool, string)) {
				flag(int64(v["load1_x100"]) >= 100*int64(v["cpu_cores"]), "1 分钟负载达到或超过逻辑 CPU 数")
				flag(v["cpu_some_pct"] >= 10, "CPU 调度压力升高")
				flag(v["memory_some_pct"] >= 10, "内存压力升高")
				flag(v["io_some_pct"] >= 10, "I/O 压力升高")
				flag(v["disk_await_ms"] >= 20, "设备平均 I/O 耗时偏高")
			},
		},
	}
}

// Redis 演示如何用独立类型实现 Tool。
type redisTool struct{}

func (redisTool) Spec() ToolSpec {
	return ToolSpec{
		Name: "redis", Description: "Redis 缓存", Optional: true,
		Fields:   []metric{{"memory_pct", "内存预算使用率", "%", 100}, {"hit_rate_pct", "缓存命中率", "%", 100}, {"connected_clients", "客户端连接", " 个", 0}},
		Priority: func(p Plan, h History) int { return when(80, h.has("api", "延迟升高")) },
	}
}

// 两个教学阈值相互独立。连接数缺少容量基线，仅作展示。
func (redisTool) Execute(v map[string]int) []string {
	memoryPct, hitRatePct := v["memory_pct"], v["hit_rate_pct"]
	var signals []string
	if memoryPct >= 90 {
		signals = append(signals, "Redis 内存使用率高")
	}
	if hitRatePct < 80 {
		signals = append(signals, "Redis 缓存命中率低")
	}
	return signals
}
