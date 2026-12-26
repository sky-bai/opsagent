// Command markdown turns a single offline snapshot into a Markdown handoff.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/sky-bai/opsagent/pkg/sdk"
)

const maxBytes = 64 << 10

func handoff(r sdk.Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 排障交接 · `%s`\n\n- 时间窗：%s\n- 状态：%s\n", r.Service, r.Window, r.Status)
	b.WriteString("\n## 证据（按读取顺序）\n\n")
	for i, obs := range r.Evidence {
		detail := "已读取"
		if obs.Missing {
			detail = "缺失"
		} else if len(obs.Signals) > 0 {
			detail = strings.Join(obs.Signals, "、")
		}
		fmt.Fprintf(&b, "%d. `%s`：%s\n", i+1, obs.Tool, detail)
	}
	b.WriteString("\n## 待验证的假设\n")
	if len(r.Findings) == 0 {
		b.WriteString("\n当前证据未形成假设。未读取或缺失的环节仍需核实。\n")
	}
	for _, f := range r.Findings {
		fmt.Fprintf(&b, "\n### %s\n\n- 依据：`%s`\n- 复核：%s\n",
			f.Hypothesis, strings.Join(f.Sources, "`、`"), f.Verify)
	}
	return b.String()
}

func run(in io.Reader, out, stderr io.Writer) int {
	raw, err := io.ReadAll(io.LimitReader(in, maxBytes+1))
	if err != nil {
		fmt.Fprintln(stderr, "cannot read snapshot")
		return 1
	}
	if len(raw) > maxBytes {
		fmt.Fprintln(stderr, "snapshot exceeds 64 KiB")
		return 1
	}
	report, err := sdk.New().DiagnoseJSON(context.Background(), raw)
	if err != nil {
		fmt.Fprintln(stderr, "invalid snapshot")
		return 1
	}
	if _, err := io.WriteString(out, handoff(report)); err != nil {
		fmt.Fprintln(stderr, "cannot write handoff")
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Stdin, os.Stdout, os.Stderr))
}
