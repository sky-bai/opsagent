package sdk_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/sky-bai/opsagent/pkg/provider"
	"github.com/sky-bai/opsagent/pkg/sdk"
)

type fetchFunc func(context.Context, provider.Query) (provider.Window, error)

func (f fetchFunc) Fetch(ctx context.Context, q provider.Query) (provider.Window, error) {
	return f(ctx, q)
}

func collectRequest() sdk.CollectionRequest {
	return sdk.CollectionRequest{Provider: "primary", Service: "orders-api", Entry: "api", Minutes: 15, At: time.Date(2026, 1, 8, 14, 17, 9, 0, time.FixedZone("UTC+8", 8*3600))}
}

func registered(t *testing.T, p provider.Provider) *sdk.Client {
	t.Helper()
	c, err := sdk.New().WithProvider("primary", p)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func reject(t *testing.T, ctx context.Context, c *sdk.Client, req sdk.CollectionRequest, want error) {
	t.Helper()
	got, err := c.Collect(ctx, req)
	if !errors.Is(err, want) || err.Error() != want.Error() || !reflect.DeepEqual(got, sdk.Snapshot{}) {
		t.Fatalf("got %+v, %v, want zero and %v", got, err, want)
	}
}

func TestCollectWindows(t *testing.T) {
	ctx := context.Background()
	req := collectRequest()
	start := time.Date(2026, 1, 8, 6, 0, 0, 0, time.UTC)
	span := 15 * time.Minute
	current := provider.Query{Service: req.Service, Start: start, End: start.Add(span)}
	previous := provider.Query{Service: req.Service, Start: start.Add(-span), End: start}
	var calls []provider.Query
	m := map[string]map[string]int{"api": {"p95_ms": 3200, "requests": 10, "errors_5xx": 0}, "sql": {"count": 156, "max_ms": 2750}}
	c := registered(t, fetchFunc(func(_ context.Context, q provider.Query) (provider.Window, error) {
		calls = append(calls, q)
		if q == current {
			return provider.Window{Query: q, Metrics: m}, nil
		}
		return provider.Window{Query: q, Metrics: map[string]map[string]int{"api": {"p95_ms": 120}, "sql": {"count": 0}}}, nil
	}))
	s, err := c.Collect(ctx, req)
	if err != nil || !slices.Equal(calls, []provider.Query{current, previous}) || s.Start != start || s.Signals["api"]["previous_p95_ms"] != 120 {
		t.Fatal(calls, s, err)
	}
	if n, ok := s.Signals["sql"]["previous_count"]; !ok || n != 0 {
		t.Fatal(s)
	}
	s.Signals["api"]["requests"] = 0
	if m["api"]["requests"] != 10 || len(m["api"]) != 3 {
		t.Fatal("aliased provider map")
	}
	calls = nil
	req.Entry = "network"
	m = map[string]map[string]int{"network": {"egress_mbps": 975, "limit_mbps": 1000, "loss_pct": 3, "rtt_ms": 210}}
	if _, err = c.Collect(ctx, req); err != nil || !slices.Equal(calls, []provider.Query{current}) {
		t.Fatal(calls, err)
	}
}

func TestCollectReject(t *testing.T) {
	for _, tc := range []struct {
		mode  string
		calls int
		want  error
	}{
		{"wrong_service", 1, sdk.ErrInvalidWindow}, {"skew", 1, sdk.ErrInvalidWindow},
		{"nil_metrics", 1, sdk.ErrInvalidWindow}, {"injected", 1, sdk.ErrInvalidWindow},
		{"wrong_previous", 2, sdk.ErrInvalidWindow}, {"no_baseline", 2, sdk.ErrInvalidWindow},
		{"invalid_values", 2, sdk.ErrInvalidWindow}, {"failure", 1, sdk.ErrFetch},
		{"previous_failure", 2, sdk.ErrFetch}, {"cancel_during", 1, context.Canceled},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			c := registered(t, fetchFunc(func(_ context.Context, q provider.Query) (provider.Window, error) {
				calls++
				w := provider.Window{Query: q, Metrics: map[string]map[string]int{"api": {"p95_ms": 100, "requests": 1, "errors_5xx": 0}}}
				switch tc.mode {
				case "wrong_service":
					w.Service = "other"
				case "skew":
					w.End = w.End.Add(time.Second)
				case "nil_metrics":
					w.Metrics = nil
				case "injected":
					w.Metrics["api"]["previous_p95_ms"] = 123
				case "wrong_previous":
					if calls == 2 {
						w.Start = w.Start.Add(time.Minute)
					}
				case "no_baseline":
					if calls == 2 {
						delete(w.Metrics, "api")
					}
				case "invalid_values":
					w.Metrics["api"]["errors_5xx"] = 2
				case "failure", "previous_failure":
					if calls == tc.calls {
						return w, errors.New("private provider detail")
					}
				case "cancel_during":
					cancel()
				}
				return w, nil
			}))
			reject(t, ctx, c, collectRequest(), tc.want)
			if calls != tc.calls {
				t.Fatal(calls)
			}
		})
	}
}

func TestProviderRegistration(t *testing.T) {
	var zero sdk.Client
	ctx := context.Background()
	req := collectRequest()
	never := fetchFunc(func(context.Context, provider.Query) (provider.Window, error) {
		t.Fatal("unexpected call")
		return provider.Window{}, nil
	})
	for _, tc := range []struct {
		name string
		p    provider.Provider
	}{{"", never}, {"A/B", never}, {"a", nil}, {"a", fetchFunc(nil)}, {"a", (*fetchFunc)(nil)}} {
		if c, err := zero.WithProvider(tc.name, tc.p); c != nil || !errors.Is(err, sdk.ErrInvalidProvider) {
			t.Fatal(c, err)
		}
	}
	c, err := zero.WithProvider("primary", never)
	if err != nil {
		t.Fatal(err)
	}
	reject(t, ctx, &zero, req, sdk.ErrUnknownProvider)
	other := req
	other.Provider = "other"
	reject(t, ctx, c, other, sdk.ErrUnknownProvider)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	reject(t, cancelled, c, req, context.Canceled)
	expired, stop := context.WithDeadline(ctx, time.Unix(1, 0))
	defer stop()
	reject(t, expired, c, req, context.DeadlineExceeded)
	for _, change := range []func(*sdk.CollectionRequest){
		func(r *sdk.CollectionRequest) { r.Entry = "unknown" },
		func(r *sdk.CollectionRequest) { r.Service = "bad service" },
		func(r *sdk.CollectionRequest) { r.Minutes = 0 },
		func(r *sdk.CollectionRequest) { r.At = time.Time{} },
	} {
		bad := req
		change(&bad)
		reject(t, ctx, c, bad, sdk.ErrInvalidRequest)
	}
}

func TestProviderIsolation(t *testing.T) {
	source := func(value int) fetchFunc {
		return func(_ context.Context, q provider.Query) (provider.Window, error) {
			return provider.Window{Query: q, Metrics: map[string]map[string]int{"api": {"p95_ms": value, "requests": 1, "errors_5xx": 0}}}, nil
		}
	}
	base := registered(t, source(120))
	both, err := base.WithProvider("other", source(250))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		t.Run("client", func(t *testing.T) {
			t.Parallel()
			next, err := both.WithProvider("primary", source(1000+i))
			if err != nil {
				t.Fatal(err)
			}
			check := func(c *sdk.Client, name string, value int) {
				t.Helper()
				req := collectRequest()
				req.Provider = name
				s, err := c.Collect(context.Background(), req)
				if err != nil || s.Signals["api"]["p95_ms"] != value || s.Signals["api"]["previous_p95_ms"] != value {
					t.Fatal(s, err)
				}
			}
			check(next, "primary", 1000+i)
			check(next, "other", 250)
			check(both, "primary", 120)
		})
	}
}
