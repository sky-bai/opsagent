package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// These targets describe two diagnostic questions, not ground-truth causes.
// A missing Redis observation counts only for the explicit gap check.
type benchmarkCase struct {
	name             string
	follow, coverage [2]string
}

var benchmarkCases = []benchmarkCase{
	{"cache", [2]string{"redis", "origin"}, [2]string{"redis", "db"}},
	{"control", [2]string{"db", "sql"}, [2]string{"db", "sql"}},
	{"normal-hit", [2]string{"redis", "db"}, [2]string{"redis", "db"}},
	{"missing", [2]string{"missing:redis", "db"}, [2]string{"missing:redis", "db"}},
}

func reached(h History, targets [2]string) bool {
	for _, target := range targets {
		name, missing := strings.CutPrefix(target, "missing:")
		o := h.get(name)
		if o.Tool == "" || o.Missing != missing {
			return false
		}
	}
	return true
}

type comparisonRow struct {
	Case     string   `json:"case"`
	Strategy string   `json:"strategy"`
	Path     []string `json:"path"`
	Follow   bool     `json:"follow_up"`
	Coverage bool     `json:"coverage"`
	Stop     string   `json:"stop_reason"`
	Requests int      `json:"request_attempts"`
	Tokens   uint64   `json:"known_tokens"`
	Elapsed  int64    `json:"elapsed_ns"`
}
type comparison struct {
	Budget int             `json:"read_budget"`
	Rows   []comparisonRow `json:"rows"`
}

// Each row gets a fresh history. Timing includes decision, reads and reporting,
// excludes fixture setup, target checks, output encoding and process startup.
func (reg *Registry) compareOne(ctx context.Context, c benchmarkCase, strategy string, budget int, key string, rt http.RoundTripper) (comparisonRow, error) {
	row := comparisonRow{Case: c.name, Strategy: strategy}
	s, read, err := reg.planFixture(c.name)
	if err != nil {
		return row, err
	}
	var h History
	start := time.Now()
	if first, ok := strings.CutPrefix(strategy, "team:"); ok {
		r, err := supervise(ctx, s, read, budget, first)
		if err != nil {
			return row, err
		}
		h, row.Stop = r.Report.Evidence, r.Stop
	} else {
		r := planRun{Mode: strategy, Budget: budget}
		if model, ok := strings.CutPrefix(strategy, "model:"); ok {
			r.Mode, r.model = "live", model
		}
		if err := r.execute(ctx, s, read, key, rt); err != nil {
			return row, err
		}
		h, row.Stop, row.Requests, row.Tokens = r.Report.Evidence, r.Stop, r.Requests, r.Tokens
	}
	row.Elapsed = time.Since(start).Nanoseconds()
	for _, o := range h {
		row.Path = append(row.Path, o.Tool)
	}
	row.Follow = reached(h, c.follow)
	row.Coverage = reached(h, c.coverage)
	return row, nil
}

func (reg *Registry) compareCLI(ctx context.Context, args []string, out io.Writer, rt http.RoundTripper) error {
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	fs.SetOutput(out)
	budget := fs.Int("budget", 5, "每场每策略的工具读取上限 1～7")
	live := fs.Bool("live", false, "配合 -models 向 Ollama Cloud 发出最多八次可能计费的排序请求，仅使用虚构数据")
	models := fs.String("models", "", "选填两个不同的云端模型名，逗号分隔，仅与 -live 一起使用")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *budget < 1 || *budget > 7 || (*live != (*models != "")) {
		return errors.New("请使用 compare -h 查看参数")
	}
	strategies := []string{"static", "offline", "team:cache", "team:database"}
	key := ""
	if *live {
		a, b, ok := strings.Cut(*models, ",")
		valid := regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./:-]{0,95}$`)
		if !ok || strings.EqualFold(a, b) || !valid.MatchString(a) || !valid.MatchString(b) {
			return errors.New("需要两个不同的云端模型名")
		}
		key = os.Getenv(ollamaCloud.keyEnv)
		if key == "" || strings.ContainsAny(key, " \r\n\t") || strings.Contains(*models, key) {
			return errors.New("请仅在本机环境中设置 OLLAMA_API_KEY")
		}
		strategies = append(strategies, "model:"+a, "model:"+b)
	}
	result := comparison{Budget: *budget}
	for _, c := range benchmarkCases {
		for _, strategy := range strategies {
			row, err := reg.compareOne(ctx, c, strategy, *budget, key, rt)
			if err != nil {
				return err
			}
			result.Rows = append(result.Rows, row)
		}
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(result)
}
