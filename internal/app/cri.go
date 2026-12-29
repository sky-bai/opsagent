package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/sky-bai/opsagent/pkg/outcomes"
)

func bindCRIMessage(fs *flag.FlagSet, dst *string) {
	singleString(fs, dst, "cri-request-message", "仅 CRI 混合日志，精确匹配顶层 message，指定路由或使用自动发现，duration 单位为毫秒")
}

// Keep existing history and checkpoint bindings unchanged for the default schema.
func criMessageScope(message string) string {
	if message == "" {
		return ""
	}
	return "\x00request-ms=" + message
}

type criReport struct {
	outcomes.CRIResult
	Signals []string `json:"signals"`
}

func (r criReport) metrics() map[string]int {
	m := outcomeReport{Result: r.Result}.metrics()
	m["stdout"], m["stderr"] = r.Stdout, r.Stderr
	m["p50_ms"], m["p95_ms"], m["p99_ms"] = r.P50MS, r.P95MS, r.P99MS
	return m
}

// A CRI input provides one window or one batch. Never invent a baseline for
// the relative rule or imply that consecutive batches are equal windows.
func criSignals(v map[string]int, threshold int) []string {
	labels := outcomeSignals(v["failure"], v["http_200_failures"], v["errors_5xx"], v["matched"])
	if threshold > 0 && v["matched"] > 0 && v["p95_ms"] >= threshold {
		labels = append(labels, latencyAtLimit)
	}
	return labels
}

func readCRI(ctx context.Context, r io.Reader, opts outcomes.CRIOptions, threshold int) (criReport, error) {
	a, err := outcomes.ReadCRI(ctx, r, opts)
	if err != nil {
		return criReport{}, err
	}
	result := criReport{CRIResult: a}
	result.Signals = criSignals(result.metrics(), threshold)
	return result, nil
}

func criExport(ctx context.Context, path string, opts outcomes.CRIOptions, threshold int) (criReport, error) {
	return readExport(path, func(r io.Reader) (criReport, error) { return readCRI(ctx, r, opts, threshold) })
}

func diagnoseCRI(ctx context.Context, path string, opts outcomes.CRIOptions, threshold int, asJSON bool, out io.Writer) error {
	opts.LatencyThresholdMS = threshold
	r, err := criExport(ctx, path, opts, threshold)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(r)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "OpsAgent · CRI [%s, %s)\n", r.Start, r.End)
	fmt.Fprintf(&b, "共 %d 行，筛除 %d 行，窗外 %d 行，窗内 stdout %d 行，stderr %d 行。\n", r.Lines, r.Filtered, r.Outside, r.Stdout, r.Stderr)
	fmt.Fprintf(&b, "P50 %d ms，P95 %d ms，P99 %d ms\n%s\n", r.P50MS, r.P95MS, r.P99MS, outcomeCounts(r.metrics()))
	if l := r.LatencyLimit; l != nil {
		fmt.Fprintf(&b, "请求耗时 >= %d ms 的占比为 %d/%d (%.2f%%)\n", l.ThresholdMS, l.AtOrAbove, r.Matched, l.Rate*100)
	}
	if len(r.Signals) > 0 {
		fmt.Fprintln(&b, strings.Join(r.Signals, "、"))
	}
	_, err = io.WriteString(out, b.String())
	return err
}

func (c monitorConfig) criOptions(end time.Time) outcomes.CRIOptions {
	return outcomes.CRIOptions{Options: outcomes.Options{Service: c.service, End: end, Duration: c.window, Mapping: c.outcomes.mapping}, Route: c.route, Method: c.method, RequestMessage: c.criMessage}
}

func (c monitorConfig) criScope() string {
	if c.stream.discover {
		scope := fmt.Sprintf("/discovery-v1=%x", sha256.Sum256([]byte(fmt.Sprint(c.window, "/", c.stream.showTemplates, criMessageScope(c.criMessage), c.rules.binding))))
		if c.stream.rca {
			scope += "/rca-v1"
			if c.aiInvestigate {
				scope += "/ai-investigate-v1"
			}
			if c.book != nil {
				scope += fmt.Sprintf("/casebook-v1=%x", sha256.Sum256([]byte(c.caseEnv+"\x00"+c.service)))
			}
		}
		return scope
	}
	if len(c.stream.routes) > 0 {
		return fmt.Sprintf("/cri-multi-v1=%x", sha256.Sum256([]byte(c.stream.routeKey()+"\x00"+c.window.String()+criMessageScope(c.criMessage))))
	}
	return fmt.Sprintf("/cri=%x", sha256.Sum256([]byte(c.method+"\x00"+c.route+"\x00"+c.window.String()+criMessageScope(c.criMessage))))
}
