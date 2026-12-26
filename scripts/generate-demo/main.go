// Command generate-demo exports only the CLI's built-in fictional cases.
// From the repository root, run go run ./scripts/generate-demo [-check].
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/sky-bai/opsagent/internal/app"
)

const output = "site/reports.js"

func main() {
	check := flag.Bool("check", false, "fail if site/reports.js is stale without modifying it")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := generate(output, *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func generate(path string, check bool) error {
	ctx := context.Background()
	var list bytes.Buffer
	if err := app.Run(ctx, []string{"-list"}, &list); err != nil {
		return err
	}
	// Keep all report fields, even those that the presentation layer does not use.
	reports := make(map[string]json.RawMessage)
	for _, name := range strings.Fields(list.String()) {
		var buf bytes.Buffer
		if err := app.Run(ctx, []string{"-case", name, "-json"}, &buf); err != nil {
			return fmt.Errorf("case %s: %w", name, err)
		}
		reports[name] = buf.Bytes()
	}
	if len(reports) == 0 {
		return fmt.Errorf("no built-in cases")
	}
	raw, err := json.MarshalIndent(reports, "", "  ")
	if err != nil {
		return err
	}
	data := []byte("window.OPS_REPORTS = " + string(raw) + ";\n")
	if !check {
		return os.WriteFile(path, data, 0644)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, data) {
		return fmt.Errorf("%s is stale, run go run ./scripts/generate-demo", path)
	}
	return nil
}
