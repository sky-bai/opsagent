// Package collection defines the single-window contract for read-only metric sources.
package collection

import (
	"context"
	"errors"
	"time"
)

// Query 使用左闭右开区间。时间由采集方一次固定，各数据源不能自行滚动。
type Query struct {
	Service string    `json:"service"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
}

// Window 携带来源实际返回的时间区间和指标组。
type Window struct {
	Query
	Metrics map[string]map[string]int `json:"metrics"`
}

// Provider 返回单个窗口的聚合值，前后窗如何比较交给采集方。
type Provider interface {
	Fetch(context.Context, Query) (Window, error)
}

// Latest 固定最近已结束的 UTC 窗口。服务名格式与排查入口由调用方校验。
func Latest(service string, minutes int, at time.Time) (Query, error) {
	if minutes < 1 || minutes > 1440 || at.IsZero() || service == "" {
		return Query{}, errors.New("服务、采集时间或窗口长度无效")
	}
	span := time.Duration(minutes) * time.Minute
	end := at.UTC().Truncate(span)
	return Query{Service: service, Start: end.Add(-span), End: end}, nil
}

// Previous 返回同服务、等长且紧邻的前窗，不重新读时钟。
func (q Query) Previous() Query {
	span := q.End.Sub(q.Start)
	return Query{Service: q.Service, Start: q.Start.Add(-span), End: q.Start}
}

// Read 核对所有来源都应遵守的约束，字段范围由上层的指标注册表检查。
func Read(ctx context.Context, p Provider, q Query) (Window, error) {
	if err := ctx.Err(); err != nil {
		return Window{}, err
	}
	if q.Service == "" || q.Start.IsZero() || !q.Start.Before(q.End) {
		return Window{}, errors.New("监控查询的服务或时间窗口无效")
	}
	w, err := p.Fetch(ctx, q)
	if err != nil {
		return Window{}, err
	}
	if err := ctx.Err(); err != nil {
		return Window{}, err
	}
	if w.Service != q.Service || !w.Start.Equal(q.Start) || !w.End.Equal(q.End) || w.Metrics == nil {
		return Window{}, errors.New("监控响应的服务、时间窗口或指标集合与请求不符")
	}
	return w, nil
}
