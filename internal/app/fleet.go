package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

const fleetMaxBytes = 256 << 10

var errFleet = errors.New("请检查 fleet 汇总文件，要求 schema 1、带时区的整分钟起点、1–60 分钟窗口、1–256 个唯一服务以及 2–12 个对齐窗口，文件上限 256 KiB")

// Missing windows stay nil. An explicit window with zero lines is a
// successful observation and must remain distinguishable from missing input.
type fleetWindow struct {
	Lines   int `json:"lines"`
	Labeled int `json:"labeled"`
	Errors  int `json:"errors"`
}

func (w *fleetWindow) UnmarshalJSON(raw []byte) error {
	type counts fleetWindow
	c := counts{Lines: -1, Labeled: -1, Errors: -1}
	if decodePolicy(raw, &c) != nil || c.Errors < 0 || c.Errors > c.Labeled || c.Labeled > c.Lines || c.Lines > 1_000_000_000 {
		return errFleet
	}
	*w = fleetWindow(c)
	return nil
}

type fleetSeries struct {
	Service string         `json:"service"`
	Source  string         `json:"source"`
	Windows []*fleetWindow `json:"windows"`
}

type fleetExport struct {
	Schema   int           `json:"schema"`
	Start    time.Time     `json:"start"`
	Minutes  int           `json:"minutes"`
	Services []fleetSeries `json:"services"`
}

type fleetFinding struct {
	fleetSeries
	State     string `json:"state"`
	NextCheck string `json:"next_check"`
}

// Count services, not log rows. Errors can be observed even if only
// some rows have a usable severity, so WithErrors is independent of Full.
type fleetCoverage struct {
	Reported   int `json:"reported"`
	Nonempty   int `json:"nonempty"`
	Full       int `json:"fully_labeled"`
	WithErrors int `json:"with_errors"`
}

type fleetReport struct {
	Burst         *burstReport         `json:"burst,omitempty"`
	Collection    *terminalCollection  `json:"terminal_collection,omitempty"`
	Carry         []terminalCarry      `json:"terminal_carry,omitempty"`
	Incident      *fleetIncidentReview `json:"incident_review,omitempty"`
	Terminals     []terminalReport     `json:"terminals,omitempty"`
	noticeAdvice  *fleetProposal
	noticeCheck   *noticeDecision
	noticeChecks  []*noticeDecision
	Notification  *fleetNotice          `json:"notification,omitempty"`
	Changes       []fleetChange         `json:"changes,omitempty"`
	Patterns      []fleetPattern        `json:"patterns,omitempty"`
	Trends        []fleetTrend          `json:"trends,omitempty"`
	Proposal      *fleetProposal        `json:"proposal,omitempty"`
	Sites         []fleetSite           `json:"sites,omitempty"`
	Follow        *fleetFollow          `json:"follow,omitempty"`
	Clusters      []fleetCluster        `json:"clusters,omitempty"`
	Confidence    []fleetAssessment     `json:"confidence,omitempty"`
	BugReport     string                `json:"bug_report,omitempty"`
	Business      []fleetBusinessReview `json:"business,omitempty"`
	Traces        []fleetTraceReview    `json:"traces,omitempty"`
	Gaps          []fleetGap            `json:"gaps,omitempty"`
	Ranking       []fleetRank           `json:"ranking,omitempty"`
	Inventory     *fleetInventoryReport `json:"inventory,omitempty"`
	Outcomes      []fleetOutcomeSummary `json:"outcomes,omitempty"`
	Versions      []fleetVersion        `json:"versions,omitempty"`
	RequestChecks []fleetRequestCheck   `json:"request_checks,omitempty"`
	Repairs       []fleetRepair         `json:"repairs,omitempty"`
	Discovered    []fleetEdge           `json:"discovered,omitempty"`
	Locations     []fleetLocation       `json:"locations,omitempty"`
	History       []fleetRecall         `json:"history,omitempty"`
	Topology      []fleetDependency     `json:"topology,omitempty"`
	Investigation *fleetInvestigation   `json:"investigation,omitempty"`
	Correlations  []fleetCorrelation    `json:"correlations"`
	Priorities    []fleetPriority       `json:"priorities"`
	Diagnosis     fleetDiagnosis        `json:"diagnosis"`
	Coverage      []fleetCoverage       `json:"coverage"`
	Start         time.Time             `json:"start"`
	End           time.Time             `json:"end"`
	Minutes       int                   `json:"minutes"`
	RootCause     string                `json:"root_cause"`
	Counts        map[string]int        `json:"counts"`
	Services      []fleetFinding        `json:"services"`
}

func readFleet(r io.Reader) (fleetExport, error) {
	var data fleetExport
	raw, err := io.ReadAll(io.LimitReader(r, fleetMaxBytes+1))
	if err != nil || len(raw) > fleetMaxBytes || decodeLocalDocument(raw, &data, 5, true) != nil || data.Schema != 1 ||
		data.Start.IsZero() || !data.Start.Equal(data.Start.Truncate(time.Minute)) || data.Minutes < 1 || data.Minutes > 60 ||
		len(data.Services) < 1 || len(data.Services) > 256 {
		return fleetExport{}, errFleet
	}
	n := len(data.Services[0].Windows)
	if n < 2 || n > 12 || data.end().Year() > 9999 || data.Start.UTC().Year() < 1 {
		return fleetExport{}, errFleet
	}
	seen := make(map[string]bool, len(data.Services))
	for _, s := range data.Services {
		if len(s.Windows) != n || !servicePattern.MatchString(s.Service) || !servicePattern.MatchString(s.Source) || seen[s.Service] {
			return fleetExport{}, errFleet
		}
		seen[s.Service] = true
	}
	return data, nil
}

func (f fleetExport) end() time.Time {
	return f.Start.UTC().Add(time.Duration(f.Minutes*len(f.Services[0].Windows)) * time.Minute)
}

func (s fleetSeries) latestErrors() int {
	if w := s.Windows[len(s.Windows)-1]; w != nil {
		return w.Errors
	}
	return 0
}

var fleetOrder = []string{"recurring", "errors", "volume_drop", "missing", "empty", "unlabeled", "quiet"}

// Look back only through uninterrupted, fully labeled observations.
// A gap cannot turn two observations of errors into evidence of recurrence.
func (s fleetSeries) assess() (string, string) {
	n := len(s.Windows)
	last, prev := s.Windows[n-1], s.Windows[n-2]
	switch {
	case last == nil:
		return "missing", "核对该窗口的采集和导出状态，再检查服务。"
	case last.Errors > 0:
		if last.Labeled == last.Lines {
			for i := n - 2; i >= 0; i-- {
				w := s.Windows[i]
				if w == nil || w.Lines == 0 || w.Labeled != w.Lines {
					break
				}
				if w.Errors > 0 {
					if i < n-2 {
						return "recurring", "对照两次错误出现时的调用链与中间窗口的流量，核实是否为同一问题。"
					}
					break
				}
			}
		}
		return "errors", "按请求关联错误与处理结果，检查重复记录。"
	case prev != nil && prev.Errors > 0 && last.Lines <= prev.Lines/5:
		return "volume_drop", "未见错误且日志量下降至少 80%，先核对流量和采集连续性。"
	case last.Lines == 0:
		return "empty", "确认窗口内是否存在请求或定时任务。"
	case last.Labeled < last.Lines:
		return "unlabeled", "核对级别字段映射，缺少级别的行无法判断是否出错。"
	default:
		return "quiet", "本窗未见错误级别日志，结合业务结果和延迟核实。"
	}
}

func (f fleetExport) analyze() fleetReport {
	report := fleetReport{
		Start: f.Start.UTC(), End: f.end(), Minutes: f.Minutes, RootCause: "unknown",
		Coverage: make([]fleetCoverage, len(f.Services[0].Windows)), Counts: make(map[string]int),
	}
	for _, state := range fleetOrder {
		report.Counts[state] = 0
	}
	for _, s := range f.Services {
		for i, w := range s.Windows {
			if w == nil {
				continue
			}
			coverage := &report.Coverage[i]
			coverage.Reported++
			if w.Lines == 0 {
				continue
			}
			coverage.Nonempty++
			if w.Labeled == w.Lines {
				coverage.Full++
			}
			if w.Errors > 0 {
				coverage.WithErrors++
			}
		}
		state, check := s.assess()
		report.Counts[state]++
		report.Services = append(report.Services, fleetFinding{s, state, check})
	}
	slices.SortFunc(report.Services, func(a, b fleetFinding) int {
		return cmp.Or(cmp.Compare(slices.Index(fleetOrder, a.State), slices.Index(fleetOrder, b.State)), cmp.Compare(b.latestErrors(), a.latestErrors()), strings.Compare(a.Service, b.Service))
	})
	return report
}

func (r fleetReport) text(out io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s → %s  每窗 %d 分钟，共 %d 个服务，根因待核实。\n", r.Start.Format(time.RFC3339), r.End.Format(time.RFC3339), r.Minutes, len(r.Services))
	latest := r.Coverage[len(r.Coverage)-1]
	fmt.Fprintf(&b, "末窗有观测 %d 个，有日志 %d 个，级别完整 %d 个，有错误 %d 个。\n", latest.Reported, latest.Nonempty, latest.Full, latest.WithErrors)
	if r.Inventory != nil {
		r.Inventory.writeText(&b)
	}
	if v := r.Burst; v != nil {
		fmt.Fprintf(&b, "短窗分析（北京时间）%s · %s %s\n", v.Service, v.Status, v.Summary)
	}
	if v := r.Burst; v != nil && v.DatabasePlan != nil {
		fmt.Fprintf(&b, "证据范围 · %s\n验收 · %s\n", v.DatabasePlan.Coverage, v.DatabasePlan.Verify)
	}
	if r.Burst != nil {
		b.WriteString(r.Burst.Chain.text())
		b.WriteString(r.Burst.Code.text())
	}
	writeTerminalReports(&b, r.Terminals)
	r.writeIncident(&b)
	r.writeDiagnosis(&b)
	r.writeInvestigation(&b)
	r.writeRepairReview(&b)
	r.writeBusinessAnalysis(&b)
	for _, v := range r.Sites {
		v.writeText(&b)
	}
	if r.Follow != nil {
		r.Follow.writeText(&b)
	}
	for _, v := range r.Clusters {
		v.writeText(&b)
	}
	for _, v := range r.Confidence {
		v.writeText(&b)
	}
	if r.BugReport != "" {
		b.WriteString(r.BugReport)
	}
	for _, v := range r.Business {
		v.writeText(&b)
	}
	for _, v := range r.Traces {
		v.writeText(&b)
	}
	for _, v := range r.Gaps {
		v.writeText(&b)
	}
	b.WriteString("由早到晚显示错误行/带级别行/总行数，— 表示缺少观测。\n")
	for _, s := range r.Services {
		fmt.Fprintf(&b, "%s [%s] %s  ", s.Service, s.Source, s.State)
		for i, w := range s.Windows {
			if i > 0 {
				b.WriteString(" → ")
			}
			if w == nil {
				b.WriteString("—")
				continue
			}
			fmt.Fprintf(&b, "%d/%d/%d", w.Errors, w.Labeled, w.Lines)
		}
		fmt.Fprintf(&b, "\n  %s\n", s.NextCheck)
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func fleetCLI(ctx context.Context, args []string, out io.Writer) error {
	if len(args) > 0 && args[0] == "collect" {
		return collectCLI(ctx, args[1:], out)
	}
	if len(args) > 0 && args[0] == "investigate" {
		return investigateCLI(ctx, args[1:], out)
	}
	if len(args) > 0 && args[0] == "verify" {
		return fleetVerifyCLI(ctx, args[1:], out)
	}
	if len(args) > 0 && args[0] == "daily" {
		return fleetDailyCLI(ctx, args[1:], out)
	}
	fs := flag.NewFlagSet("fleet", flag.ContinueOnError)
	var noticeMode, noticePath, noticeEvidencePath, terminalPath string
	var collectorPath, historyPath, incidentMode string
	var noticeAdvicePath, auditDir string
	var burstConfigPath, burstFile, burstCollector string
	singleString(fs, &burstConfigPath, "burst-config", "短时延迟分析入口及同源依赖白名单")
	singleString(fs, &burstFile, "burst-file", "短窗离线聚合响应，与实时采集器互斥")
	singleString(fs, &burstCollector, "burst-collector", "可信 LogsQL 聚合采集器绝对路径，默认三次以内，启用接口及代码位置时最多六次，连续超时最多再读三次，业务分段最多再读两次")
	singleString(fs, &auditDir, "audit-dir", "可选的逐窗投递审计，需 --notify dingtalk 和已有的专用私有目录")
	singleString(fs, &noticeAdvicePath, "notice-advice", "同窗已审核模型候选文件，仅配合 --notify、--auto-review 和 --review off")
	singleString(fs, &collectorPath, "terminal-collector", "按末窗错误自动补查，指定可信本机程序绝对路径")
	singleString(fs, &historyPath, "terminal-history", "连续前 1–2 窗未完成尝试，与 --terminal-evidence 配合")
	singleString(fs, &incidentMode, "incident-review", "业务结果分级和根因候选：rules、preview、ollama-cloud")
	singleString(fs, &terminalPath, "terminal-evidence", "末窗匿名 RPC、业务码、设备回执与异步任务证据，仅供本地分析")
	singleString(fs, &noticeEvidencePath, "notice-evidence", "单服务或多服务末窗错误与业务结果汇总，仅用于通知前核查")
	singleString(fs, &noticeMode, "notify", "preview 离线预览，dingtalk 加签群机器人（默认关闭）")
	singleString(fs, &noticePath, "notify-state", "钉钉发送专用状态文件，每个输入流和群单独配置")
	var path string
	format := "json"
	review := "off"
	var inputs fleetInputs
	singleString(fs, &inputs.signals, "signals", "各窗业务分类、任务及重试统计 JSON")
	fs.BoolVar(&inputs.trends, "trends", false, "按服务列出跨窗趋势")
	fs.BoolVar(&inputs.propose, "hypotheses", false, "为业务异常组合一条可证伪假设，默认离线")
	fs.BoolVar(&inputs.auto, "auto-review", false, "仅达到异常门槛时复核，替代普通云端排序")
	fs.BoolVar(&inputs.adaptive, "adaptive", false, "自动云端复核按新增证据和严重程度延长重复信号的冷却")
	singleString(fs, &inputs.state, "review-state", "自动云端复核专用本地状态文件")
	followDepth := ""
	singleString(fs, &followDepth, "follow-depth", "递归补查深度 1–4，入口为第一层")
	singleString(fs, &inputs.followFile, "follow-file", "本地递归补查文件")
	singleString(fs, &inputs.followCollector, "follow-collector", "受信任的只读递归采集器绝对路径")
	singleString(fs, &inputs.events, "events", "全窗口匿名事件归并 JSON")
	fs.BoolVar(&inputs.sites, "sites", false, "从业务码常量定位候选返回位置")
	fs.BoolVar(&inputs.confidence, "confidence", false, "逐个假设评估证据强度和缺口")
	fs.BoolVar(&inputs.bug, "bug-report", false, "附加本地 Markdown 缺陷报告，包含证据和回归建议")
	singleString(fs, &inputs.changes, "changes", "代码关联的基线和发布时间 JSON，需 --deployments、--repo 与 --frames 或 --sites")
	singleString(fs, &inputs.deployments, "deployments", "末窗镜像和可选构建映射 JSON，与 --repo 一起使用")
	singleString(fs, &inputs.inventory, "inventory", "本地就绪身份与日志来源映射 JSON")
	singleString(fs, &inputs.traces, "traces", "末窗跨服务调用记录，需配合 --requests")
	singleString(fs, &inputs.requests, "requests", "末窗匿名请求与依赖事件 JSON")
	fs.BoolVar(&inputs.repair, "repair", false, "生成仅供人工审核的修改建议和回归测试，不写代码")
	rounds := "1"
	plan := "model-first"
	singleString(fs, &plan, "plan", "model-first（默认）或 evidence-first（先补证，再按命中服务数选择）")
	singleString(fs, &rounds, "rounds", "核查轮数 1–3，默认 1，需补证源，云端每轮至多一次付费请求")
	singleString(fs, &inputs.metadata, "discover", "本地环境键名和链路对端别名 JSON")
	singleString(fs, &inputs.frames, "frames", "末窗 Go 帧 JSON")
	singleString(fs, &inputs.repo, "repo", "与部署或栈帧对应的可信本地 Git 仓库根目录")
	singleString(fs, &inputs.book, "casebook", "已人工复核的历史案例库")
	singleString(fs, &inputs.environment, "environment", "案例检索范围，与 --casebook 一起使用")
	singleString(fs, &inputs.topology, "topology", "可选服务依赖映射文件")
	singleString(fs, &inputs.file, "evidence", "末窗补证 JSON，与 --collector 互斥")
	singleString(fs, &inputs.collector, "collector", "执行已审核的本机只读采集器（绝对路径，preview 不执行）")
	singleString(fs, &review, "review", "off（默认离线）、preview（离线预览）或 ollama-cloud（发送脱敏统计，默认最多一次付费 Max 请求）")
	singleString(fs, &path, "file", "本地多服务日志分窗统计 JSON，如 examples/fleet/windows.json")
	singleString(fs, &format, "format", "输出 json（默认）、text 或 markdown")
	if err := parseLocal(ctx, fs, args, out); err != nil {
		return err
	}
	if !slices.Contains([]string{"1", "2", "3"}, rounds) || plan != "model-first" && plan != "evidence-first" {
		return errors.New("请指定 --rounds 1、2 或 3，--plan model-first 或 evidence-first")
	}
	if inputs.adaptive && (!inputs.auto || review != "ollama-cloud") {
		return errors.New("--adaptive 需要 --auto-review、--review ollama-cloud 和 --review-state")
	}
	inputs.propose = inputs.propose || inputs.auto
	if inputs.state != "" && !inputs.auto || inputs.auto && review == "ollama-cloud" && inputs.state == "" {
		return errors.New("--review-state 仅供 --auto-review 使用，自动云端复核必须指定专用状态文件")
	}
	if inputs.propose && (rounds != "1" || plan != "model-first") {
		return errors.New("业务假设只复核一次，请省略 --rounds 和 --plan")
	}
	inputs.evidenceFirst = plan == "evidence-first"
	if (rounds != "1" || inputs.evidenceFirst) && inputs.file == "" && inputs.collector == "" {
		return errors.New("多轮核查或优先补证需要 --collector 或 --evidence")
	}
	if inputs.changes != "" && (inputs.deployments == "" || inputs.repo == "" || inputs.frames == "" && !inputs.sites) {
		return errors.New("--changes 需要 --deployments、--repo 和 --frames 或 --sites")
	}
	if inputs.sites && (inputs.requests == "" || inputs.repo == "") {
		return errors.New("--sites 需要 --requests 和 --repo")
	}
	if followDepth != "" || inputs.followCollector != "" || inputs.followFile != "" {
		if !slices.Contains([]string{"1", "2", "3", "4"}, followDepth) || (inputs.followFile == "") == (inputs.followCollector == "") || inputs.requests == "" || inputs.traces == "" {
			return errors.New("请提供 --requests、--traces、--follow-depth 1–4 和一种递归补查来源")
		}
		inputs.depth = int(followDepth[0] - '0')
	}
	if format == "markdown" {
		if review == "preview" {
			return errors.New("请使用 JSON 或 text 查看 --review preview")
		}
		inputs.bug = true
	}
	if inputs.traces != "" && inputs.requests == "" {
		return errors.New("请配合 --requests 使用 --traces")
	}
	if inputs.repo != "" && inputs.frames == "" && inputs.deployments == "" && inputs.requests == "" || inputs.deployments != "" && inputs.repo == "" {
		return errors.New("请配合 --frames、--requests 或 --deployments 使用 --repo，部署匹配需要指定仓库")
	}
	if (inputs.book == "") != (inputs.environment == "") {
		return errors.New("请同时指定 --casebook 与 --environment")
	}
	inputs.rounds = int(rounds[0] - '0')
	if review != "off" && review != "preview" && review != "ollama-cloud" {
		return errors.New("请指定 --review off、preview 或 ollama-cloud")
	}
	if inputs.file != "" && inputs.collector != "" || inputs.collector != "" && !validFleetCollector(inputs.collector) {
		return errFleetEvidence
	}
	if path == "" || format != "json" && format != "text" && format != "markdown" {
		return errors.New("请指定 fleet --file 文件路径，可选 --format json、text 或 markdown")
	}
	if auditDir != "" && (noticeMode != "dingtalk" || !privateCaseDir(auditDir)) {
		return errNoticeAudit
	}
	if noticeAdvicePath != "" && (noticeMode == "" || review != "off" || !inputs.auto) {
		return errors.New("--notice-advice 需配合 --notify、--auto-review 和 --review off")
	}
	if noticeEvidencePath != "" && noticeMode == "" {
		return errors.New("--notice-evidence 需配合 --notify 使用")
	}
	if collectorPath != "" && (terminalPath != "" || historyPath != "" || !validFleetCollector(collectorPath) || review == "preview" || noticeMode == "preview") {
		return errors.New("--terminal-collector 需可信可执行绝对路径，不能与末窗文件、历史文件或其他预览模式混用")
	}
	if historyPath != "" && terminalPath == "" {
		return errors.New("--terminal-history 需要 --terminal-evidence")
	}
	if incidentMode == "" && (collectorPath != "" || historyPath != "") {
		incidentMode = "rules"
	}
	if incidentMode == "preview" && (review == "ollama-cloud" || noticeMode == "dingtalk" || inputs.collector != "" || inputs.followCollector != "") {
		return errors.New("业务预览不可组合云端复核、真实通知或通用采集器")
	}
	if !slices.Contains([]string{"", "rules", "preview", "ollama-cloud"}, incidentMode) || incidentMode == "ollama-cloud" && (review != "off" || noticeMode != "" || inputs.collector != "" || inputs.followCollector != "") {
		return errors.New("业务复核可选 rules、preview 或 ollama-cloud，云端模式需关闭其他复核、通知和通用采集器")
	}
	send, err := fleetNoticeSender(noticeMode, noticePath, review, inputs)
	if err != nil {
		return err
	}
	data, err := readExport(path, readFleet)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	report := data.analyze()
	if burstConfigPath != "" || burstFile != "" || burstCollector != "" {
		if burstConfigPath == "" || (burstFile == "") == (burstCollector == "") || review != "off" || incidentMode != "" && incidentMode != "rules" {
			return errBurst
		}
		// Preview is offline. Never allow an old replay to page a real group.
		external := collectorPath != "" || inputs.collector != "" || inputs.followCollector != ""
		if external || burstCollector != "" && (!validFleetCollector(burstCollector) || noticeMode == "preview") || burstFile != "" && noticeMode == "dingtalk" {
			return errBurst
		}
		if noticeMode == "dingtalk" && time.Since(report.End) >= time.Duration(report.Minutes)*time.Minute {
			return errBurst
		}
		if err := report.runBurst(ctx, burstConfigPath, burstFile, burstCollector); err != nil {
			return err
		}
		if incidentMode == "" {
			incidentMode = "rules"
		}
	}
	var doc terminalDocument
	var carry []terminalCarry
	var collection *terminalCollection
	if terminalPath != "" {
		doc, err = report.readTerminals(terminalPath)
		if err != nil {
			return err
		}
		if historyPath != "" {
			carry, err = report.terminalHistory(historyPath, doc)
			if err != nil {
				return err
			}
		}
	} else if collectorPath != "" {
		var status terminalCollection
		doc, status = report.collectTerminals(ctx, collectorPath)
		collection = &status
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	var audit noticeAuditSummary
	query := fleetQuery(queryFleetCloud)
	if auditDir != "" {
		query = audit.meter(query)
	}
	if err := report.investigate(ctx, inputs, review, query); err != nil {
		return err
	}
	if report.Burst != nil {
		report.Burst.Code.resolve(ctx, inputs.repo, report.Versions)
		report.Burst.Chain.resolveStages(ctx, inputs.repo, report.Versions, report.Burst.Service, report.Burst.Code)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if noticeEvidencePath != "" {
		report.assessNotices(noticeEvidencePath)
	}
	if noticeAdvicePath != "" {
		report.applyNoticeAdvice(noticeAdvicePath)
	}
	// Raw terminal records never enter generic investigation or notifications.
	terminals := doc.summaries
	report.Collection, report.Carry = collection, carry
	if incidentMode != "" {
		report.Incident = report.reviewIncident(ctx, incidentMode, terminals, carry, query)
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	report.Terminals = terminals
	if b := report.Burst; b != nil && format == "markdown" {
		summary := b.Summary
		if summary == "" {
			summary = map[string]string{"unavailable": "耗时统计不足，无法判断。", "no_burst": "未达到短时突发阈值。", "not_triggered": "未触发短窗补查。"}[b.Status]
		}
		if v := b.DatabasePlan; v != nil {
			summary += "\n证据范围 · " + v.Coverage + "\n验收 · " + v.Verify
		}
		if b.Code != nil {
			summary += "\n" + b.Chain.text() + b.Code.text()
		}
		report.BugReport += "\n\n## 短窗分析（北京时间）\n\n" + b.Service + " · " + strings.ReplaceAll(summary, "\n", "  \n") + "\n"
	}
	if format == "markdown" && (len(terminals) > 0 || report.Incident != nil) {
		var b strings.Builder
		b.WriteString("\n\n## 业务结果与执行状态\n\n")
		writeTerminalReports(&b, terminals)
		report.writeIncident(&b)
		report.BugReport += b.String()
	}
	var deliveryErr error
	if noticeMode != "" {
		n, e := report.deliverNotice(ctx, noticePath, send)
		n.Check, n.Checks = report.noticeCheck, report.noticeChecks
		// No window was processed on an early state or lock failure.
		// A competing writer must still be able to record the real result.
		processed := e == nil || n.Status == "failed" || n.Status == "sent"
		if e != nil && n.Status == "" {
			n.Status = "failed"
		}
		report.Notification, deliveryErr = &n, e
		if processed && auditDir != "" {
			deliveryErr = errors.Join(deliveryErr, audit.save(auditDir, report))
		}
	}
	switch format {
	case "markdown":
		_, err = io.WriteString(out, report.BugReport)
	case "text":
		err = report.text(out)
	default:
		err = json.NewEncoder(out).Encode(report)
	}
	if n := report.Notification; n != nil && format != "json" && err == nil {
		_, err = fmt.Fprintf(out, "\n钉钉通知 %s · 新告警 %d · 恢复 %d\n", n.Status, n.Opened, n.Recovered)
		if err == nil && n.Check != nil {
			_, err = fmt.Fprintf(out, "核查 %s %s · 仅记录 %d · %s\n", n.Check.Service, n.Check.Reason, n.Suppressed, n.Check.Summary)
		}
		if err == nil && len(n.Checks) > 0 {
			_, err = fmt.Fprintf(out, "批量核查 %d · 仅记录 %d\\n", len(n.Checks), n.Suppressed)
			for _, d := range n.Checks {
				if err != nil {
					break
				}
				_, err = fmt.Fprintf(out, "核查 %s %s · %s\\n", d.Service, d.Reason, d.Summary)
			}
		}
		if err == nil && n.Preview != "" {
			_, err = fmt.Fprintln(out, n.Preview)
		}
	}
	if deliveryErr == nil {
		return err
	}
	return errors.Join(err, deliveryErr)
}
