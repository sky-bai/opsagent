package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// Run 执行一次命令，调用方负责传入参数、输出与取消信号，并处理返回错误。
func Run(ctx context.Context, args []string, out io.Writer) error {
	return builtins.cli(ctx, args, out)
}

func (reg *Registry) cli(ctx context.Context, args []string, out io.Writer) error {
	if len(args) > 0 {
		switch args[0] {
		case "fleet":
			return fleetCLI(ctx, args[1:], out)
		case "casebook":
			return casebookCLI(ctx, args[1:], out)
		case "team":
			return reg.teamCLI(ctx, args[1:], out)
		case "experience":
			return experienceCLI(ctx, args[1:], out)
		case "skill":
			return skillCLI(ctx, args[1:], out)
		case "compare":
			return reg.compareCLI(ctx, args[1:], out, nil)
		case "replan":
			return reg.replanCLI(ctx, args[1:], out, nil)
		case "drill":
			return reg.drillCLI(ctx, args[1:], out)
		case "redact":
			return redactCLI(ctx, args[1:], out)
		case "tail":
			return tailCLI(ctx, args[1:], out)
		case "monitor":
			return reg.monitorCLI(ctx, args[1:], out)
		case "dashboard":
			return dashboardCLI(ctx, args[1:], out)
		case "sample":
			return reg.sampleCLI(ctx, args[1:], out)
		case "sample-linux":
			return sampleLinuxCLI(ctx, args[1:], out)
		case "explain-trace":
			return explainTraceCLI(ctx, args[1:], out)
		case "diagnose":
			return reg.diagnoseCLI(ctx, args[1:], out)
		case "collect":
			return reg.collectCLI(ctx, args[1:], out)
		case "context":
			return reg.contextCLI(ctx, args[1:], out)
		case "eval":
			return reg.evalCLI(ctx, args[1:], out)
		case "reflect":
			return reg.reflectCLI(ctx, args[1:], out, nil)
		case "rca":
			return reg.rcaCLI(ctx, args[1:], out, nil)
		case "trace-loop":
			return traceLoopCLI(ctx, args[1:], out, nil)
		case "loop":
			return reg.loopCLI(ctx, args[1:], out, nil)
		case deepSeek.command:
			return reg.cloudCLI(ctx, deepSeek, args[1:], out, nil)
		case ollamaCloud.command:
			return reg.cloudCLI(ctx, ollamaCloud, args[1:], out, nil)
		}
	}
	if len(args) > 0 && args[0] == "rerank" {
		return rerankCLI(ctx, args[1:], out)
	}
	if len(args) > 0 && args[0] == "hybrid" {
		return hybridCLI(ctx, args[1:], out)
	}
	if len(args) > 0 && args[0] == "knowledge" {
		return knowledgeCLI(ctx, args[1:], out)
	}
	if len(args) > 0 && args[0] == "chunk" {
		return chunkCLI(ctx, args[1:], out)
	}
	if len(args) > 0 && args[0] == "memory" {
		return reg.memoryCLI(ctx, args[1:], out)
	}
	flags := flag.NewFlagSet("ops-agent", flag.ContinueOnError)
	flags.SetOutput(out)
	flags.Usage = func() {
		fmt.Fprintln(out, "ops-agent [选项] 或 ops-agent memory save|recall|search|rag -h（离线复盘）")
		fmt.Fprintln(out, "opsagent fleet collect -h（VictoriaLogs 指纹汇总采集）")
		fmt.Fprintln(out, "opsagent fleet investigate -h（指纹追踪、只读工具调查与恢复复盘）")
		fmt.Fprintln(out, "opsagent fleet verify -h（离线验证既有预测并复盘排查质量）")
		fmt.Fprintln(out, "opsagent fleet daily -h（从窗口目录离线汇总故障日报）")
		fmt.Fprintln(out, "opsagent fleet -h（多服务日志关联与核查排序，默认离线，可选云端复核）")
		fmt.Fprintln(out, "opsagent casebook check|search|audit|learn -h（校验、检索、巡检或确认写入案例快照）")
		fmt.Fprintln(out, "ops-agent chunk -h（离线文档分块）")
		fmt.Fprintln(out, "ops-agent knowledge -h（离线元数据过滤）")
		fmt.Fprintln(out, "ops-agent hybrid -h（离线混合检索）")
		fmt.Fprintln(out, "ops-agent rerank -h（离线重排序）")
		fmt.Fprintln(out, "ops-agent team -h（离线对照单体与双专家共享取证）")
		fmt.Fprintln(out, "ops-agent experience -h（已确认经验与按需检索）")
		fmt.Fprintln(out, "ops-agent skill -h（缓存回源核实与模拟审批）")
		fmt.Fprintln(out, "ops-agent compare -h（同题比较取证策略，默认离线）")
		fmt.Fprintln(out, "ops-agent replan -h（动态排查计划，默认离线，-live 最多请求两次）")
		fmt.Fprintln(out, "ops-agent drill -h（离线回放从取证到复核的完整过程）")
		fmt.Fprintln(out, "opsagent diagnose -h（只读 Nginx、CRI、应用日志及同窗主机与数据库快照）")
		fmt.Fprintln(out, "opsagent explain-trace -h（离线核对单次请求的子调用覆盖和未覆盖时段）")
		fmt.Fprintln(out, "opsagent tail -h（按检查点增量汇总 CRI 或业务结果日志）")
		fmt.Fprintln(out, "opsagent monitor -h（定时采集、告警、诊断和通知）")
		fmt.Fprintln(out, "opsagent dashboard -h（本机只读历史控制台）")
		fmt.Fprintln(out, "opsagent sample -h（显式只读采样 MySQL、Redis、RabbitMQ）")
		fmt.Fprintln(out, "opsagent sample-linux -h（Linux 本机 CPU 和内存采样）")
		fmt.Fprintln(out, "opsagent redact -h（投影为仅含允许字段的 JSONL）")
		fmt.Fprintln(out, "ops-agent collect -h（本机模拟监控采集与排查）")
		fmt.Fprintln(out, "ops-agent context -h（离线比较初稿和复核的消息长度）")
		fmt.Fprintln(out, "ops-agent eval -h（离线评估复核结果）")
		fmt.Fprintln(out, "ops-agent reflect -h（离线反思，-live 最多两次请求）")
		fmt.Fprintln(out, "ops-agent rca -h（离线取证，-live 仅请求一次分析）")
		fmt.Fprintln(out, "ops-agent trace-loop -h（默认离线检查虚构链路，-live 最多请求两次）")
		fmt.Fprintln(out, "ops-agent loop [-functions|-rag] -h（默认离线多轮实验，-live 最多请求三次）")
		fmt.Fprintln(out, "ops-agent deepseek -h 或 ops-agent ollama-cloud -h（默认离线预览，-live 才会请求云端）")
		flags.PrintDefaults()
	}
	serve := flags.Bool("serve", false, "启动仅监听 127.0.0.1 的只读 HTTP 服务")
	db := flags.String("db", "", "仅用于 -serve，可选的本地任务库路径，默认仅内存")
	port := flags.Int("port", 8080, "HTTP 端口，仅用于 -serve，0 表示自动分配")
	name := flags.String("case", "", "内置演示场景，默认 slow")
	list := flags.Bool("list", false, "列出故障场景")
	var apiP95MS int
	bindAPIP95(flags, &apiP95MS)
	file := flags.String("file", "", "读取本地脱敏指标 JSON，离线分析")
	tools := flags.Bool("tools", false, "列出已注册工具及用途")
	tool := flags.String("tool", "", "只取一组指标，"+strings.Join(reg.names(), " / "))
	after := flags.String("after", "", "按给定顺序回放已读工具，例如 api,logs，输出下一步建议的 JSON，不执行建议")
	preview := flags.Bool("context", false, "仅内置 -after，离线查看已读证据与候选工具能返回的字段")
	budget := flags.Int("budget-bytes", 0, "仅 -context，限制紧凑 JSON 上下文的 UTF-8 字节数")
	variant := flags.String("prompt", "A", "仅内置 -after，A 原版或 B 连接池提示，不带 -model 时只预览")
	asJSON := flags.Bool("json", false, "输出 JSON 报告")
	alertModel := flags.String("alert-model", "", "仅 -serve，显式启用本机 Ollama 为告警选择工具")
	model := flags.String("model", "", "可选，本机 Ollama 模型名，仅支持内置场景")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("请使用 -h 查看参数")
	}
	var conflict bool
	var replay, experiment, limit bool
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "serve":
		case "port":
			conflict = conflict || !*serve
		case "db", "alert-model":
			conflict = conflict || !*serve || strings.TrimSpace(f.Value.String()) == ""
		case "prompt":
			experiment = true
			conflict = conflict || *serve
		case "budget-bytes":
			limit = true
			conflict = conflict || *serve
		case "after":
			replay = true
			conflict = conflict || *serve
		default:
			conflict = conflict || *serve
		}
	})
	if conflict {
		return errors.New("-serve 只能搭配 -port、-db、-alert-model，这些参数仅用于服务模式，路径和模型名不能为空")
	}
	if *serve {
		planner, err := reg.localPlanner(*alertModel)
		if err != nil {
			return err
		}
		if *port < 0 || *port > 65535 {
			return errors.New("端口需在 0 到 65535 之间")
		}
		return reg.serve(ctx, *port, *db, planner, out)
	}
	if limit && (!*preview || *budget <= 0) {
		return errors.New("-budget-bytes 只可搭配 -context，且必须为正整数")
	}
	if *preview && (!replay || *file != "" || *model != "" || experiment) {
		return errors.New("-context 仅用于内置 -after 离线回放，不能搭配 -file、-model 或 -prompt")
	}
	if experiment && (!replay || *file != "" || (*variant != "A" && *variant != "B")) {
		return errors.New("-prompt 仅支持内置 -after 回放，可选 A 或 B")
	}
	if replay && (*tools || *list || *tool != "" || *after == "") {
		return errors.New("-after 需要非空的工具顺序，不能与 -tool、-tools 或 -list 一起使用")
	}
	if apiP95MS != 0 {
		if *tools || *list || replay || *model != "" || *tool != "" && *tool != "api" {
			return errors.New("-api-p95-ms 仅用于离线 API 快照诊断或 -tool api")
		}
		reg = reg.withAPIP95(apiP95MS)
	}
	if *tools {
		for _, name := range reg.order {
			if _, err := fmt.Fprintf(out, "%s\t%s\n", name, reg.byName[name].Description); err != nil {
				return err
			}
		}
		return nil
	}
	if *list {
		_, err := fmt.Fprintln(out, strings.Join(cases(), "\n"))
		return err
	}
	if *file != "" && (*name != "" || *model != "") {
		return errors.New("-file 仅供离线分析，不能与 -case 或 -model 一起使用")
	}
	if *tool != "" && *model != "" {
		return errors.New("单工具查询无需模型")
	}
	var s Snapshot
	var err error
	var source string
	if *file != "" {
		f, e := os.Open(*file)
		if e != nil {
			return e
		}
		defer f.Close()
		s, err = reg.load(f)
		source = "本地快照"
	} else {
		if *name == "" {
			*name = "slow"
		}
		s, err = reg.example(*name)
		source = "模拟数据 " + *name
	}
	if err != nil {
		return err
	}
	if apiP95MS != 0 && s.Entry != "api" && *tool != "api" {
		return errors.New("-api-p95-ms 需要 api 入口")
	}
	if replay {
		planner, err := reg.replayPlanner(*model, *variant)
		if err != nil {
			return err
		}
		step, err := replayNext(ctx, s, strings.Split(*after, ","), planner)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if *preview {
			view, err := reg.previewContext(step.Observations, step.Allowed)
			if err != nil {
				return err
			}
			if limit {
				result, err := fitContext(view, *budget)
				if err != nil {
					return err
				}
				return json.NewEncoder(out).Encode(result)
			}
			return enc.Encode(view)
		}
		if experiment && planner == nil {
			if len(step.Allowed) < 2 {
				return enc.Encode(map[string]any{"messages": []chatMessage{}, "allowed": step.Allowed, "next": step.Next})
			}
			messages, err := reg.messages(*variant, step.Observations, step.Allowed)
			if err != nil {
				return err
			}
			return enc.Encode(map[string]any{"messages": messages})
		}
		return enc.Encode(step)
	}
	var r Report
	if *tool != "" {
		o, e := s.read(*tool)
		if e != nil {
			return e
		}
		r = report(s, History{o})
		r.Status = "仅查询单项指标"
		r.Findings = nil
		r.Planner = "单工具"
	} else {
		var choose Planner
		if *model != "" {
			choose = reg.ollama(*model, localChat)
		}
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		r, err = diagnose(ctx, s, choose)
		if err != nil {
			return err
		}
	}
	r.Source = source
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	_, err = fmt.Fprint(out, r.text(reg))
	return err
}
