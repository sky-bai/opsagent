package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/sky-bai/opsagent/pkg/applog"
	"github.com/sky-bai/opsagent/pkg/linuxhost"
	"github.com/sky-bai/opsagent/pkg/nginxlog"
	"github.com/sky-bai/opsagent/pkg/outcomes"
)

type evidenceFiles struct {
	app, host, db, mysql, redis string
	outcomes                    outcomeInput
}

type exportReport struct {
	nginxlog.Result
	Outcomes    *outcomeReport          `json:"outcomes,omitempty"`
	Application *applog.Result          `json:"application,omitempty"`
	Host        *linuxhost.SampleResult `json:"host,omitempty"`
	Samples     []sourceSample          `json:"samples,omitempty"`
	Database    []string                `json:"database_groups,omitempty"`
	Report      *Report                 `json:"report"`
	SkipReason  string                  `json:"skip_reason,omitempty"`
}

// Only typed aggregates enter the offline rules. The access log defines the
// comparison window. Never silently shift a supplemental source to fit it.
func (reg *Registry) diagnoseCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("diagnose", flag.ContinueOnError)
	source, path := "nginx", ""
	singleString(fs, &source, "source", "cri（单服务容器日志）、nginx（入口与可选补充证据）、app（单窗日志统计）、outcomes（业务结果）或 mysql、redis、rabbitmq（短采样文件）")
	singleString(fs, &path, "file", "单服务固定导出文件，最多 8 MiB（必填）")
	var opts nginxlog.Options
	var apiP95MS int
	bindAPIP95(fs, &apiP95MS)
	singleString(fs, &opts.Service, "service", "服务名，单独读取 Nginx 时默认 nginx，其他模式必填")
	bindLogFilter(fs, &opts)
	fs.DurationVar(&opts.Duration, "duration", 30*time.Minute, "每窗长度，1m 至 24h 的整分钟")
	end := fs.String("end", "", "当前窗截止时间（不含），RFC3339 整秒。默认最后一次匹配请求所在秒的下一秒")
	asJSON := fs.Bool("json", false, "输出汇总和离线诊断报告 JSON")
	var files evidenceFiles
	files.outcomes.bind(fs)
	fs.StringVar(&files.app, "app-log", "", "同服务的应用事件 JSONL")
	fs.StringVar(&files.host, "host-file", "", "当前窗内的 sample-linux 快照")
	fs.StringVar(&files.db, "db-snapshot", "", "同服务、同窗的 db 或 sql 快照（仅这些组）")
	fs.StringVar(&files.mysql, "mysql-file", "", "当前窗内的 MySQL 事务与锁等待短采样")
	fs.StringVar(&files.redis, "redis-file", "", "当前窗内的 Redis 短采样")
	if err := parseLocal(ctx, fs, args, out); err != nil {
		return err
	}
	usage := errors.New("请指定数据源和文件，联合排查、cri、app 和 outcomes 模式需指定服务名，详见 diagnose -h")
	if path == "" || apiP95MS != 0 && source != "nginx" && source != "cri" {
		return usage
	}
	if files.outcomes.log != "" && source != "nginx" ||
		files.outcomes.config != "" && source != "outcomes" && source != "cri" && files.outcomes.log == "" {
		return usage
	}
	if metricGroup(source) != "" {
		if opts.Service == "" || hasFlag(fs, "method", "route", "format", "duration", "end", "app-log", "host-file", "db-snapshot", "mysql-file", "redis-file") {
			return usage
		}
		return reg.diagnoseSample(ctx, path, source, opts.Service, *asJSON, out)
	}
	if hasFlag(fs, "end") {
		var err error
		opts.End, err = time.Parse(time.RFC3339, *end)
		if err != nil || opts.End.IsZero() || opts.End.Nanosecond() != 0 {
			return errors.New("-end 需带时区的 RFC3339 整秒时间")
		}
	}
	if source == "cri" {
		if opts.Service == "" || hasFlag(fs, "format", "app-log", "host-file", "db-snapshot", "mysql-file", "redis-file") {
			return usage
		}
		if err := files.outcomes.load(opts.Service); err != nil {
			return err
		}
		return diagnoseCRI(ctx, path, outcomes.CRIOptions{
			Options: outcomes.Options{Service: opts.Service, End: opts.End, Duration: opts.Duration, Mapping: files.outcomes.mapping},
			Route:   opts.Route, Method: opts.Method,
		}, apiP95MS, *asJSON, out)
	}
	if source == "app" || source == "outcomes" {
		if opts.Service == "" || hasFlag(fs, "method", "route", "format", "app-log", "host-file", "db-snapshot", "mysql-file", "redis-file") {
			return usage
		}
		if source == "outcomes" {
			files.outcomes.log = path
			if err := files.outcomes.load(opts.Service); err != nil {
				return err
			}
			return files.outcomes.diagnose(ctx, opts, *asJSON, out)
		}
		app, err := readEvents(ctx, path, opts)
		if err != nil {
			return err
		}
		if *asJSON {
			return json.NewEncoder(out).Encode(app)
		}
		_, err = fmt.Fprintf(out, "OpsAgent · %s · 应用日志 [%s, %s)\n%s\n", opts.Service, app.Start.Format(time.RFC3339), app.End.Format(time.RFC3339), eventSummary(app))
		return err
	}
	if source != "nginx" ||
		(hasFlag(fs, "app-log") && files.app == "") ||
		(hasFlag(fs, "host-file") && files.host == "") ||
		(hasFlag(fs, "mysql-file") && files.mysql == "") || (hasFlag(fs, "redis-file") && files.redis == "") ||
		(hasFlag(fs, "db-snapshot") && files.db == "") {
		return usage
	}
	if !hasFlag(fs, "service") && files == (evidenceFiles{}) {
		opts.Service = "nginx"
	}
	if opts.Service == "" {
		return usage
	}
	if err := files.outcomes.load(opts.Service); err != nil {
		return err
	}
	access, err := readExport(path, func(r io.Reader) (nginxlog.Result, error) { return nginxlog.Read(ctx, r, opts) })
	if err != nil {
		return err
	}
	reg = reg.withAPIP95(apiP95MS)
	response, err := reg.joinExports(ctx, opts, access, files)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(response)
	}
	return response.writeText(reg, out, opts.Service)
}

func eventSummary(a applog.Result) string {
	return fmt.Sprintf("应用事件 %d 条，连接等待超时 %d，上游错误 %d，消费失败 %d，其他 %d，窗外 %d。", a.Matched, a.PoolTimeouts, a.UpstreamErrors, a.ConsumerErrors, a.Other, a.Outside)
}

func readEvents(ctx context.Context, path string, opts nginxlog.Options) (applog.Result, error) {
	return readExport(path, func(r io.Reader) (applog.Result, error) {
		return applog.Read(ctx, r, applog.Options{Service: opts.Service, Duration: opts.Duration, End: opts.End})
	})
}

func (reg *Registry) joinExports(ctx context.Context, opts nginxlog.Options, access nginxlog.Result, files evidenceFiles) (exportReport, error) {
	response := exportReport{Result: access}
	window := access.Current
	snapshot := Snapshot{Service: opts.Service, Entry: "api", Start: window.Start, Minutes: int(opts.Duration / time.Minute), Signals: access.Signals()}
	sources := []string{"Nginx 访问日志"}
	opts.End = window.End
	if files.outcomes.log != "" {
		results, err := files.outcomes.read(ctx, opts)
		if err != nil {
			return exportReport{}, err
		}
		response.Outcomes = &results
		sources = append(sources, "业务结果")
	}
	if files.app != "" {
		app, err := readEvents(ctx, files.app, opts)
		if err != nil {
			return exportReport{}, fmt.Errorf("应用日志读取失败: %w", err)
		}
		response.Application = &app
		snapshot.Signals["logs"] = app.Signals()["logs"]
		sources = append(sources, "应用事件")
	}
	if files.host != "" {
		host, err := readExport(files.host, func(r io.Reader) (linuxhost.SampleResult, error) { return linuxhost.Read(ctx, r, opts.Service) })
		if err != nil {
			return exportReport{}, fmt.Errorf("主机快照读取失败: %w", err)
		}
		if host.Start.Before(window.Start) || !host.End.Before(window.End) {
			return exportReport{}, errors.New("主机采样起止时间必须都在当前窗内")
		}
		response.Host = &host
		snapshot.Signals["host"] = host.Signals()["host"]
		sources = append(sources, "Linux 采样")
	}
	if files.db != "" {
		db, err := readExport(files.db, reg.load)
		// The snapshot parser can name an invalid field. Do not expose input text.
		if err != nil || db.Service != opts.Service || db.Entry != "api" || db.Minutes != snapshot.Minutes || !db.Start.Equal(window.Start) || len(db.Signals) == 0 {
			return exportReport{}, errors.New("数据库快照无效，请核实服务、api 入口、当前窗口与指标")
		}
		for _, group := range []string{"db", "sql"} {
			if v, ok := db.Signals[group]; ok {
				snapshot.Signals[group] = v
				response.Database = append(response.Database, group)
			}
		}
		if len(response.Database) != len(db.Signals) {
			return exportReport{}, errors.New("数据库快照仅接受 db 和 sql 组，不能覆盖其他证据")
		}
		sources = append(sources, "数据库快照")
	}
	for _, file := range []struct{ source, path string }{{"mysql", files.mysql}, {"redis", files.redis}} {
		if file.path == "" {
			continue
		}
		s, err := reg.readSample(file.path, file.source, opts.Service)
		if err != nil {
			return exportReport{}, fmt.Errorf("%s 采样读取失败: %w", file.source, err)
		}
		if s.Start.Before(window.Start) || !s.End.Before(window.End) {
			return exportReport{}, errors.New("短采样起止时间必须都在当前窗内")
		}
		response.Samples = append(response.Samples, s)
		snapshot.Signals[file.source] = s.Metrics
		sources = append(sources, file.source+" 短采样")
	}
	if err := ctx.Err(); err != nil {
		return exportReport{}, err
	}
	if access.Previous.P95MS == 0 {
		response.SkipReason = "前窗 P95 为 0 ms，无法比较相对增幅。仅显示汇总，已跳过诊断。"
		return response, nil
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return exportReport{}, err
	}
	checked, err := reg.load(bytes.NewReader(raw))
	if err != nil {
		return exportReport{}, err
	}
	history, err := run(ctx, checked.plan(), checked.read, nil)
	if err != nil {
		return exportReport{}, err
	}
	if a := response.Outcomes; a != nil {
		history = append(history, Observation{Tool: "outcomes", Values: a.metrics(), Signals: a.Signals})
	}
	result := report(checked, history)
	result.Planner = "离线规则"
	result.Source = strings.Join(sources, " + ")
	response.Report = &result
	return response, nil
}

func (r exportReport) writeText(reg *Registry, out io.Writer, service string) error {
	var b bytes.Buffer
	if r.Report != nil {
		b.WriteString(r.Report.text(reg))
	} else {
		fmt.Fprintf(&b, "OpsAgent · %s · Nginx 访问日志\n%s\n", service, r.SkipReason)
	}
	fmt.Fprintf(&b, "\n日志共 %d 行，筛除 %d 行，窗外 %d 行。\n", r.Lines, r.Filtered, r.Outside)
	window := func(label string, w nginxlog.Window) {
		fmt.Fprintf(&b, "%s [%s, %s)  %d 次请求，5xx %d 次，P50 %d ms，P95 %d ms，P99 %d ms\n", label, w.Start.Format(time.RFC3339), w.End.Format(time.RFC3339), w.Requests, w.Errors5xx, w.P50MS, w.P95MS, w.P99MS)
	}
	window("前窗", r.Previous)
	window("当前窗", r.Current)
	if a := r.Outcomes; a != nil && r.Report == nil {
		fmt.Fprintln(&b, a.summary())
	}
	if a := r.Application; a != nil {
		fmt.Fprintln(&b, eventSummary(*a))
	}
	if h := r.Host; h != nil {
		fmt.Fprintf(&b, "Linux 短采样 %s 至 %s，CPU %d%%，内存 %d%%。\n", h.Start.Format(time.RFC3339Nano), h.End.Format(time.RFC3339Nano), h.CPUPercent, h.MemoryPercent)
	}
	for _, s := range r.Samples {
		fmt.Fprintf(&b, "%s 短采样 %s 至 %s，指标仅反映采样时段。\n", s.Source, s.Start.Format(time.RFC3339Nano), s.End.Format(time.RFC3339Nano))
	}
	if len(r.Database) > 0 {
		fmt.Fprintf(&b, "同窗数据库指标组 %s。\n", strings.Join(r.Database, ", "))
	}
	fmt.Fprintln(&b, "同窗证据无法单独确认根因。请核实导出完整性，并对照具体请求的链路。")
	_, err := b.WriteTo(out)
	return err
}
