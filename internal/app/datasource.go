package app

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

	"github.com/sky-bai/opsagent/internal/collection"
	"github.com/sky-bai/opsagent/pkg/provider"
)

// HTTP 适配器实现采集方需要的接口。协议细节保留在这里。
var _ provider.Provider = httpMetrics{}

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

func (p httpMetrics) Fetch(ctx context.Context, q provider.Query) (provider.Window, error) {
	params := url.Values{"service": {q.Service}, "start": {q.Start.Format(time.RFC3339)}, "end": {q.End.Format(time.RFC3339)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.endpoint+"?"+params.Encode(), nil)
	if err != nil {
		return provider.Window{}, errors.New("监控请求构造失败")
	}
	resp, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return provider.Window{}, ctx.Err()
		}
		return provider.Window{}, errors.New("监控接口不可用")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return provider.Window{}, fmt.Errorf("监控接口返回 HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxSnapshotBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return provider.Window{}, ctx.Err()
		}
		return provider.Window{}, errors.New("监控响应读取失败")
	}
	var w provider.Window
	if len(b) > maxSnapshotBytes || strictJSON(b, &w) != nil {
		return provider.Window{}, errors.New("监控响应无效或超过 64 KiB")
	}
	return w, nil
}

// ErrInvalidCollection indicates an invalid service, entry or time range.
var ErrInvalidCollection = errors.New("服务、采集时间、窗口长度或入口无效")

// CollectSnapshot shares the built-in registry and window checks with the CLI.
func CollectSnapshot(ctx context.Context, p provider.Provider, service, entry string, minutes int, at time.Time) (Snapshot, error) {
	s, err := builtins.collectSnapshot(ctx, p, service, entry, minutes, at)
	if errors.Is(err, collection.ErrInvalidQuery) {
		return Snapshot{}, ErrInvalidCollection
	}
	return s, err
}

// 从当前窗实际出现的指标组推导所需的前窗值，缺失与合法零值分别处理。
func (reg *Registry) collectSnapshot(ctx context.Context, p provider.Provider, service, entry string, minutes int, at time.Time) (Snapshot, error) {
	if !servicePattern.MatchString(service) || !reg.byName[entry].Entry {
		return Snapshot{}, ErrInvalidCollection
	}
	q, err := collection.Latest(service, minutes, at)
	if err != nil {
		return Snapshot{}, err
	}
	current, err := collection.Read(ctx, p, q)
	if err != nil {
		return Snapshot{}, fmt.Errorf("当前窗采集失败: %w", err)
	}
	s := Snapshot{Service: service, Entry: entry, Start: q.Start, Minutes: minutes, Signals: make(map[string]map[string]int)}
	var previous *provider.Window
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
				prev, err := collection.Read(ctx, p, collection.Previous(q))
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
