package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// WindowQuery 使用左闭右开区间。时间由采集方一次固定，各数据源不能自行滚动。
type WindowQuery struct {
	Service string    `json:"service"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
}

type MetricWindow struct {
	WindowQuery
	Metrics map[string]map[string]int `json:"metrics"`
}

// MetricsProvider 返回单个窗口的聚合值，前后窗如何比较交给采集方。
type MetricsProvider interface {
	Fetch(context.Context, WindowQuery) (MetricWindow, error)
}

type httpMetrics struct {
	endpoint string
	client   *http.Client
}

func newHTTPMetrics(endpoint string) httpMetrics {
	return httpMetrics{endpoint, &http.Client{
		Transport:     &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (p httpMetrics) Fetch(ctx context.Context, q WindowQuery) (MetricWindow, error) {
	params := url.Values{"service": {q.Service}, "start": {q.Start.Format(time.RFC3339)}, "end": {q.End.Format(time.RFC3339)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.endpoint+"?"+params.Encode(), nil)
	if err != nil {
		return MetricWindow{}, errors.New("监控请求构造失败")
	}
	resp, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return MetricWindow{}, ctx.Err()
		}
		return MetricWindow{}, errors.New("监控接口不可用")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return MetricWindow{}, fmt.Errorf("监控接口返回 HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxSnapshotBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return MetricWindow{}, ctx.Err()
		}
		return MetricWindow{}, errors.New("监控响应读取失败")
	}
	var w MetricWindow
	if len(b) > maxSnapshotBytes || strictJSON(b, &w) != nil {
		return MetricWindow{}, errors.New("监控响应无效或超过 64 KiB")
	}
	return w, nil
}

func readWindow(ctx context.Context, p MetricsProvider, q WindowQuery) (MetricWindow, error) {
	if err := ctx.Err(); err != nil {
		return MetricWindow{}, err
	}
	w, err := p.Fetch(ctx, q)
	if err != nil {
		return MetricWindow{}, err
	}
	if err := ctx.Err(); err != nil {
		return MetricWindow{}, err
	}
	if w.Service != q.Service || !w.Start.Equal(q.Start) || !w.End.Equal(q.End) || w.Metrics == nil {
		return MetricWindow{}, errors.New("监控响应的服务、时间窗口或指标集合与请求不符")
	}
	return w, nil
}

// 从当前窗实际出现的指标组推导所需的前窗值，缺失与合法零值分别处理。
func (reg *Registry) collectSnapshot(ctx context.Context, p MetricsProvider, service, entry string, minutes int, at time.Time) (Snapshot, error) {
	if !servicePattern.MatchString(service) || minutes < 1 || minutes > 1440 || at.IsZero() || !reg.byName[entry].Entry {
		return Snapshot{}, errors.New("服务、采集时间、窗口长度或入口无效")
	}
	span := time.Duration(minutes) * time.Minute
	end := at.UTC().Truncate(span)
	q := WindowQuery{service, end.Add(-span), end}
	current, err := readWindow(ctx, p, q)
	if err != nil {
		return Snapshot{}, fmt.Errorf("当前窗采集失败: %w", err)
	}
	s := Snapshot{Service: service, Entry: entry, Start: q.Start, Minutes: minutes, Signals: make(map[string]map[string]int)}
	var previous *MetricWindow
	for _, name := range reg.order {
		group, ok := current.Metrics[name]
		if !ok {
			continue
		}
		if len(group) == 0 {
			return Snapshot{}, fmt.Errorf("空指标组 %s", name)
		}
		values := maps.Clone(group)
		for key := range values {
			if strings.HasPrefix(key, "previous_") {
				return Snapshot{}, errors.New("当前窗不得自带前窗值")
			}
		}
		for _, f := range reg.byName[name].Fields {
			key, needed := strings.CutPrefix(f.key, "previous_")
			if !needed {
				continue
			}
			if previous == nil {
				prev, err := readWindow(ctx, p, WindowQuery{service, q.Start.Add(-span), q.Start})
				if err != nil {
					return Snapshot{}, fmt.Errorf("前窗采集失败: %w", err)
				}
				previous = &prev
			}
			n, ok := previous.Metrics[name][key]
			if !ok {
				return Snapshot{}, fmt.Errorf("前窗缺少 %s.%s，无法比较", name, key)
			}
			values[f.key] = n
		}
		s.Signals[name] = values
	}
	if len(s.Signals) != len(current.Metrics) {
		return Snapshot{}, errors.New("监控响应含未注册的指标组")
	}
	// 和 -file 共用字段范围、跨字段关系、快照大小等约束。
	raw, err := json.Marshal(s)
	if err != nil {
		return Snapshot{}, err
	}
	validated, err := reg.load(bytes.NewReader(raw))
	if err != nil {
		return Snapshot{}, err
	}
	return validated, nil
}
