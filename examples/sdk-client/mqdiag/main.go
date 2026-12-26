// Command mqdiag compares fictional, broker-neutral work counters offline.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

func example(name string) (sample, error) {
	b := window{Group: "billing", Start: 0, End: 300, Opening: 50, Closing: 50, Arrivals: 150000, Success: 150000, Workers: 8}
	n := window{Group: "billing", Start: 300, End: 600, Opening: 50, Closing: 90050, Arrivals: 150000, Success: 60000, Workers: 8}
	s := sample{}
	switch name {
	case "burst":
		b.Arrivals, b.Success = 60000, 60000
	case "slow":
	case "retry":
		n.Attempts = &attempts{Failed: 120000, Retries: 110000}
	case "mysql", "redis", "http":
		s.Trace = &trace{Dependency: name, HandlerMS: 250, WaitMS: 220}
	case "offline":
		n.Workers, n.Success, n.Closing = 0, 0, 150050
	case "recovery", "empty", "skew", "flat", "dlq":
		b.Opening, b.Closing, b.Success = 50, 90050, 60000
		n.Attempts = &attempts{}
		n.Opening, n.Success, n.Closing = 90050, 210000, 30050
		switch name {
		case "empty":
			n.Success, n.Closing = n.Opening+n.Arrivals, 0
		case "skew":
			s.Partitions = []partition{{"P0", 90000, 20000}, {"P1", 50, 10050}}
		case "flat":
			n.Success, n.Closing = 150000, 90050
		case "dlq":
			n.Success, n.Dead = 150000, 60000
			n.Attempts = &attempts{Failed: 60000, Retries: 60000}
		}
	case "gap":
		n.Closing++
	case "other":
		n.Group = "shipping"
	default:
		return sample{}, errors.New("unknown case, see -h")
	}
	s.Before, s.Now = b, n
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
	name := flag.String("case", "slow", "burst, slow, retry, mysql, redis, http, offline, recovery, empty, flat, skew, dlq, gap or other")
	input := flag.Bool("input", false, "show normalized fictional observations")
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
