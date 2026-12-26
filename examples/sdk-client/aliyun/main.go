// Command aliyun replays fictional CloudMonitor and Log Service responses
// through the public OpsAgent SDK. No credentials or network clients.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/sky-bai/opsagent/pkg/sdk"
)

func request() sdk.CollectionRequest {
	return sdk.CollectionRequest{
		Provider: "aliyun", Service: service, Entry: "api", Minutes: minutes,
		At: time.Date(2026, 1, 8, 12, 7, 0, 0, time.UTC),
	}
}

func run(ctx context.Context, scenario string, snapshot bool, out io.Writer) error {
	switch scenario {
	case "complete", "foreign", "gap", "partial", "stale", "denied", "baseline":
	default:
		return errors.New("unknown scenario, see -h")
	}
	client, err := sdk.New().WithProvider("aliyun", adapter{archive{scenario}})
	if err != nil {
		return err
	}
	s, err := client.Collect(ctx, request())
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if snapshot {
		return enc.Encode(s)
	}
	r, err := client.Diagnose(ctx, s)
	if err != nil {
		return err
	}
	return enc.Encode(r)
}

func main() {
	scenario := flag.String("case", "complete", "complete, foreign, gap, partial, stale, denied or baseline")
	snapshot := flag.Bool("snapshot", false, "print a validated snapshot for offline replay")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "see -h for supported cases")
		os.Exit(2)
	}
	if err := run(context.Background(), *scenario, *snapshot, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
