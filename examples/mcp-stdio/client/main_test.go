package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Use an actual child binary. An in-memory transport would miss stdout
// contamination, framing issues and errors during process shutdown.
func TestStdio(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	path := filepath.Join(t.TempDir(), "opsagent-mcp.exe")
	if b, err := exec.CommandContext(ctx, "go", "build", "-mod=readonly", "-o", path, "../server").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, b)
	}
	for _, name := range []string{"slow", "missing"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			session, err := connect(ctx, path, name)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := session.Close(); err != nil {
					t.Error(err)
				}
			}()
			if session.InitializeResult().ProtocolVersion != "2026-07-28" {
				t.Fatal("unexpected protocol")
			}
			list, err := session.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, tool := range list.Tools {
				names = append(names, tool.Name)
				if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
					t.Fatal(tool.Name)
				}
			}
			slices.Sort(names)
			if !slices.Equal(names, []string{"get_api_metric", "get_pool_metric", "get_slow_sql_metric"}) {
				t.Fatal(names)
			}
			call := func(tool string, args any) *mcp.CallToolResult {
				t.Helper()
				r, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			const pool = "get_pool_metric"
			if name == "missing" {
				r := call(pool, map[string]string{"metric": "wait_ms"})
				if !r.IsError || r.StructuredContent != nil || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, "unavailable") {
					t.Fatal(r)
				}
				return
			}
			var out bytes.Buffer
			if err := query(ctx, session, pool, "wait_ms", true, &out); err != nil || !strings.Contains(out.String(), "rejected") {
				t.Fatal(err, out.String())
			}
			for _, field := range []string{"service", "path", "sql", "case", "window", "instance", "tenant"} {
				r := call(pool, map[string]string{"metric": "wait_ms", field: "outside-lab"})
				if !r.IsError || r.StructuredContent != nil || strings.Contains(r.Content[0].(*mcp.TextContent).Text, "outside-lab") {
					t.Fatal(field, r)
				}
			}
			for _, args := range []any{map[string]string{"metric": "p95_ms"}, map[string]string{}, map[string]int{"metric": 12}, json.RawMessage(`{"metric":"in_use","metric":"wait_ms"}`)} {
				if r := call(pool, args); !r.IsError || r.StructuredContent != nil {
					t.Fatal(args, r)
				}
			}
			if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "unknown"}); err == nil {
				t.Fatal("unknown tool succeeded")
			}
			for _, tc := range []struct {
				tool, metric, unit string
				value              int
			}{
				{pool, "wait_ms", "ms", 1450}, {pool, "in_use", "connections", 98}, {pool, "capacity", "connections", 100},
				{"get_api_metric", "requests", "requests", 10000}, {"get_api_metric", "errors_5xx", "requests", 35}, {"get_api_metric", "p95_ms", "ms", 3200},
				{"get_slow_sql_metric", "count", "queries", 156}, {"get_slow_sql_metric", "max_ms", "ms", 2750},
			} {
				r := call(tc.tool, map[string]string{"metric": tc.metric})
				data, err := json.Marshal(r.StructuredContent)
				var v struct {
					Service, Window, Metric, Unit string
					Value                         int
				}
				if err != nil || r.IsError || json.Unmarshal(data, &v) != nil || v.Service != "orders-api" || v.Window == "" || v.Value != tc.value || v.Unit != tc.unit || v.Metric != tc.metric {
					t.Fatalf("%s %s %v", tc.metric, data, err)
				}
				var fields map[string]any
				if json.Unmarshal(data, &fields) != nil || len(fields) != 5 {
					t.Fatalf("unexpected projection %s", data)
				}
			}
		})
	}
}
