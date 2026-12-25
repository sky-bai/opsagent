// Command correlation reconstructs one synchronous request from a finite span export.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/sky-bai/opsagent/pkg/correlation"
)

func writeReport(in io.Reader, out io.Writer, trace string) error {
	r, err := correlation.Replay(in, trace)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

func run() error {
	trace := flag.String("trace", "", "trace ID to select from the sanitized JSON Lines export on stdin")
	flag.Parse()
	if flag.NArg() != 0 {
		return errors.New("read a single export from stdin")
	}
	return writeReport(os.Stdin, os.Stdout, *trace)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
