// Command slowsql compares fictional observations of a slow order update.
// It never connects to a database or executes SQL.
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
	k := execution{"db-a", "boot-1", "H55", "E19"} // waiter T102, distinct from T101/H42/E71
	rows := int64(1)
	s := sample{
		Target: k, Elapsed: 3000, Examined: &rows,
		Plan:  &plan{k, "range", []string{"uk_tenant_order"}, "uk_tenant_order", 1},
		Waits: &waits{k, true, []interval{}},
	}
	switch name {
	case "lock":
		// Two overlapping observations of waiting on T101, out of order.
		s.Waits.Intervals = []interval{{1000, 2920}, {20, 1600}}
	case "scan", "partial", "mixed", "estimate", "tiny":
		s.Plan = &plan{k, "ALL", []string{}, "", 800_000}
		rows = 820_000
		switch name {
		case "partial":
			s.Waits.Complete = false
		case "mixed":
			s.Waits.Intervals = []interval{{400, 2200}}
		case "estimate":
			s.Examined = nil
		case "tiny":
			s.Plan.Estimate, rows = 12, 12
		}
	case "wide":
		s.Plan = &plan{k, "range", []string{"idx_tenant"}, "idx_tenant", 100}
		rows = 180_000
	case "foreign":
		s.Waits.For.Thread = "H42"
		s.Waits.Intervals = []interval{{20, 2920}}
	case "unknown":
		s.Waits = nil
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
	name := flag.String("case", "lock", "lock, scan, wide, mixed, estimate, partial, foreign, tiny or unknown")
	input := flag.Bool("input", false, "show the normalized fixture instead of the report")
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
