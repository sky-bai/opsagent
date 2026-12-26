//go:build linux || darwin

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type shortTailWriter struct{}

func (shortTailWriter) Write([]byte) (int, error) { return 0, nil }

func TestTailRestart(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "secret.log")
	cp := filepath.Join(dir, "secret.cursor")
	args := []string{"tail", "--source", "cri", "--service", "orders-api", "--file", file, "--checkpoint", cp, "--outcome-map", criMap, "--max-bytes", strconv.Itoa(len(criRow))}
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(start, end int, more, partial bool, gap string) {
		t.Helper()
		raw := localOutput(t, args...)
		var b tailReport
		if json.Unmarshal([]byte(raw), &b) != nil || int(b.Start) != start || int(b.End) != end || b.Gap != gap || b.More != more || b.Partial != partial || (b.Result == nil) != (start == end) || b.Result != nil && !strings.Contains(raw, `"http_200_failures":1`) {
			t.Fatal(raw)
		}
	}
	n := len(criRow)
	write(criRow + criRow[:10])
	run(0, n, true, false, "")
	run(n, n, false, true, "")
	old, err := os.ReadFile(cp)
	if err != nil || bytes.Contains(old, []byte("secret")) {
		t.Fatal(err)
	}
	write(criRow + strings.Replace(criRow, "stdout F", "stdout P", 1))
	if err := Run(context.Background(), args, io.Discard); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
	write(criRow + criRow)
	if err := Run(context.Background(), args, shortTailWriter{}); err == nil {
		t.Fatal("ignored short output")
	}
	if now, err := os.ReadFile(cp); err != nil || !bytes.Equal(old, now) {
		t.Fatal("checkpoint moved after failed batch")
	}
	run(n, 2*n, false, false, "")
	run(2*n, 2*n, false, false, "")
	write(criRow)
	run(0, n, false, false, "truncated")
	if err := os.Rename(file, file+".old"); err != nil {
		t.Fatal(err)
	}
	write(criRow)
	run(0, n, false, false, "rotated")
	if err := Run(context.Background(), append(args, "--method", "GET"), io.Discard); err == nil {
		t.Fatal("shared cursor across filters")
	}
}

func TestTailJSONL(t *testing.T) {
	cp := filepath.Join(t.TempDir(), "events.cursor")
	args := []string{"tail", "--source", "outcomes", "--service", "orders-api", "--file", "../../examples/outcomes/orders.jsonl", "--outcome-map", criMap, "--checkpoint", cp}
	if raw := localOutput(t, args...); !strings.Contains(raw, `"matched":6`) || !strings.Contains(raw, `"failure_rate":0.5`) {
		t.Fatal(raw)
	}
	for _, flags := range [][]string{{"--method", "GET"}, {"--max-bytes", "8388609"}, {"--every", "4s"}, {"--checkpoint", "secret"}, {"--source", "cri"}, {"--api-p95-ms", "90"}} {
		if err := Run(context.Background(), append(args, flags...), io.Discard); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal(flags, err)
		}
	}
}
