// Command txcorr correlates one fictional blocking event with an application
// attempt. It reads no external logs and makes no database or model calls.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

func example(name string) (capture, error) {
	s := scope{"db-a", "boot-1", "sample-1"}
	c := capture{
		target:       wait{s, "T102", "T101", "H42", "E71"},
		transactions: []transaction{{s, "T101", "C17", "E72", 100, 180}},
		threads:      []thread{{s, "H42", "C17"}},
		history: []statement{
			{s, "H42", "E60", "previous_read", "op-old", 45},
			{s, "H99", "E71", "other_write", "op-other", 119},
			{s, "H42", "E71", "order_update", "op-7", 120},
		},
		calls: []appCall{
			{s, "C17", "op-old", "R3", "S1", "GET /cart", 1, 40, 60},
			{s, "C88", "op-other", "R5", "S2", "POST /inventory", 1, 110, 140},
			{s, "C17", "op-7", "R8", "S7", "POST /orders/{id}/pay", 2, 115, 132},
			{s, "C17", "op-8", "R8", "S8", "POST /orders/{id}/pay", 2, 170, 185},
		},
	}
	switch name {
	case "matched":
	case "idle":
		c.transactions[0].currentEvent = ""
		c.calls = c.calls[:3]
	case "expired":
		c.history = c.history[:2]
	case "untagged":
		c.history[2].tag = ""
	case "ambiguous":
		extra := c.calls[2]
		extra.trace, extra.attempt = "R9", 1
		c.calls = append(c.calls, extra)
	case "reused":
		c.calls[2] = c.calls[0]
		c.calls[2].tag = "op-7"
	case "restarted":
		c.history[2].boot = "previous-boot"
	case "mismatch":
		c.threads[0].connection = "C99"
	default:
		return capture{}, errors.New("unknown scenario")
	}
	return c, nil
}

func run(name string, out io.Writer) error {
	c, err := example(name)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(correlate(c))
}

func main() {
	name := flag.String("case", "matched", "matched, idle, expired, untagged, ambiguous, reused, restarted or mismatch")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "use -h for the supported cases")
		os.Exit(2)
	}
	if err := run(*name, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
