package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/sky-bai/opsagent/pkg/nginxlog"
)

// diagnoseCLI only passes aggregates into the offline rules. No request path,
// raw log line or file name belongs in a diagnostic or an error.
func (reg *Registry) diagnoseCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("diagnose", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // flag errors can echo sensitive user input.
	source := fs.String("source", "nginx", "数据源，仅支持 nginx")
	path := fs.String("file", "", "单服务、固定的本地普通文件，最大 8 MiB（必填）")
	var opts nginxlog.Options
	fs.StringVar(&opts.Service, "service", "nginx", "报告使用的服务名，不能用于筛选多服务日志")
	fs.StringVar(&opts.Format, "format", "auto", "auto、json 或 combined，均需 request_time（秒）")
	fs.StringVar(&opts.Route, "route", "", "路由模板，例如 /orders/:id。默认合并所有路径")
	fs.StringVar(&opts.Method, "method", "", "大写 HTTP 方法，例如 GET。默认合并所有方法")
	fs.DurationVar(&opts.Duration, "duration", 30*time.Minute, "每个窗口长度，1m 至 24h 的整分钟")
	end := fs.String("end", "", "当前窗截止时间（不含），RFC3339 整秒。默认最后一次匹配请求所在秒的下一秒")
	asJSON := fs.Bool("json", false, "输出两窗汇总和离线诊断报告 JSON")
	usage := errors.New("请使用 diagnose -source nginx -file 文件，详见 diagnose -h")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(out)
			fs.Usage()
			return err
		}
		return usage
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if fs.NArg() != 0 || *source != "nginx" || *path == "" {
		return usage
	}
	if *end != "" {
		var err error
		opts.End, err = time.Parse(time.RFC3339, *end)
		if err != nil || opts.End.IsZero() {
			return errors.New("-end 需带时区的 RFC3339 整秒时间")
		}
	}
	result, err := readNginxExport(ctx, *path, opts)
	if err != nil {
		return err
	}
	var report *Report
	const noBaseline = "前窗 P95 为 0 ms，无法比较相对增幅。仅显示汇总，已跳过诊断。"
	if result.Previous.P95MS > 0 {
		r, err := reg.nginxReport(ctx, opts, result)
		if err != nil {
			return err
		}
		report = &r
	}
	if *asJSON {
		response := struct {
			nginxlog.Result
			Report     *Report `json:"report"`
			SkipReason string  `json:"skip_reason,omitempty"`
		}{Result: result, Report: report}
		if report == nil {
			response.SkipReason = noBaseline
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(response)
	}
	diagnosis := fmt.Sprintf("OpsAgent · %s · Nginx 访问日志\n%s\n", opts.Service, noBaseline)
	if report != nil {
		diagnosis = report.text(reg)
	}
	var text bytes.Buffer
	fmt.Fprintf(&text, "%s\n日志共 %d 行，筛除 %d 行，窗外 %d 行。\n", diagnosis, result.Lines, result.Filtered, result.Outside)
	window := func(label string, w nginxlog.Window) {
		fmt.Fprintf(&text, "%s [%s, %s)  %d 次请求，5xx %d 次，P95 %d ms\n",
			label, w.Start.Format(time.RFC3339), w.End.Format(time.RFC3339), w.Requests, w.Errors5xx, w.P95MS)
	}
	window("前窗", result.Previous)
	window("当前窗", result.Current)
	fmt.Fprintln(&text, "仅依据访问日志，无法确认根因。请核实两窗日志是否完整，并对照同一时段的请求链路。")
	_, err = text.WriteTo(out)
	return err
}

func (reg *Registry) nginxReport(ctx context.Context, opts nginxlog.Options, result nginxlog.Result) (Report, error) {
	// Reuse -file validation without rounding the selected window to a UTC boundary.
	raw, err := json.Marshal(Snapshot{
		Service: opts.Service, Entry: "api", Start: result.Current.Start,
		Minutes: int(opts.Duration / time.Minute), Signals: result.Signals(),
	})
	if err != nil {
		return Report{}, err
	}
	snapshot, err := reg.load(bytes.NewReader(raw))
	if err != nil {
		return Report{}, err
	}
	report, err := diagnose(ctx, snapshot, nil)
	if err != nil {
		return Report{}, err
	}
	report.Source = "Nginx 访问日志"
	return report, nil
}

func readNginxExport(ctx context.Context, path string, opts nginxlog.Options) (nginxlog.Result, error) {
	invalid := errors.New("请提供可读的本地普通文件，不接受符号链接或设备")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nginxlog.Result{}, invalid
	}
	if info.Size() > nginxlog.MaxBytes {
		return nginxlog.Result{}, errors.New("日志文件超过 8 MiB，请缩小导出范围")
	}
	f, err := os.Open(path)
	if err != nil {
		return nginxlog.Result{}, invalid
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nginxlog.Result{}, invalid
	}
	result, err := nginxlog.Read(ctx, f, opts)
	if err != nil {
		return nginxlog.Result{}, err
	}
	after, err := f.Stat()
	if err != nil || opened.Size() != after.Size() || !opened.ModTime().Equal(after.ModTime()) {
		return nginxlog.Result{}, errors.New("读取期间日志发生变化，请使用固定导出文件")
	}
	return result, nil
}
