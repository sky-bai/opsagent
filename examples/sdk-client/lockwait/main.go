// Command lockwait analyzes a bounded, pseudonymized InnoDB wait snapshot offline.
package main

import (
	"bytes"
	"embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
)

//go:embed testdata/*.csv
var samples embed.FS

const (
	maxBytes = 64 << 10
	maxRows  = 1024
	maxNodes = 256
)

var alias = regexp.MustCompile(`^T[1-9][0-9]{0,3}$`)

func readEdges(in io.Reader) ([]edge, error) {
	data, err := io.ReadAll(io.LimitReader(in, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return nil, errors.New("cannot read snapshot or exceeds 64 KiB")
	}
	reader := csv.NewReader(bytes.NewReader(data))
	header, err := reader.Read()
	if err != nil || !slices.Equal(header, []string{"waiter", "blocker"}) {
		return nil, errors.New("expected waiter,blocker header")
	}
	var rows []edge
	nodes := map[string]bool{}
	for {
		row, err := reader.Read()
		if err == io.EOF {
			return rows, nil
		}
		if err != nil || !alias.MatchString(row[0]) || !alias.MatchString(row[1]) || row[0] == row[1] {
			return nil, fmt.Errorf("invalid transaction pair at record %d", len(rows)+2)
		}
		nodes[row[0]], nodes[row[1]] = true, true
		if len(nodes) > maxNodes || len(rows) >= maxRows {
			return nil, errors.New("snapshot exceeds 256 transactions or 1024 pairs")
		}
		rows = append(rows, edge{row[0], row[1]})
	}
}

func run(name string, complete bool, in io.Reader, out io.Writer) error {
	if name != "stdin" {
		if complete {
			return errors.New("-complete is only valid with -case stdin")
		}
		switch name {
		case "chain", "multi", "cycle", "partial", "mixed", "quiet":
			data, err := samples.ReadFile("testdata/" + name + ".csv")
			if err != nil {
				return err
			}
			in = bytes.NewReader(data)
			complete = name != "partial"
		default:
			return errors.New("unknown example")
		}
	}
	rows, err := readEdges(in)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(analyze(rows, complete))
}

func main() {
	name := flag.String("case", "chain", "chain, multi, cycle, partial, mixed, quiet or stdin")
	complete := flag.Bool("complete", false, "declare one unfiltered, untruncated snapshot on stdin")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "unexpected arguments")
		os.Exit(2)
	}
	if err := run(*name, *complete, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
