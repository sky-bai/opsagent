// Command redisdiag replays fictional observations. No network or raw keys.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

func count(n int64) *int64 { return &n }

func example(name string) (sample, error) {
	s := sample{Cuts: [3]cut{
		{"node-a", "epoch-1", 0, 900000, 100000, 100, 500, count(50000)},
		{"node-a", "epoch-1", 900, 909800, 100200, 102, 530, count(50160)},
		{"node-a", "epoch-1", 1800, 919600, 100400, 104, 560, count(50320)},
	}}
	c := &s.Cuts[2]
	switch name {
	case "hot", "big", "both":
		s.Reads = 10000
		k := keySample{"K1", 6200, count(512)}
		if name != "hot" {
			k.Bytes = count(8 << 20)
		}
		if name == "big" {
			k.Reads = 12
		}
		s.Keys = []keySample{k}
	case "eviction", "expiry", "missing", "ratio":
		c.Hits, c.Misses = 915800, 104200
		switch name {
		case "eviction":
			c.Evicted = 1302
			c.Fallback = count(53360)
		case "expiry":
			c.Expired = 3530
		case "missing":
			c.Fallback = nil
		case "ratio":
			// Fewer lookups: same hit ratio as eviction, fewer misses than before.
			c.Hits, c.Misses, c.Fallback = 909950, 100300, count(50240)
		}
	case "client":
		s.Call = &call{260, 240}
	case "idle":
		c.Hits, c.Misses, c.Fallback = 909800, 100200, count(50160)
	case "reset":
		c.Hits = 10
	case "other":
		c.Node = "node-b"
	default:
		return sample{}, errors.New("unknown case, see -h")
	}
	return s, nil
}

func run(name string, input bool, out io.Writer) error {
	s, err := example(name)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if input {
		return enc.Encode(s)
	}
	r, err := analyze(s)
	if err != nil {
		return err
	}
	return enc.Encode(r)
}

func main() {
	name := flag.String("case", "eviction", "hot, big, both, eviction, expiry, missing, ratio, client, idle, reset or other")
	input := flag.Bool("input", false, "show the fictional input")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "use -h for supported cases")
		os.Exit(2)
	}
	if err := run(*name, *input, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
