// Command client starts the trusted example binary as a separate MCP process.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func connect(ctx context.Context, path, name string) (*mcp.ClientSession, error) {
	cmd := exec.CommandContext(ctx, path, "-case", name)
	cmd.Stderr = os.Stderr
	c := mcp.NewClient(&mcp.Implementation{Name: "opsagent-demo-client", Version: "0.1.0"}, nil)
	return c.Connect(ctx, &mcp.CommandTransport{Command: cmd, MaxLineLength: 64 << 10}, nil)
}

func query(ctx context.Context, session *mcp.ClientSession, tool, metric string, probe bool, out io.Writer) error {
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		return err
	}
	var names []string
	for _, t := range list.Tools {
		names = append(names, t.Name)
	}
	fmt.Fprintln(out, "MCP", session.InitializeResult().ProtocolVersion)
	fmt.Fprintln(out, "tools/list", names)
	if !slices.Contains(names, tool) {
		return errors.New("tool not advertised")
	}
	args := map[string]any{"metric": metric}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return err
	}
	if result.IsError {
		return errors.New("tool failed: check the metric and snapshot availability")
	}
	if result.StructuredContent == nil {
		return errors.New("missing structured evidence")
	}
	if probe {
		// Repeat the successful call with one extra field in the same session.
		args["service"] = "outside-lab"
		denied, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			return err
		}
		if !denied.IsError || denied.StructuredContent != nil {
			return errors.New("scope check failed")
		}
		_, err = fmt.Fprintln(out, "scope probe: baseline succeeded, extra service argument rejected")
		return err
	}
	return json.NewEncoder(out).Encode(result.StructuredContent)
}

func run() error {
	path := flag.String("server", "./opsagent-mcp", "path to the trusted server executable")
	name := flag.String("case", "slow", "fictional snapshot to bind when launching the server")
	tool := flag.String("tool", "get_pool_metric", "tool to call")
	metric := flag.String("metric", "wait_ms", "metric to request")
	probe := flag.Bool("probe", false, "verify rejection of a service override with the default tool and case")
	flag.Parse()
	if flag.NArg() != 0 || (*probe && (*tool != "get_pool_metric" || *metric != "wait_ms" || *name != "slow")) {
		return errors.New("unexpected arguments, see -h")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := connect(ctx, *path, *name)
	if err != nil {
		return err
	}
	defer session.Close()
	return query(ctx, session, *tool, *metric, *probe, os.Stdout)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
