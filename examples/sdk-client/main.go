// This independent module uses only the public SDK and fictional metrics.
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/sky-bai/opsagent/pkg/sdk"
)

func orders() sdk.Snapshot {
	return sdk.Snapshot{
		Service: "orders-api", Entry: "api", Minutes: 15,
		Start: time.Date(2026, 1, 8, 6, 0, 0, 0, time.UTC),
		Signals: map[string]map[string]int{
			"api":  {"previous_p95_ms": 120, "p95_ms": 3200, "requests": 10000, "errors_5xx": 35},
			"host": {"cpu_pct": 32, "memory_pct": 56},
			"logs": {"pool_timeouts": 86, "upstream_errors": 0, "consumer_errors": 0},
			"db":   {"in_use": 98, "capacity": 100, "wait_ms": 1450},
			"sql":  {"previous_count": 3, "count": 156, "max_ms": 2750},
		},
	}
}

func main() {
	client := sdk.New()
	report, err := client.Diagnose(context.Background(), orders())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(report.Service, report.Status)
	if len(report.Missing) > 0 {
		fmt.Println("待补数据", report.Missing)
	}
	for _, f := range report.Findings {
		fmt.Println(f.Sources, f.Hypothesis)
		fmt.Println("下一步", f.Verify)
	}
}
