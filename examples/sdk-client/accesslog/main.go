// Command accesslog replays one bounded, sanitized access log export from stdin.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/sky-bai/opsagent/pkg/provider"
	"github.com/sky-bai/opsagent/pkg/sdk"
)

const (
	service  = "orders-api"
	span     = 15 * time.Minute
	maxBytes = 8 << 20
	maxLine  = 16 << 10
)

type options struct {
	format            string
	end               time.Time
	previous, current int
}

type counts struct {
	Lines      int `json:"lines"`
	OtherRoute int `json:"other_route"`
	Outside    int `json:"outside_window"`
	Previous   int `json:"previous"`
	Current    int `json:"current"`
}

type result struct {
	Counts counts     `json:"counts"`
	Report sdk.Report `json:"report"`
}

// Store aggregates for the SDK's two reads. Never rewind stdin or retain paths.
type windows [2]provider.Window

func (ws windows) Fetch(ctx context.Context, q provider.Query) (provider.Window, error) {
	if err := ctx.Err(); err != nil {
		return provider.Window{}, err
	}
	for _, w := range ws {
		if w.Service == q.Service && w.Start.Equal(q.Start) && w.End.Equal(q.End) {
			return w, nil
		}
	}
	return provider.Window{}, errors.New("window unavailable")
}

type bucket struct {
	durations []int
	failures  int
}

// Called only after matching nonzero counts. Nearest rank ceil(0.95*n).
func (b bucket) window(end time.Time) provider.Window {
	slices.Sort(b.durations)
	n := len(b.durations)
	return provider.Window{
		Query: provider.Query{Service: service, Start: end.Add(-span), End: end},
		Metrics: map[string]map[string]int{"api": {
			"requests": n, "errors_5xx": b.failures, "p95_ms": b.durations[n-n/20-1],
		}},
	}
}

func replay(ctx context.Context, in io.Reader, o options) (result, error) {
	if (o.format != "app" && o.format != "gateway") || o.previous < 1 || o.current < 1 ||
		o.end.IsZero() || !o.end.Equal(o.end.Truncate(span)) {
		return result{}, errors.New("require app or gateway, a 15-minute boundary and two positive counts")
	}
	end := o.end.UTC()
	mid := end.Add(-span)
	start := mid.Add(-span)
	var previous, current bucket
	var c counts
	limited := &io.LimitedReader{R: in, N: maxBytes + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(nil, maxLine)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return result{}, err
		}
		c.Lines++
		e, err := parseLine(o.format, scanner.Bytes())
		if err != nil {
			return result{}, fmt.Errorf("invalid %s record at line %d", o.format, c.Lines)
		}
		if !e.target {
			c.OtherRoute++
			continue
		}
		if e.at.Before(start) || !e.at.Before(end) {
			c.Outside++
			continue
		}
		b := &current
		if e.at.Before(mid) {
			b = &previous
		}
		b.durations = append(b.durations, e.ms)
		if e.status >= 500 {
			b.failures++
		}
	}
	if scanner.Err() != nil || limited.N == 0 {
		return result{}, errors.New("cannot read export or input limit exceeded")
	}
	c.Previous, c.Current = len(previous.durations), len(current.durations)
	if c.Previous != o.previous || c.Current != o.current {
		return result{}, fmt.Errorf("target count mismatch: previous=%d current=%d", c.Previous, c.Current)
	}
	client, err := sdk.New().WithProvider("access", windows{previous.window(mid), current.window(end)})
	if err != nil {
		return result{}, err
	}
	snapshot, err := client.Collect(ctx, sdk.CollectionRequest{
		Provider: "access", Service: service, Entry: "api", Minutes: int(span / time.Minute), At: end,
	})
	if err != nil {
		return result{}, err
	}
	report, err := client.Diagnose(ctx, snapshot)
	if err != nil {
		return result{}, err
	}
	return result{Counts: c, Report: report}, nil
}

func run() error {
	var o options
	flag.StringVar(&o.format, "format", "", "app or gateway")
	end := flag.String("end", "", "exclusive RFC3339 end aligned to 15 minutes")
	flag.IntVar(&o.previous, "previous-count", 0, "expected target requests in the previous window")
	flag.IntVar(&o.current, "current-count", 0, "expected target requests in the current window")
	flag.Parse()
	var err error
	o.end, err = time.Parse(time.RFC3339, *end)
	if err != nil || flag.NArg() != 0 {
		return errors.New("provide -end in RFC3339 and read one export from stdin")
	}
	r, err := replay(context.Background(), os.Stdin, o)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
