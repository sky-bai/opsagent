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

	"github.com/sky-bai/opsagent/pkg/mysqlstats"
	"github.com/sky-bai/opsagent/pkg/rabbitstats"
	"github.com/sky-bai/opsagent/pkg/redisstats"
)

// A short measurement cannot satisfy a historical provider.Query. Keep the
// actual observation bounds even when joining a larger access-log window.
type sourceSample struct {
	Service string         `json:"service"`
	Source  string         `json:"source"`
	Start   time.Time      `json:"start"`
	End     time.Time      `json:"end"`
	Metrics map[string]int `json:"metrics"`
}

func metricGroup(source string) string {
	switch source {
	case "mysql", "redis":
		return source
	case "rabbitmq":
		return "mq"
	}
	return ""
}

func (reg *Registry) validSample(s sourceSample) bool {
	group := metricGroup(s.Source)
	tool, ok := reg.byName[group]
	elapsed := s.End.Sub(s.Start)
	return ok && servicePattern.MatchString(s.Service) && !s.Start.IsZero() && elapsed > 0 &&
		elapsed <= time.Minute && (s.Source == "mysql" || elapsed >= 100*time.Millisecond) &&
		tool.validate(s.Metrics) == nil
}

func (reg *Registry) sampleCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("sample", flag.ContinueOnError)
	source := fs.String("source", "", "mysql、redis 或 rabbitmq，连接参数从 OPSAGENT_<来源>_* 读取")
	service := fs.String("service", "", "服务标签（必填），只用非敏感名称")
	live := fs.Bool("live", false, "明确允许一次只读联网采样（必填）")
	plain := fs.Bool("plain-loopback", false, "仅在回环 IP 测试时关闭 TLS")
	interval := fs.Duration("interval", time.Second, "两次读取间隔 100ms 至 30s，Redis 默认 1s，RabbitMQ 默认 10s，MySQL 不适用")
	limit := fs.Int64("memory-limit-bytes", 0, "仅当 Redis maxmemory 为 0 时使用的内存预算（字节）")
	if err := parseLocal(ctx, fs, args, out); err != nil {
		return err
	}
	if !*live || !servicePattern.MatchString(*service) || metricGroup(*source) == "" ||
		(*source == "mysql" && hasFlag(fs, "interval")) ||
		(hasFlag(fs, "memory-limit-bytes") && (*source != "redis" || *limit <= 0)) {
		return errors.New("请明确指定 --live、服务名与对应数据源的参数，详见 sample -h")
	}
	if *source == "rabbitmq" && !hasFlag(fs, "interval") {
		*interval = 10 * time.Second
	}
	sample, err := reg.sampleSource(ctx, *source, *service, *plain, *interval, *limit)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(sample)
}

func (reg *Registry) sampleSource(ctx context.Context, source, service string, plain bool, interval time.Duration, limit int64) (sourceSample, error) {
	prefix := "OPSAGENT_" + strings.ToUpper(source) + "_"
	env := func(key string) string { return os.Getenv(prefix + key) }
	addr, user, password := env("ADDR"), env("USER"), env("PASSWORD")
	if addr == "" {
		return sourceSample{}, errors.New("请设置 " + prefix + "ADDR（主机:端口）")
	}
	sample := sourceSample{Service: service, Source: source, Start: time.Now().UTC()}
	var err error
	switch source {
	case "mysql":
		sample.Metrics, err = mysqlstats.Read(ctx, mysqlstats.Config{Address: addr, User: user, Password: password, TLS: !plain})
	case "redis":
		sample.Metrics, err = redisstats.Read(ctx, redisstats.Config{Address: addr, User: user, Password: password, TLS: !plain, MemoryLimitBytes: limit}, interval)
	case "rabbitmq":
		vhost := env("VHOST")
		if vhost == "" {
			vhost = "/"
		}
		sample.Metrics, err = rabbitstats.Read(ctx, rabbitstats.Config{Address: addr, User: user, Password: password, TLS: !plain, VHost: vhost, Queue: env("QUEUE")}, interval)
	}
	sample.End = time.Now().UTC()
	if err != nil {
		return sourceSample{}, err
	}
	if err := ctx.Err(); err != nil {
		return sourceSample{}, err
	}
	if !reg.validSample(sample) {
		return sourceSample{}, errors.New("采样时间或指标超出范围")
	}
	return sample, nil
}

func (reg *Registry) readSample(path, source, service string) (sourceSample, error) {
	return readExport(path, func(r io.Reader) (sourceSample, error) {
		b, err := io.ReadAll(io.LimitReader(r, maxSnapshotBytes+1))
		var s sourceSample
		if err != nil || len(b) > maxSnapshotBytes || strictJSON(b, &s) != nil ||
			s.Source != source || s.Service != service || !reg.validSample(s) {
			return sourceSample{}, errors.New("短采样文件无效，请核实来源、服务、时间及指标，文件上限 64 KiB")
		}
		return s, nil
	})
}

func (reg *Registry) diagnoseSample(ctx context.Context, path, source, service string, asJSON bool, out io.Writer) error {
	s, err := reg.readSample(path, source, service)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	group := metricGroup(source)
	snap := Snapshot{registry: reg, Service: service, Entry: group, Start: s.Start, Signals: map[string]map[string]int{group: s.Metrics}}
	obs, err := snap.read(group)
	if err != nil {
		return err
	}
	r := report(snap, History{obs})
	r.Source = source + " 短采样"
	r.Planner = "单项离线规则"
	r.Window = s.Start.Format(time.RFC3339Nano) + " ～ " + s.End.Format(time.RFC3339Nano)
	if asJSON {
		return json.NewEncoder(out).Encode(r)
	}
	_, err = fmt.Fprint(out, r.text(reg))
	return err
}
