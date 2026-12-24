// Package collection plans and validates read-only metric windows.
package collection

import (
	"context"
	"errors"
	"time"

	"github.com/sky-bai/opsagent/pkg/provider"
)

// ErrInvalidQuery identifies an invalid time or window size before fetching.
var ErrInvalidQuery = errors.New("服务、采集时间或窗口长度无效")

// Latest 固定最近已结束的 UTC 窗口。服务名格式与排查入口由调用方校验。
func Latest(service string, minutes int, at time.Time) (provider.Query, error) {
	if minutes < 1 || minutes > 1440 || at.IsZero() || service == "" {
		return provider.Query{}, ErrInvalidQuery
	}
	span := time.Duration(minutes) * time.Minute
	end := at.UTC().Truncate(span)
	return provider.Query{Service: service, Start: end.Add(-span), End: end}, nil
}

// Previous 返回同服务、等长且紧邻的前窗，不重新读时钟。
func Previous(q provider.Query) provider.Query {
	span := q.End.Sub(q.Start)
	return provider.Query{Service: q.Service, Start: q.Start.Add(-span), End: q.Start}
}

// Read 核对所有来源都应遵守的约束，字段范围由上层的指标注册表检查。
func Read(ctx context.Context, p provider.Provider, q provider.Query) (provider.Window, error) {
	if err := ctx.Err(); err != nil {
		return provider.Window{}, err
	}
	if q.Service == "" || q.Start.IsZero() || !q.Start.Before(q.End) {
		return provider.Window{}, errors.New("监控查询的服务或时间窗口无效")
	}
	w, err := p.Fetch(ctx, q)
	if err != nil {
		return provider.Window{}, err
	}
	if err := ctx.Err(); err != nil {
		return provider.Window{}, err
	}
	if w.Service != q.Service || !w.Start.Equal(q.Start) || !w.End.Equal(q.End) || w.Metrics == nil {
		return provider.Window{}, errors.New("监控响应的服务、时间窗口或指标集合与请求不符")
	}
	return w, nil
}
