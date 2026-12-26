package app

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"github.com/sky-bai/opsagent/pkg/aliyuncms"
	"github.com/sky-bai/opsagent/pkg/nginxlog"
)

// At most one reader per named source. Preserve configured order regardless of
// network latency. Only the log readers share an interval. Keep cloud timestamps.
func (m *monitor) collect(ctx context.Context, round int) ([]sourceSample, []string) {
	now := time.Now().UTC()
	if m.cfg.demo {
		return demoSamples(now, round)
	}
	end := now.Truncate(time.Minute)
	samples := make([]sourceSample, len(m.cfg.sources))
	var wg sync.WaitGroup
	for i, source := range m.cfg.sources {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := m.readSource(ctx, source, end)
			if err == nil {
				samples[i] = s
			}
		}()
	}
	wg.Wait()
	var missing []string
	valid := samples[:0]
	for i, s := range samples {
		if s.Source == "" {
			missing = append(missing, m.cfg.sources[i])
			continue
		}
		valid = append(valid, s)
	}
	return valid, missing
}

func (m *monitor) readSource(ctx context.Context, source string, end time.Time) (sourceSample, error) {
	c := m.cfg
	s := sourceSample{Source: source, Service: c.service, Start: end.Add(-c.window), End: end}
	opts := nginxlog.Options{Service: c.service, Format: "auto", Duration: c.window, End: end, Route: c.route}
	switch source {
	case "api":
		a, err := readExport(c.nginx, func(r io.Reader) (nginxlog.Result, error) { return nginxlog.Read(ctx, r, opts) })
		if err != nil {
			return s, err
		}
		s.Metrics = a.Signals()["api"]
	case "cri":
		a, err := criExport(ctx, c.cri, c.criOptions(end), c.apiP95MS)
		if err != nil {
			return s, err
		}
		s.Metrics = a.metrics()
		return s, nil
	case "outcomes":
		a, err := c.outcomes.read(ctx, opts)
		if err != nil {
			return s, err
		}
		s.Metrics = a.metrics()
		return s, nil
	case "logs":
		a, err := readEvents(ctx, c.app, opts)
		if err != nil {
			return s, err
		}
		s.Metrics = a.Signals()["logs"]
	case "aliyun":
		env := func(name string) string { return os.Getenv("OPSAGENT_ALIYUN_" + name) }
		data, err := aliyuncms.ReadSample(ctx, aliyuncms.Config{Region: env("REGION"), InstanceID: env("INSTANCE_ID"), AccessKeyID: env("ACCESS_KEY_ID"), AccessKeySecret: env("ACCESS_KEY_SECRET"), SecurityToken: env("SECURITY_TOKEN")})
		if err != nil {
			return s, err
		}
		s.Start, s.End, s.Metrics = data.Timestamp, data.Timestamp, data.Metrics
		return s, nil
	default:
		interval := time.Second
		if source == "rabbitmq" {
			interval = 10 * time.Second
		}
		return m.reg.sampleSource(ctx, source, c.service, c.plain, interval, c.memory)
	}
	if m.reg.byName[source].validate(s.Metrics) != nil {
		return s, errors.New("日志指标不完整")
	}
	return s, nil
}

// The second round repeats a failure, the third loses a source, and the
// fourth is fully healthy. No environment variables, network or real files.
func demoSamples(now time.Time, round int) ([]sourceSample, []string) {
	phase := round % 4
	sample := func(name string, d time.Duration, values map[string]int) sourceSample {
		return sourceSample{Source: name, Service: "orders-api", Start: now.Add(-d), End: now, Metrics: values}
	}
	api := sample("api", 5*time.Minute, map[string]int{"p95_ms": 3200, "previous_p95_ms": 120, "requests": 10000, "errors_5xx": 35})
	db := sample("mysql", 20*time.Millisecond, map[string]int{"oldest_trx_ms": 92000, "lock_waiters": 7, "max_lock_wait_ms": 4000})
	cache := sample("redis", time.Second, map[string]int{"hit_rate_pct": 67, "memory_pct": 76, "connected_clients": 50})
	if phase >= 2 {
		api.Metrics["p95_ms"] = 130
		cache.Metrics["hit_rate_pct"] = 98
		if phase == 2 {
			return []sourceSample{api, cache}, []string{"mysql"}
		}
		db.Metrics = map[string]int{"oldest_trx_ms": 2000, "lock_waiters": 0, "max_lock_wait_ms": 0}
	}
	return []sourceSample{api, db, cache}, nil
}
