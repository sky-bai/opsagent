// Command netdiag inspects fictional evidence or a fixed loopback demonstration.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

func number(n int64) *int64 { return &n }

func example(name string) (sample, error) {
	k := scope{"public-a", "boot-1", 0, 900}
	link := &observation{Scope: k, Before: 1_000_000_000, After: 110_687_500_000, Limit: 1000}
	s := sample{Link: link}
	switch name {
	case "alert":
		s.Path = &path{k, 40, 210, 3, 100, 0, 0}
	case "limited":
		link.DropPPS = number(45)
		link.DownloadBytes = number(87_750_000_000)
	case "burst":
		link.After = 12_250_000_000
		link.DropPPS = number(5)
	case "unknown":
		link.Limit = 0
	case "dial", "other":
		link.After = 12_250_000_000
		s.Path = &path{k, 40, 45, 0, 100, 12, 200}
		if name == "other" {
			s.Path.For.Link = "private-b"
		}
	case "reset":
		link.After = 0
	case "acquire", "wait", "read", "reused":
		s.Link = nil
		switch name {
		case "acquire":
			s.Call = &timeline{260000, 265000, 280000, 300000, false}
		case "wait":
			s.Call = &timeline{10000, 15000, 275000, 300000, false}
		case "read":
			s.Call = &timeline{10000, 15000, 40000, 300000, false}
		case "reused":
			s.Call = &timeline{260000, 265000, 280000, 300000, true}
		}
	default:
		return sample{}, errors.New("unknown case, see -h")
	}
	return s, nil
}

func run(name string, input bool, out io.Writer) error {
	if name == "loopback" {
		return loopback(out)
	}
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
	name := flag.String("case", "alert", "alert, limited, burst, unknown, dial, other, reset, acquire, wait, read, reused or loopback")
	input := flag.Bool("input", false, "show fixture (except loopback)")
	flag.Parse()
	if flag.NArg() != 0 || (*input && *name == "loopback") {
		fmt.Fprintln(os.Stderr, "use -h for supported cases")
		os.Exit(2)
	}
	if err := run(*name, *input, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
