// This standalone example switches between two fictional monitoring formats.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"reflect"
	"time"

	"github.com/sky-bai/opsagent/pkg/provider"
	"github.com/sky-bai/opsagent/pkg/sdk"
)

var start = time.Date(2026, 1, 8, 6, 0, 0, 0, time.UTC)

const span = 15 * time.Minute

func request() sdk.CollectionRequest {
	return sdk.CollectionRequest{Provider: "primary", Service: "orders-api", Entry: "api", Minutes: 15, At: start.Add(17 * time.Minute)}
}

// Format A stores complete windows in the expected units.
type archive []provider.Window

func (a archive) Fetch(ctx context.Context, q provider.Query) (provider.Window, error) {
	if err := ctx.Err(); err != nil {
		return provider.Window{}, err
	}
	for _, w := range a {
		if w.Service == q.Service && w.Start.Equal(q.Start) && w.End.Equal(q.End) {
			return w, nil
		}
	}
	return provider.Window{}, errors.New("window not found")
}

func stored() archive {
	return archive{
		{Query: provider.Query{Service: "orders-api", Start: start, End: start.Add(span)}, Metrics: map[string]map[string]int{
			"api":  {"p95_ms": 3200, "requests": 10000, "errors_5xx": 35},
			"host": {"cpu_pct": 32, "memory_pct": 56},
			"logs": {"pool_timeouts": 86, "upstream_errors": 0, "consumer_errors": 0},
			"db":   {"in_use": 98, "capacity": 100, "wait_ms": 1450},
			"sql":  {"count": 156, "max_ms": 2750},
		}},
		{Query: provider.Query{Service: "orders-api", Start: start.Add(-span), End: start}, Metrics: map[string]map[string]int{
			"api": {"p95_ms": 120}, "sql": {"count": 3},
		}},
	}
}

// Format B stores a flat record per period, with durations in microseconds.
type record struct {
	service                                                   string
	from, to                                                  time.Time
	latencyUS, requests, errors5xx                            int
	cpu, memory, poolTimeouts, upstreamErrors, consumerErrors int
	inUse, capacity, waitUS, slowCount, maxUS                 int
}
type monitor []record

func (m monitor) Fetch(ctx context.Context, q provider.Query) (provider.Window, error) {
	if err := ctx.Err(); err != nil {
		return provider.Window{}, err
	}
	for _, r := range m {
		if r.service != q.Service || !r.from.Equal(q.Start) || !r.to.Equal(q.End) {
			continue
		}
		// The example accepts only exact, nonnegative millisecond values.
		for _, us := range []int{r.latencyUS, r.waitUS, r.maxUS} {
			if us < 0 || us%1000 != 0 {
				return provider.Window{}, errors.New("unsupported duration")
			}
		}
		return provider.Window{
			Query: provider.Query{Service: r.service, Start: r.from, End: r.to},
			Metrics: map[string]map[string]int{
				"api":  {"p95_ms": r.latencyUS / 1000, "requests": r.requests, "errors_5xx": r.errors5xx},
				"host": {"cpu_pct": r.cpu, "memory_pct": r.memory},
				"logs": {"pool_timeouts": r.poolTimeouts, "upstream_errors": r.upstreamErrors, "consumer_errors": r.consumerErrors},
				"db":   {"in_use": r.inUse, "capacity": r.capacity, "wait_ms": r.waitUS / 1000},
				"sql":  {"count": r.slowCount, "max_ms": r.maxUS / 1000},
			},
		}, nil
	}
	return provider.Window{}, errors.New("record not found")
}

func records() monitor {
	return monitor{
		{service: "orders-api", from: start, to: start.Add(span), latencyUS: 3200000, requests: 10000, errors5xx: 35,
			cpu: 32, memory: 56, poolTimeouts: 86, inUse: 98, capacity: 100, waitUS: 1450000, slowCount: 156, maxUS: 2750000},
		{service: "orders-api", from: start.Add(-span), to: start, latencyUS: 120000, requests: 9200, cpu: 30, memory: 54,
			inUse: 18, capacity: 100, waitUS: 5000, slowCount: 3, maxUS: 1400000},
	}
}

var _ provider.Provider = archive{}
var _ provider.Provider = monitor{}

func investigate(ctx context.Context, c *sdk.Client) (sdk.Snapshot, sdk.Report, error) {
	s, err := c.Collect(ctx, request())
	if err != nil {
		return sdk.Snapshot{}, sdk.Report{}, err
	}
	report, err := c.Diagnose(ctx, s)
	return s, report, err
}

func main() {
	first, err := sdk.New().WithProvider("primary", stored())
	if err != nil {
		log.Fatal(err)
	}
	second, err := first.WithProvider("primary", records())
	if err != nil {
		log.Fatal(err)
	}

	ctx := context.Background()
	a, ra, err := investigate(ctx, first)
	if err != nil {
		log.Fatal(err)
	}
	b, rb, err := investigate(ctx, second)
	if err != nil {
		log.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) || !reflect.DeepEqual(ra, rb) {
		log.Fatal("sources disagree")
	}
	fmt.Println("两种数据源的快照和报告一致")
	fmt.Println(ra.Service, ra.Window)
	fmt.Printf("P95 %d → %d ms，慢 SQL %d → %d 条\n", a.Signals["api"]["previous_p95_ms"], a.Signals["api"]["p95_ms"], a.Signals["sql"]["previous_count"], a.Signals["sql"]["count"])
	for _, f := range ra.Findings {
		fmt.Println(f.Sources, f.Hypothesis)
	}
}
