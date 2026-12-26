package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sky-bai/opsagent/pkg/notify"
)

type monitorConfig struct {
	thinking                            string
	aiProvider                          string
	maxOutput                           int
	cri, method                         string
	outcomes                            outcomeInput
	service, history, nginx, app, route string
	sources                             []string
	every, window, cooldown             time.Duration
	plain, demo, once, ai               bool
	memory                              int64
	port, budget, apiP95MS              int
	notify                              notify.Config
}

func parseMonitor(ctx context.Context, args []string, out io.Writer) (monitorConfig, error) {
	fs := flag.NewFlagSet("monitor", flag.ContinueOnError)
	var c monitorConfig
	c.outcomes.bind(fs)
	bindAPIP95(fs, &c.apiP95MS)
	fs.BoolVar(&c.demo, "demo", false, "只用内置演练数据，禁止外发")
	live := fs.Bool("live", false, "允许读取已授权的实例或固定日志导出")
	singleString(fs, &c.cri, "cri-file", "单服务 CRI 固定导出，不能与其他日志源同用")
	singleString(fs, &c.method, "method", "CRI 请求方法（精确匹配）")
	singleString(fs, &c.service, "service", "非敏感服务标签，通知会包含此标签")
	sources := fs.String("sources", "", "逗号分隔 mysql,redis,rabbitmq,aliyun")
	singleString(fs, &c.nginx, "nginx-file", "最近两窗的 Nginx 固定导出，按整分钟对齐")
	singleString(fs, &c.route, "route", "可选 Nginx 或 CRI 路由模板")
	singleString(fs, &c.app, "app-log", "当前窗的应用事件固定导出")
	fs.DurationVar(&c.window, "window", 5*time.Minute, "单个日志窗口的时长（1m 至 24h 的整分钟）")
	fs.BoolVar(&c.plain, "plain-loopback", false, "仅 MySQL、Redis 和 RabbitMQ 回环 IP 允许明文")
	fs.Int64Var(&c.memory, "memory-limit-bytes", 0, "Redis 未设置 maxmemory 时的内存预算")
	fs.DurationVar(&c.every, "every", time.Minute, "每轮结束后等待时间，5s 至 24h")
	fs.DurationVar(&c.cooldown, "cooldown", 10*time.Minute, "相邻两次告警外发的最小间隔，1m 至 24h，恢复通知除外")
	fs.BoolVar(&c.once, "once", false, "仅检查一次，打印一行 JSON 后退出")
	fs.StringVar(&c.history, "history", "", "专用本地历史库，默认只在内存保留最近 100 条变更")
	fs.IntVar(&c.port, "dashboard", 0, "在 127.0.0.1 指定端口提供只读控制台，默认关闭")
	fs.BoolVar(&c.ai, "ai", false, "允许将异常聚合指标交给指定云端模型排序，可能计费")
	singleString(fs, &c.aiProvider, "ai-provider", "配合 --ai 选择 deepseek、openai 或 ollama-cloud（默认）")
	singleString(fs, &c.thinking, "ai-thinking", "Ollama Cloud 1214 的推理档位 off、low、high 或 max，显式选择 ollama-cloud 默认 max")
	fs.IntVar(&c.maxOutput, "ai-max-output-tokens", defaultRankTokens, "单次请求的输出 Token 上限（64 至 1024，开启推理时最多 4096）")
	fs.IntVar(&c.budget, "ai-budget", 3, "单次进程最多请求模型次数（1 至 100）")
	fs.StringVar(&c.notify.Channel, "notify", "", "允许发送摘要到 feishu、dingtalk 或 wecom")
	if err := parseLocal(ctx, fs, args, out); err != nil {
		return c, err
	}
	usage := errors.New("监控参数不匹配，请用 monitor --demo --once 或查看 monitor -h")
	if c.aiProvider == ollamaCloud.command && c.thinking == "" {
		c.thinking = "max"
	}
	if c.thinking != "" {
		if c.aiProvider != ollamaCloud.command || !slices.Contains([]string{"off", "low", "high", "max"}, c.thinking) {
			return c, usage
		}
		if c.thinking != "off" && !hasFlag(fs, "ai-max-output-tokens") {
			c.maxOutput = 4096
		}
	}
	if c.apiP95MS != 0 && c.nginx == "" && c.cri == "" || c.demo == *live || c.every < 5*time.Second || c.every > 24*time.Hour || c.cooldown < time.Minute || c.cooldown > 24*time.Hour ||
		c.window < time.Minute || c.window > 24*time.Hour || c.window%time.Minute != 0 ||
		(hasFlag(fs, "dashboard") && (c.port < 1 || c.port > 65535 || c.once)) || hasFlag(fs, "history") && c.history == "" ||
		c.maxOutput == 0 || !c.validRankConfig() || (!c.ai && hasFlag(fs, "ai-budget", "ai-provider", "ai-max-output-tokens")) {
		return c, usage
	}
	if c.demo {
		if hasFlag(fs, "sources", "cri-file", "method", "outcome-log", "outcome-map", "nginx-file", "route", "app-log", "window", "plain-loopback", "service", "memory-limit-bytes", "ai", "notify") {
			return c, usage
		}
		c.service = "orders-api"
		c.sources = []string{"api", "mysql", "redis"}
		return c, nil
	}
	if !servicePattern.MatchString(c.service) || hasFlag(fs, "sources") && *sources == "" ||
		c.cri != "" && hasFlag(fs, "nginx-file", "outcome-log", "app-log") ||
		c.method != "" && c.cri == "" ||
		c.route != "" && c.cri == "" && c.nginx == "" ||
		c.outcomes.config != "" && c.outcomes.log == "" && c.cri == "" ||
		hasFlag(fs, "window") && c.cri == "" && c.nginx == "" && c.app == "" && c.outcomes.log == "" {
		return c, usage
	}
	if *sources != "" {
		for _, s := range strings.Split(*sources, ",") {
			if (metricGroup(s) == "" && s != "aliyun") || slices.Contains(c.sources, s) {
				return c, usage
			}
			c.sources = append(c.sources, s)
		}
	}
	if c.plain && !slices.ContainsFunc(c.sources, func(s string) bool { return metricGroup(s) != "" }) ||
		hasFlag(fs, "memory-limit-bytes") && (!slices.Contains(c.sources, "redis") || c.memory <= 0) {
		return c, usage
	}
	if c.nginx != "" {
		c.sources = append(c.sources, "api")
	}
	if c.app != "" {
		c.sources = append(c.sources, "logs")
	}
	if c.outcomes.log != "" || c.cri != "" {
		if err := c.outcomes.load(c.service); err != nil {
			return c, err
		}
	}
	if c.cri != "" {
		if err := c.criOptions(time.Time{}).Validate(); err != nil {
			return c, err
		}
		c.sources = append(c.sources, "cri")
	} else if c.outcomes.log != "" {
		c.sources = append(c.sources, "outcomes")
	}
	if len(c.sources) == 0 {
		return c, usage
	}
	slices.Sort(c.sources)
	if c.ai {
		provider, ok := c.rankProvider()
		if !ok {
			return c, usage
		}
		if !validRankKey(os.Getenv(provider.keyEnv)) {
			return c, errors.New("启用云端分析需在进程环境配置 " + provider.keyEnv)
		}
	}
	if hasFlag(fs, "notify") {
		c.notify.Webhook = os.Getenv("OPSAGENT_NOTIFY_WEBHOOK")
		c.notify.Secret = os.Getenv("OPSAGENT_NOTIFY_SECRET")
		if err := notify.Validate(c.notify); err != nil {
			return c, err
		}
	}
	return c, nil
}

func (reg *Registry) monitorCLI(ctx context.Context, args []string, out io.Writer) error {
	c, err := parseMonitor(ctx, args, out)
	if err != nil {
		return err
	}
	scope := c.service + "/" + strings.Join(c.sources, ",") + c.outcomes.scope
	if c.cri != "" {
		scope += c.criScope()
	}
	if c.apiP95MS != 0 {
		reg = reg.withAPIP95(c.apiP95MS)
		scope += "/p95=" + strconv.Itoa(c.apiP95MS)
	}
	if c.demo {
		scope = "demo"
	}
	j, err := openJournal(c.history, scope, c.demo, false)
	if err != nil {
		return err
	}
	defer j.close()
	m := monitor{cfg: c, journal: j, reg: reg, send: notify.Send}
	run := func(ctx context.Context) error { return m.run(ctx, out) }
	if c.port != 0 {
		return j.serveDashboard(ctx, c.port, run)
	}
	return run(ctx)
}

// Wait after completion. A slow upstream never creates overlapping rounds.
func (m *monitor) run(ctx context.Context, out io.Writer) error {
	enc := json.NewEncoder(out)
	for round := 0; ctx.Err() == nil; round++ {
		samples, missing := m.collect(ctx, round)
		if ctx.Err() != nil {
			return nil
		}
		e, err := m.evaluate(ctx, time.Now().UTC(), samples, missing)
		if err != nil {
			return err
		}
		if err := enc.Encode(e); err != nil {
			return err
		}
		if m.cfg.once {
			if len(e.Missing) > 0 || e.NotifyStatus == "failed" {
				return errors.New("单轮监控未完整完成，请检查 missing 与 notify_status")
			}
			return nil
		}
		wait := time.NewTimer(m.cfg.every)
		select {
		case <-ctx.Done():
			wait.Stop()
			return nil
		case <-wait.C:
		}
	}
	return nil
}
