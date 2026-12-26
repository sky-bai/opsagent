package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sky-bai/opsagent/pkg/sdk"
)

func TestExactlyOneMetric(t *testing.T) {
	for _, raw := range []string{`{}`, `{"metric":null}`, `null`, `{"Metric":"wait_ms"}`,
		`{"metric":"wait_ms","metric":"capacity"}`, `{"metric":"wait_ms","\u006detric":"wait_ms"}`,
		`{"metric":"wait_ms","path":"other"}`, `{"metric":"wait_ms"}{}`, `{"metric":1}`,
		`{"metric":"wait_ms",}`, `["wait_ms"]`, `{"metric":""}`} {
		if _, ok := oneMetric([]byte(raw)); ok {
			t.Errorf("accepted %s", raw)
		}
	}
	if metric, ok := oneMetric([]byte(`{ "metric" : "wait_ms" }`)); !ok || metric != "wait_ms" {
		t.Fatal(metric)
	}
}

func TestZeroMissingAndCancellation(t *testing.T) {
	ctx := context.Background()
	if _, err := loadReport(ctx, "../slow"); err == nil {
		t.Fatal("unbound case accepted")
	}
	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{"metric":"wait_ms"}`)}}
	o := sdk.Observation{Tool: "db", Values: map[string]int{"wait_ms": 0}}
	pool := tool{group: "db", units: map[string]string{"wait_ms": "ms"}}
	for _, missing := range []bool{false, true} {
		o.Missing = missing
		h := pool.handler(sdk.Report{Evidence: []sdk.Observation{o}})
		r, err := h(ctx, req)
		if err != nil || r.IsError != missing {
			t.Fatal(r, err)
		}
		if missing && r.StructuredContent != nil {
			t.Fatal("missing metric returned data")
		}
		if !missing && r.StructuredContent.(reading).Value != 0 {
			t.Fatal("lost observed zero")
		}
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := h(cancelled, req); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
}
