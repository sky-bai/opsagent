// Command mcpwalk traces an MCP client talking to a fixed in-memory lab peer.
// It has no network, process transport, credentials or model integration.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
)

const version = "2026-07-28"
const poolTool = "get_pool_metric"

type object = map[string]any
type request struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  object `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type reply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type exchange func(context.Context, []byte) ([]byte, error)

type client struct {
	send     exchange
	messages []json.RawMessage
}

var errInvalidReply = errors.New("unexpected lab response")

// Each pair is kept in order for inspection. Only complete responses are
// supported in this exercise. No pagination or input elicitation.
func (c *client) rpc(ctx context.Context, method string, params object, dst any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id := len(c.messages)/2 + 1
	params["_meta"] = object{
		"io.modelcontextprotocol/protocolVersion":    version,
		"io.modelcontextprotocol/clientCapabilities": object{},
		"io.modelcontextprotocol/clientInfo":         object{"name": "opsagent-walk", "version": "1.0.0"},
	}
	raw, err := json.Marshal(request{"2.0", id, method, params})
	if err != nil {
		return err
	}
	answer, err := c.send(ctx, raw)
	if err != nil {
		return err
	}
	var r reply
	if json.Unmarshal(answer, &r) != nil || r.JSONRPC != "2.0" || r.ID != id || (r.Error != nil) == (r.Result != nil) {
		return errInvalidReply
	}
	c.messages = append(c.messages, raw, answer)
	if r.Error != nil {
		return r.Error
	}
	var header struct {
		ResultType string
		NextCursor string
	}
	if json.Unmarshal(r.Result, &header) != nil || header.ResultType != "complete" || header.NextCursor != "" || json.Unmarshal(r.Result, dst) != nil {
		return errInvalidReply
	}
	return nil
}

func (e *rpcError) Error() string { return fmt.Sprintf("JSON-RPC %d: %s", e.Code, e.Message) }

type listedTool struct {
	Name        string
	InputSchema struct {
		Properties struct{ Metric struct{ Enum []string } }
	}
}

type toolResult struct {
	IsError bool                          `json:"isError"`
	Content []struct{ Type, Text string } `json:"content"`
}

func (c *client) walk(ctx context.Context, scenario string) (string, error) {
	var server struct {
		SupportedVersions []string
		Capabilities      struct{ Tools *struct{} }
	}
	if err := c.rpc(ctx, "server/discover", object{}, &server); err != nil {
		return "", err
	}
	if !slices.Contains(server.SupportedVersions, version) || server.Capabilities.Tools == nil {
		return "", errInvalidReply
	}

	var list struct{ Tools []listedTool }
	if err := c.rpc(ctx, "tools/list", object{}, &list); err != nil {
		return "", err
	}
	metric := "wait_ms"
	found := slices.ContainsFunc(list.Tools, func(t listedTool) bool {
		return t.Name == poolTool && slices.Contains(t.InputSchema.Properties.Metric.Enum, metric)
	})
	if !found {
		return "", errors.New("pool wait metric not advertised")
	}

	name := poolTool
	// Deliberately corrupt a valid call only in the two negative fixtures.
	switch scenario {
	case "unknown":
		name = "retired_pool_tool"
	case "invalid":
		metric = "unknown_metric"
	}
	var result toolResult
	err := c.rpc(ctx, "tools/call", object{"name": name, "arguments": object{"metric": metric}}, &result)
	var failure *rpcError
	if errors.As(err, &failure) {
		return "协议错误  " + failure.Error(), nil
	}
	if err != nil {
		return "", err
	}
	if len(result.Content) != 1 || result.Content[0].Type != "text" || result.Content[0].Text == "" {
		return "", errInvalidReply
	}
	if result.IsError {
		return "工具错误  " + result.Content[0].Text, nil
	}
	return "已取得证据  " + result.Content[0].Text, nil
}

func run(ctx context.Context, scenario string) ([]json.RawMessage, string, error) {
	peer := lab{}
	switch scenario {
	case "ok", "unknown", "invalid":
	case "missing":
		peer.missing = true
	default:
		return nil, "", errors.New("choose ok, unknown, invalid or missing")
	}
	c := client{send: peer.exchange}
	summary, err := c.walk(ctx, scenario)
	return c.messages, summary, err
}

func main() {
	scenario := flag.String("case", "ok", "ok, unknown, invalid or missing")
	trace := flag.Bool("json", false, "print the ordered request and response objects")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	messages, summary, err := run(context.Background(), *scenario)
	if err == nil {
		if *trace {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			err = enc.Encode(messages)
		} else {
			fmt.Printf("MCP %s · 进程内模拟\n1  server/discover  支持 tools\n2  tools/list       %s 可查询 wait_ms\n3  tools/call       %s\n", version, poolTool, summary)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
