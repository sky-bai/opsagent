package collection_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sky-bai/opsagent/internal/collection"
	"github.com/sky-bai/opsagent/pkg/provider"
)

// 以使用方视角验证公开给模块内部的最小接口，不需要启动 HTTP。
type sourceFunc func(context.Context, provider.Query) (provider.Window, error)

func (f sourceFunc) Fetch(ctx context.Context, q provider.Query) (provider.Window, error) {
	return f(ctx, q)
}

func TestWindows(t *testing.T) {
	boundary := time.Date(2026, 1, 9, 0, 0, 0, 0, time.UTC)
	for _, at := range []time.Time{boundary, boundary.Add(15*time.Minute - time.Nanosecond)} {
		q, err := collection.Latest("orders", 15, at)
		if err != nil || !q.End.Equal(boundary) {
			t.Fatal(q, err)
		}
		prev := collection.Previous(q)
		if prev.Service != q.Service || !prev.End.Equal(q.Start) || !prev.Start.Equal(boundary.Add(-30*time.Minute)) {
			t.Fatal(q, prev)
		}
	}
	for _, n := range []int{-1, 0, 1441} {
		if _, err := collection.Latest("orders", n, boundary); err == nil {
			t.Fatal(n)
		}
	}
}

func TestRead(t *testing.T) {
	q, err := collection.Latest("orders", 15, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"ok", "missing", "other", "skew", "cancel_before", "cancel_during", "failure"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "cancel_before" {
				cancel()
			}
			failure := errors.New("unavailable")
			p := sourceFunc(func(_ context.Context, query provider.Query) (provider.Window, error) {
				if query != q || mode == "cancel_before" {
					t.Fatal("unexpected fetch", query)
				}
				w := provider.Window{Query: query, Metrics: map[string]map[string]int{}}
				switch mode {
				case "missing":
					w.Metrics = nil
				case "other":
					w.Service = "other"
				case "skew":
					w.Start = w.Start.Add(time.Second)
				case "cancel_during":
					cancel()
				case "failure":
					return w, failure
				}
				return w, nil
			})
			w, err := collection.Read(ctx, p, q)
			if mode == "ok" {
				if err != nil || w.Query != q || w.Metrics == nil {
					t.Fatal(w, err)
				}
				return
			}
			if err == nil || w.Metrics != nil {
				t.Fatal(w, err)
			}
			if mode == "failure" && !errors.Is(err, failure) {
				t.Fatal(err)
			}
			if ctx.Err() != nil && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
}

func TestInvalidQueryDoesNotFetch(t *testing.T) {
	p := sourceFunc(func(context.Context, provider.Query) (provider.Window, error) {
		t.Fatal("invalid query reached provider")
		return provider.Window{}, nil
	})
	now := time.Now()
	for _, q := range []provider.Query{
		{Start: now, End: now.Add(time.Minute)},
		{Service: "orders", End: now},
		{Service: "orders", Start: now, End: now},
		{Service: "orders", Start: now, End: now.Add(-time.Minute)},
	} {
		if _, err := collection.Read(context.Background(), p, q); err == nil {
			t.Fatal(q)
		}
	}
}
