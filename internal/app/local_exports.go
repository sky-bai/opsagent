package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"time"

	"github.com/sky-bai/opsagent/pkg/applog"
	"github.com/sky-bai/opsagent/pkg/linuxhost"
	"github.com/sky-bai/opsagent/pkg/nginxlog"
)

// Read only fixed exports. Never wrap filesystem errors containing private paths.
// Parsers enforce their own byte limits even when files grow during the read.
func readExport[T any](path string, parse func(io.Reader) (T, error)) (T, error) {
	var zero T
	invalid := errors.New("请提供可读的本地普通文件，不接受符号链接或设备")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return zero, invalid
	}
	if info.Size() > nginxlog.MaxBytes {
		return zero, errors.New("文件超过 8 MiB，请缩小导出范围")
	}
	f, err := os.Open(path)
	if err != nil {
		return zero, invalid
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return zero, invalid
	}
	result, err := parse(f)
	if err != nil {
		return zero, err
	}
	after, err := f.Stat()
	if err != nil || opened.Size() != after.Size() || !opened.ModTime().Equal(after.ModTime()) {
		return zero, errors.New("读取期间文件发生变化，请使用固定导出文件")
	}
	return result, nil
}

// Flag errors can contain credentials or local paths. Only show static help.
func parseLocal(ctx context.Context, fs *flag.FlagSet, args []string, out io.Writer) error {
	fs.SetOutput(io.Discard)
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		fs.SetOutput(out)
		fs.Usage()
		return err
	}
	if err != nil || fs.NArg() != 0 {
		return errors.New("参数无效，请查看 " + fs.Name() + " -h")
	}
	return ctx.Err()
}

// Source selection should never silently discard an earlier file or service.
func singleString(fs *flag.FlagSet, dest *string, name, usage string) {
	seen := false
	fs.Func(name, usage, func(s string) error {
		if seen || s == "" {
			return errors.New("expected one nonempty value")
		}
		seen = true
		*dest = s
		return nil
	})
}

func bindLogFilter(fs *flag.FlagSet, o *nginxlog.Options) {
	fs.StringVar(&o.Format, "format", "auto", "Nginx 格式 auto、json 或 combined，均需 request_time（秒）")
	singleString(fs, &o.Route, "route", "Nginx 或 CRI（精确匹配）路由模板，例如 /orders/:id，默认合并所有路径")
	singleString(fs, &o.Method, "method", "Nginx 或 CRI 大写 HTTP 方法，例如 GET，默认合并所有方法")
}

func hasFlag(fs *flag.FlagSet, names ...string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) {
		for _, name := range names {
			if f.Name == name {
				found = true
			}
		}
	})
	return found
}

func sampleLinuxCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("sample-linux", flag.ContinueOnError)
	service := fs.String("service", "", "采样所属的服务名（必填）")
	interval := fs.Duration("interval", time.Second, "两次读取 /proc/stat 的间隔（100ms 至 30s）")
	if err := parseLocal(ctx, fs, args, out); err != nil {
		return err
	}
	sample, err := linuxhost.Sample(ctx, *service, *interval)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(sample)
}

func redactCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("redact", flag.ContinueOnError)
	source := fs.String("source", "", "app 或 nginx（必填），输出 JSONL")
	path := fs.String("file", "", "输入文件（必填）。输出请使用新的文件，勿覆盖输入")
	var opts nginxlog.Options
	fs.StringVar(&opts.Service, "service", "", "应用日志的服务名（app 必填，会保留该标签）")
	bindLogFilter(fs, &opts)
	if err := parseLocal(ctx, fs, args, out); err != nil {
		return err
	}
	appInput := *source == "app" && opts.Service != "" && !hasFlag(fs, "format", "method", "route")
	nginxInput := *source == "nginx" && !hasFlag(fs, "service")
	if *path == "" || (!appInput && !nginxInput) {
		return errors.New("请指定文件和数据源，app 需指定服务名，过滤参数仅限 nginx，详见 redact -h")
	}
	// Wait for the file stability check before releasing even sanitized output.
	data, err := readExport(*path, func(r io.Reader) ([]byte, error) {
		var b bytes.Buffer
		var err error
		if *source == "app" {
			err = applog.Project(ctx, r, opts.Service, &b)
		} else {
			err = nginxlog.Project(ctx, r, opts, &b)
		}
		return b.Bytes(), err
	})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err = io.Copy(out, bytes.NewReader(data))
	return err
}
