package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func runChunks(t *testing.T, args ...string) chunkView {
	t.Helper()
	var out bytes.Buffer
	if err := cli(context.Background(), append([]string{"chunk"}, args...), &out); err != nil {
		t.Fatal(err)
	}
	var got chunkView
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, c := range got.Chunks {
		if c.Runes != utf8.RuneCountInString(c.Text) || c.Runes > got.Size || c.Runes == 0 || !strings.Contains(c.Text, got.Find) {
			t.Fatal(c)
		}
	}
	return got
}

func TestChunkDemo(t *testing.T) {
	fixed := runChunks(t, "-mode", "fixed", "-find", "MySQL")
	if fixed.SourceRunes != 293 || fixed.TotalRunes != 293 || fixed.TotalChunks != 3 || len(fixed.Chunks) != 1 ||
		!strings.HasSuffix(fixed.Chunks[0].Text, "限") {
		t.Fatal(fixed)
	}
	overlap := runChunks(t, "-mode", "fixed", "-overlap", "20", "-find", "MySQL")
	if overlap.TotalRunes != 353 || overlap.TotalChunks != 4 || len(overlap.Chunks) != 2 ||
		!strings.Contains(overlap.Chunks[1].Text, "## MQ") || overlap.Chunks[1].Lines[0] != 4 {
		t.Fatal(overlap)
	}
	structured := runChunks(t, "-mode", "section", "-find", "MySQL")
	if structured.TotalRunes != 348 || structured.TotalChunks != 4 || len(structured.Chunks) != 1 {
		t.Fatal(structured)
	}
	src := strings.Split(demoRunbook, "\n")
	c := structured.Chunks[0]
	if c.Number != 2 || c.Runes != 91 || !slices.Equal(c.Lines, []int{1, 2, 4, 5}) ||
		c.Text != strings.Join([]string{src[0], src[1], src[3], src[4]}, "\n") {
		t.Fatal(c)
	}
	large := runChunks(t, "-size", "119")
	if large.TotalChunks != 3 || large.TotalRunes != 289 || large.Chunks[0].Runes != 119 {
		t.Fatal(large)
	}
	empty := runChunks(t, "-find", "mysql")
	if empty.Chunks == nil || len(empty.Chunks) != 0 || empty.TotalChunks != 4 {
		t.Fatal(empty)
	}
}

func TestChunkProvenance(t *testing.T) {
	src := strings.Split(demoRunbook, "\n")
	for _, size := range []string{"91", "100", "118", "119", "65536"} {
		view := runChunks(t, "-size", size)
		seen := map[int]int{}
		for _, c := range view.Chunks {
			var parts []string
			for _, n := range c.Lines {
				seen[n]++
				parts = append(parts, src[n-1])
			}
			if strings.Join(parts, "\n") != c.Text || !strings.HasPrefix(parts[0], "## ") ||
				!strings.HasPrefix(parts[1], "适用：") || !strings.HasPrefix(parts[len(parts)-1], "限制：") {
				t.Fatal(c)
			}
		}
		for i, line := range src {
			if line != "" && seen[i+1] == 0 || strings.HasPrefix(line, "核查：") && seen[i+1] != 1 {
				t.Fatal(line, seen)
			}
		}
	}
}

func TestChunkUnicode(t *testing.T) {
	file := filepath.Join(t.TempDir(), "中文.md")
	if err := os.WriteFile(file, []byte("存储🚀\r\n慢！\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	v := runChunks(t, "-mode", "fixed", "-size", "3", "-overlap", "1", "-file", file)
	if v.Source != "中文.md" || v.SourceRunes != 6 || len(v.Chunks) != 3 ||
		v.Chunks[0].Text != "存储🚀" || v.Chunks[1].Text != "🚀\n慢" || v.Chunks[2].Text != "慢！" ||
		!slices.Equal(v.Chunks[1].Lines, []int{1, 2}) || !slices.Equal(v.Chunks[2].Lines, []int{2}) {
		t.Fatal(v)
	}
	exact := runChunks(t, "-mode", "fixed", "-file", file, "-size", "6", "-overlap", "5")
	if len(exact.Chunks) != 1 {
		t.Fatal(exact)
	}
}

func TestChunkInvalid(t *testing.T) {
	file := filepath.Join(t.TempDir(), "manual.md")
	for _, tc := range []struct {
		body string
		args []string
	}{
		{"", nil}, {" \n", nil}, {"\xff", []string{"-mode", "fixed"}},
		{strings.Repeat("a", 65537), []string{"-mode", "fixed"}},
		{strings.Repeat("a", 2049), []string{"-mode", "fixed", "-size", "1"}},
		{strings.Repeat("a", 2000), []string{"-mode", "fixed", "-size", "1000", "-overlap", "999"}},
		{"## 标题\n适用：条件\n核查：检查", nil},
		{"## 标题\n适用：\n核查：检查\n限制：示例", nil},
		{demoRunbook + "\n未识别的段落", nil},
		{demoRunbook, []string{"-size", "90"}},
	} {
		if err := os.WriteFile(file, []byte(tc.body), 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := cli(context.Background(), append([]string{"chunk", "-file", file}, tc.args...), &out); err == nil || out.Len() != 0 {
			t.Fatal(tc.args, err, out.Len())
		}
	}
	for _, args := range [][]string{{"-mode", "invalid"}, {"-size", "0"}, {"-size", "65537"}, {"-overlap", "1"}, {"-mode", "fixed", "-overlap", "-1"}, {"-mode", "fixed", "-overlap", "100"}, {"-model", "x"}, {"extra"}} {
		var out bytes.Buffer
		if err := cli(context.Background(), append([]string{"chunk"}, args...), &out); err == nil {
			t.Fatal(args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	if err := cli(ctx, []string{"chunk"}, &out); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
