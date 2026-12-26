// Command server exposes selected facts from one fictional OpsAgent snapshot
// through MCP over stdio. It never opens a listener or accepts a snapshot path.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sky-bai/opsagent/examples"
	"github.com/sky-bai/opsagent/pkg/sdk"
)

type tool struct {
	name, group, description string
	units                    map[string]string
}

// These allowlists drive both advertised schemas and runtime checks.
// New report fields are private until explicitly listed here.
var tools = []tool{
	{
		name: "get_api_metric", group: "api",
		description: "Read request count, HTTP 5xx count or request latency P95 (ms) in the fixed fictional window.",
		units:       map[string]string{"requests": "requests", "errors_5xx": "requests", "p95_ms": "ms"},
	},
	{
		name: "get_pool_metric", group: "db",
		description: "Read acquisition P95 (wait_ms), connections in use or pool capacity in the fixed fictional window.",
		units:       map[string]string{"wait_ms": "ms", "in_use": "connections", "capacity": "connections"},
	},
	{
		name: "get_slow_sql_metric", group: "sql",
		description: "Read slow query count or maximum duration (ms) in the fixed fictional window. No query text.",
		units:       map[string]string{"count": "queries", "max_ms": "ms"},
	},
}

func loadReport(ctx context.Context, name string) (sdk.Report, error) {
	if name != "slow" && name != "missing" {
		return sdk.Report{}, errors.New("choose -case slow or missing")
	}
	raw, err := examples.Snapshots().ReadFile(name + ".json")
	if err != nil {
		return sdk.Report{}, err
	}
	return sdk.New().DiagnoseJSON(ctx, raw)
}

func (t tool) definition() *mcp.Tool {
	closed := false
	return &mcp.Tool{
		Name: t.name, Description: t.description,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &closed},
		InputSchema: map[string]any{
			"type": "object", "required": []string{"metric"}, "additionalProperties": false,
			"properties": map[string]any{"metric": map[string]any{"type": "string", "enum": slices.Sorted(maps.Keys(t.units))}},
		},
	}
}

// Read exactly one case-sensitive field. Decoding into a map first would
// silently accept repeated keys. Caller-supplied scope is never consulted.
func oneMetric(raw []byte) (string, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return "", false
	}
	if key, err := d.Token(); err != nil || key != "metric" {
		return "", false
	}
	var metric string
	if d.Decode(&metric) != nil || metric == "" || d.More() {
		return "", false
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return "", false
	}
	_, err := d.Token()
	return metric, err == io.EOF
}

type reading struct {
	Service string `json:"service"`
	Window  string `json:"window"`
	Metric  string `json:"metric"`
	Value   int    `json:"value"`
	Unit    string `json:"unit"`
}

func failure(message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: message}}}
}

func (t tool) handler(report sdk.Report) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		metric, ok := oneMetric(req.Params.Arguments)
		unit, allowed := t.units[metric]
		if !ok || !allowed {
			return failure("Expected exactly one allowed metric. Scope is fixed by the server."), nil
		}
		for _, o := range report.Evidence {
			if o.Tool != t.group || o.Missing {
				continue
			}
			v, exists := o.Values[metric]
			if !exists {
				break
			}
			data := reading{report.Service, report.Window, metric, v, unit}
			text, err := json.Marshal(data)
			if err != nil {
				return nil, err
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(text)}}, StructuredContent: data}, nil
		}
		return failure("Metric unavailable in this snapshot."), nil
	}
}

func newServer(report sdk.Report) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "opsagent-fixtures", Version: "0.1.0"}, &mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{}})
	for _, t := range tools {
		s.AddTool(t.definition(), t.handler(report))
	}
	return s
}

func run(ctx context.Context) error {
	name := flag.String("case", "slow", "bind one fictional snapshot at startup (slow or missing)")
	flag.Parse()
	if flag.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	report, err := loadReport(ctx, *name)
	if err != nil {
		return err
	}
	return newServer(report).Run(ctx, &mcp.StdioTransport{MaxLineLength: 64 << 10})
}

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
