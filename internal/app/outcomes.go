package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/sky-bai/opsagent/pkg/nginxlog"
	"github.com/sky-bai/opsagent/pkg/outcomes"
)

// A mapping is local to one service and read once per invocation. Its digest
// scopes the private history so a policy change cannot look like recovery.
type outcomeInput struct {
	log, config string
	mapping     *outcomes.Mapping
	scope       string
}

func (in *outcomeInput) bind(fs *flag.FlagSet) {
	fs.StringVar(&in.log, "outcome-log", "", "同服务的业务结果 JSONL 固定导出")
	fs.StringVar(&in.config, "outcome-map", "", "该服务的本地结果码映射 JSON")
}

func (in *outcomeInput) load(service string) error {
	if in.config == "" {
		return nil
	}
	sum := sha256.New()
	mapping, err := readExport(in.config, func(r io.Reader) (*outcomes.Mapping, error) {
		return outcomes.ReadMapping(io.TeeReader(r, sum), service)
	})
	if err != nil {
		return err
	}
	in.mapping = mapping
	in.scope = fmt.Sprintf("/outcomes=%x", sum.Sum(nil))
	return nil
}

type outcomeReport struct {
	outcomes.Result
	Signals []string `json:"signals"`
}

func (in outcomeInput) read(ctx context.Context, o nginxlog.Options) (outcomeReport, error) {
	result, err := readExport(in.log, func(r io.Reader) (outcomes.Result, error) {
		return outcomes.Read(ctx, r, outcomes.Options{Service: o.Service, End: o.End, Duration: o.Duration, Mapping: in.mapping})
	})
	if err != nil {
		return outcomeReport{}, err
	}
	return outcomeReport{Result: result, Signals: outcomeSignals(result.Failure, result.HTTP200Failures, result.Errors5xx, result.Matched)}, nil
}

// These are independent observations. A single request can count in both
// dimensions. Cancellations and unmapped codes are never business failures.
func outcomeSignals(failures, failed200, http5xx, matched int) []string {
	signals := []string{}
	switch {
	case failed200 > 0:
		signals = append(signals, "HTTP 200 中存在业务失败")
	case failures > 0:
		signals = append(signals, "存在业务失败")
	}
	if matched > 0 && http5xx*100 >= matched {
		signals = append(signals, "业务结果导出中 5xx 比例偏高")
	}
	return signals
}

func (r outcomeReport) metrics() map[string]int {
	return map[string]int{
		"matched": r.Matched, "success": r.Success, "failure": r.Failure, "cancelled": r.Cancelled,
		"unknown": r.Unknown, "decidable": r.Decidable, "http_200_failures": r.HTTP200Failures, "errors_5xx": r.Errors5xx,
	}
}

func outcomeCounts(v map[string]int) string {
	rate := "不可计算"
	if v["decidable"] > 0 {
		rate = fmt.Sprintf("%.2f%%", 100*float64(v["failure"])/float64(v["decidable"]))
	}
	return fmt.Sprintf("业务结果 %d 条，成功 %d，失败 %d（其中 HTTP 200 有 %d），取消 %d，未知 %d，HTTP 5xx 共 %d。业务失败率 %s（分母为成功与失败共 %d 条）。", v["matched"], v["success"], v["failure"], v["http_200_failures"], v["cancelled"], v["unknown"], v["errors_5xx"], rate, v["decidable"])
}

func (r outcomeReport) summary() string {
	text := outcomeCounts(r.metrics())
	if len(r.Signals) > 0 {
		text += "\n" + strings.Join(r.Signals, "、") + "。" + outcomeVerify
	}
	return text
}

const outcomeVerify = "核对业务分类、样本覆盖及预期拒绝，再按请求核实失败原因。HTTP 与业务计数可能重叠。"

func (in outcomeInput) diagnose(ctx context.Context, opts nginxlog.Options, asJSON bool, out io.Writer) error {
	r, err := in.read(ctx, opts)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(r)
	}
	_, err = fmt.Fprintf(out, "OpsAgent · %s · 业务结果 [%s, %s)\n%s\n", opts.Service, r.Start, r.End, r.summary())
	return err
}
