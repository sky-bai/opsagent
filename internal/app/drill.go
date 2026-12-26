package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

// A drill owns one collection. The draft and review cannot reopen the source.
type drillRun struct {
	Case   string     `json:"case"`
	Stop   string     `json:"stop"`
	Loop   loopResult `json:"loop"`
	Review reflection `json:"review"`
}

func (reg *Registry) drill(ctx context.Context, name string, s Snapshot, rounds int) (drillRun, error) {
	// Only built-in incidents belong to the lab history, even if a file
	// happens to carry the same service name and timestamp.
	l := loopSession{reg: reg, maxRounds: rounds, tokenLimit: loopTokenLimit,
		result: loopResult{Functions: true, RAG: name != ""}}
	if err := l.collect(ctx, s, name); err != nil {
		return drillRun{}, err
	}
	if name == "" {
		name = "file"
		l.result.Report.Source = "本地快照"
	}
	if err := ctx.Err(); err != nil {
		return drillRun{}, err
	}
	d, err := l.draft(ctx, s.Entry, analysisOptions{}, nil)
	if err != nil {
		return drillRun{}, err
	}
	r, err := reviewAnalysis(ctx, d, nil, analysisOptions{}, nil)
	if err != nil {
		return drillRun{}, err
	}
	stop := "checks_complete"
	switch {
	case len(d.Input.Missing) > 0:
		stop = "missing_evidence"
	case len(d.Input.Candidates) == 0:
		stop = "no_candidate"
	}
	return drillRun{Case: name, Stop: stop, Loop: l.result, Review: r}, nil
}

func (reg *Registry) drillCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("drill", flag.ContinueOnError)
	fs.SetOutput(out)
	name := fs.String("case", "", "单个内置场景，默认依次回放 slow、errors、mq、network")
	file := fs.String("file", "", "单个本地脱敏快照，禁用内置历史")
	rounds := fs.Int("max-rounds", loopMaxRounds, "每个场景最多 1 到 3 次离线函数选择，耗尽后按规则完成检查")
	asJSON := fs.Bool("json", false, "输出完整取证与复核记录数组")
	if err := fs.Parse(args); err != nil {
		return err
	}
	emptyInput := false
	fs.Visit(func(f *flag.Flag) {
		if (f.Name == "file" || f.Name == "case") && f.Value.String() == "" {
			emptyInput = true
		}
	})
	if emptyInput || fs.NArg() != 0 || *rounds < 1 || *rounds > loopMaxRounds ||
		*file != "" && *name != "" {
		return errors.New("请使用 drill -h 查看场景与预算范围")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	names := []string{"slow", "errors", "mq", "network"}
	if *name != "" || *file != "" {
		names = []string{*name}
	}
	var results []drillRun
	for _, n := range names {
		var s Snapshot
		var err error
		if *file != "" {
			f, e := os.Open(*file)
			if e != nil {
				return errors.New("无法打开本地快照")
			}
			s, err = reg.load(f)
			f.Close()
			if err != nil {
				return ErrInvalidSnapshot
			}
		} else {
			s, err = reg.example(n)
			if err != nil {
				return err
			}
		}
		result, err := reg.drill(ctx, n, s, *rounds)
		if err != nil {
			return err
		}
		results = append(results, result)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(results)
	}
	var b strings.Builder
	for _, d := range results {
		d.writeText(&b)
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func (d drillRun) writeText(b *strings.Builder) {
	l, r := d.Loop, d.Review
	fmt.Fprintf(b, "[%s] %s  %s  %s\n", d.Case, l.Report.Service, l.Report.Window, l.Mode)
	for i, o := range l.Report.Evidence {
		source := "自动"
		for _, round := range l.Rounds {
			if round.After == i {
				source = round.Source
				if round.Fallback != "" {
					source += " (" + round.Fallback + ")"
				}
				break
			}
		}
		fact := "缺少数据"
		if !o.Missing {
			fact = r.Draft.Input.Facts[o.Tool]
		}
		fmt.Fprintf(b, "  %d. %s [%s]  %s\n", i+1, o.Tool, source, fact)
	}
	for _, check := range l.Rechecked {
		fmt.Fprintf(b, "  历史复核  %s  %s\n", check.ID, check.State)
	}
	if r.Final != nil {
		for _, c := range r.Draft.Input.Candidates {
			switch c.ID {
			case r.Final.Primary:
				fmt.Fprintf(b, "  优先验证  %s  [依据 %s]\n  局限  %s\n", c.Question, strings.Join(c.Support, ", "), c.Limit)
			case r.Final.Alternative:
				fmt.Fprintf(b, "  备选  %s\n", c.Question)
			}
		}
	}
	fmt.Fprintf(b, "  复核  %s\n  停止  %s  %s\n  下一步  %s\n\n", r.Reason, d.Stop, r.Conclusion, r.Next)
}
