package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/sky-bai/opsagent/examples"
)

var demoRunbook = examples.Runbook()

type documentChunk struct {
	Number int    `json:"number"`
	Lines  []int  `json:"source_lines"`
	Runes  int    `json:"runes"`
	Text   string `json:"text"`
}

type chunkView struct {
	Source      string          `json:"source"`
	Mode        string          `json:"mode"`
	Size        int             `json:"size"`
	Overlap     int             `json:"overlap"`
	Find        string          `json:"find"`
	SourceRunes int             `json:"source_runes"`
	TotalChunks int             `json:"total_chunks"`
	TotalRunes  int             `json:"total_chunk_runes"`
	Chunks      []documentChunk `json:"chunks"`
}

// 先统计全部块，再按字面子串选择展示内容。过滤不会改变块编号或总量。
func (v *chunkView) add(text string, lines []int) error {
	n := utf8.RuneCountInString(text)
	v.TotalChunks++
	v.TotalRunes += n
	if v.TotalChunks > 2048 || v.TotalRunes > 256<<10 {
		return errors.New("分块输出过大，请减少重叠或缩短文档")
	}
	if strings.Contains(text, v.Find) {
		v.Chunks = append(v.Chunks, documentChunk{Number: v.TotalChunks, Lines: lines, Runes: n, Text: text})
	}
	return nil
}

func (v *chunkView) fixed(text string) error {
	chars := []rune(text)
	line := 1
	for start := 0; start < len(chars); {
		end := min(start+v.Size, len(chars))
		part := string(chars[start:end])
		lines := []int{line}
		for i, c := range chars[start:end] {
			if c == '\n' && start+i+1 < end {
				lines = append(lines, lines[len(lines)-1]+1)
			}
		}
		if err := v.add(part, lines); err != nil {
			return err
		}
		if end == len(chars) {
			break
		}
		next := end - v.Overlap
		line += strings.Count(string(chars[start:next]), "\n")
		start = next
	}
	return nil
}

// 只接受约定的手册格式。核查行应可独立阅读，条件与限制随每个子块重复。
func (v *chunkView) sections(text string) error {
	lines := strings.Split(text, "\n")
	has := func(i int, prefix string) bool {
		return i < len(lines) && strings.HasPrefix(lines[i], prefix) && strings.TrimSpace(lines[i][len(prefix):]) != ""
	}
	for i := 0; i < len(lines); {
		if strings.TrimSpace(lines[i]) == "" {
			i++
			continue
		}
		if !has(i, "## ") || !has(i+1, "适用：") || !has(i+2, "核查：") {
			return fmt.Errorf("第 %d 行起需要二级标题、适用条件与至少一行核查内容", i+1)
		}
		limit := i + 2
		for has(limit, "核查：") {
			limit++
		}
		if !has(limit, "限制：") {
			return fmt.Errorf("第 %d 行需要限制说明", limit+1)
		}
		base := utf8.RuneCountInString(lines[i]) + utf8.RuneCountInString(lines[i+1]) + utf8.RuneCountInString(lines[limit]) + 2
		for start := i + 2; start < limit; {
			end, n := start, base
			for end < limit {
				extra := 1 + utf8.RuneCountInString(lines[end])
				if n+extra > v.Size {
					break
				}
				n += extra
				end++
			}
			if end == start {
				return fmt.Errorf("第 %d 行核查项加上标题、条件与限制需要至少 %d 个字符，请增大 -size 或改写原文", start+1, base+1+utf8.RuneCountInString(lines[start]))
			}
			refs := []int{i + 1, i + 2}
			for pos := start; pos < end; pos++ {
				refs = append(refs, pos+1)
			}
			refs = append(refs, limit+1)
			part := strings.Join(lines[i:i+2], "\n") + "\n" + strings.Join(lines[start:end], "\n") + "\n" + lines[limit]
			if err := v.add(part, refs); err != nil {
				return err
			}
			start = end
		}
		i = limit + 1
	}
	return nil
}

func chunkCLI(ctx context.Context, args []string, out io.Writer) error {
	v := chunkView{Source: "examples/runbook.md", Chunks: []documentChunk{}}
	fs := flag.NewFlagSet("chunk", flag.ContinueOnError)
	fs.SetOutput(out)
	path := fs.String("file", "", "本地 UTF-8 脱敏文本，默认使用内置虚构手册")
	fs.StringVar(&v.Mode, "mode", "section", "section 按手册结构，fixed 按固定字符数")
	fs.IntVar(&v.Size, "size", 100, "每块最多包含的 Unicode 码点数，含换行")
	fs.IntVar(&v.Overlap, "overlap", 0, "仅 fixed 模式，相邻块重叠的码点数")
	fs.StringVar(&v.Find, "find", "", "只展示含此字面子串的块，区分大小写")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || (v.Mode != "fixed" && v.Mode != "section") || v.Size < 1 || v.Size > 65536 ||
		v.Overlap < 0 || v.Overlap >= v.Size || (v.Mode == "section" && v.Overlap != 0) {
		return errors.New("请检查 -mode 和 -size（1 到 65536），仅 fixed 允许非零重叠且须小于块长")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	text := demoRunbook
	if *path != "" {
		f, err := os.Open(*path)
		if err != nil {
			return err
		}
		defer f.Close()
		raw, err := io.ReadAll(io.LimitReader(f, 65537))
		if err != nil {
			return err
		}
		text = string(raw)
		v.Source = filepath.Base(*path)
	}
	if len(text) > 65536 || !utf8.ValidString(text) || strings.TrimSpace(text) == "" {
		return errors.New("请输入 64 KiB 以内的非空 UTF-8 文本")
	}
	text = strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	v.SourceRunes = utf8.RuneCountInString(text)
	if v.Mode == "fixed" {
		if err := v.fixed(text); err != nil {
			return err
		}
	} else if err := v.sections(text); err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
