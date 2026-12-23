package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"strings"
	"time"
)

// 当前证据与旧复盘分栏。命中不会修改下一步选择，也不会发起模型请求。
type memoryView struct {
	Environment string           `json:"environment"`
	Service     string           `json:"service"`
	AsOf        time.Time        `json:"as_of"`
	Current     History          `json:"current_observations"`
	Allowed     []string         `json:"allowed"`
	Leads       []historicalLead `json:"historical_leads"`
}

func (reg *Registry) memoryCLI(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 || (args[0] != "save" && args[0] != "recall" && args[0] != "search" && args[0] != "rag") {
		return errors.New("请使用 memory save|recall|search|rag -h")
	}
	flags := flag.NewFlagSet("memory "+args[0], flag.ContinueOnError)
	flags.SetOutput(out)
	path := flags.String("db", "", "独立的本地复盘库路径，不能使用告警任务库")
	var review, env, name, after string
	var opts searchOptions
	var reply *string
	if args[0] == "save" {
		flags.StringVar(&review, "review", "", "已人工确认的脱敏复盘 JSON 路径")
	} else {
		flags.StringVar(&env, "env", "", "当前环境")
		flags.StringVar(&name, "case", "", "内置虚构场景名")
		flags.StringVar(&after, "after", "", "已读工具顺序，如 api,logs,db")
	}
	if args[0] == "search" || args[0] == "rag" {
		flags.StringVar(&opts.query, "query", "", "教学向量名称，选 wait、upstream 或 timeout")
		flags.Float64Var(&opts.minScore, "min-score", 0.75, "最低相似度，范围 0 到 1")
		flags.IntVar(&opts.top, "top", 3, "最多返回 1 到 3 条")
	}
	if args[0] == "rag" {
		flags.Func("reply", "可选的模拟回复 JSON，仅用于离线校验", func(value string) error {
			reply = &value
			return nil
		})
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || strings.TrimSpace(*path) == "" {
		return errors.New("需要 -db 指定独立记忆库，不能有多余参数")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if args[0] == "save" {
		if review == "" {
			return errors.New("需要 -review 指定复盘文件")
		}
		f, err := os.Open(review)
		if err != nil {
			return err
		}
		defer f.Close()
		id, err := reg.saveReview(*path, f)
		if err != nil {
			return err
		}
		return enc.Encode(map[string]string{"incident_id": id, "status": "stored"})
	}
	if !alertLabel.MatchString(env) || name == "" || after == "" {
		return errors.New("需要有效的 -env、-case 和 -after")
	}
	s, err := reg.example(name)
	if err != nil {
		return err
	}
	step, err := replayNext(ctx, s, strings.Split(after, ","), nil)
	if err != nil {
		return err
	}
	if args[0] == "search" || args[0] == "rag" {
		result, err := reg.search(*path, env, s, step, opts)
		if err != nil {
			return err
		}
		if args[0] == "rag" {
			preview, err := reg.previewRAG(result, reply)
			if err != nil {
				return err
			}
			return enc.Encode(preview)
		}
		return enc.Encode(result)
	}
	hits, err := reg.recall(*path, env, s.Service, s.Entry, s.Start, step)
	if err != nil {
		return err
	}
	return enc.Encode(memoryView{Environment: env, Service: s.Service, AsOf: s.Start, Current: step.Observations, Allowed: step.Allowed, Leads: hits})
}
