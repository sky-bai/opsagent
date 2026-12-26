package app

import (
	"errors"
	"flag"
	"strconv"
)

const (
	apiP95Flag       = "api-p95-ms"
	latencyRise      = "延迟升高"
	latencyAtLimit   = "P95 达到绝对阈值"
	latencySustained = "连续两窗 P95 达到绝对阈值"
)

// ValidateAPIP95Threshold applies the same upper bound as the snapshot validator.
// Zero is reserved for clients that did not opt in.
func ValidateAPIP95Threshold(ms int) error {
	if ms <= 0 || ms > 1_000_000_000 {
		return errors.New("api-p95-ms must be between 1 and 1000000000")
	}
	return nil
}

func bindAPIP95(fs *flag.FlagSet, ms *int) {
	fs.Func(apiP95Flag, "可选 API P95 绝对阈值（正整数毫秒），CRI 单窗或增量批次仅按此阈值判断延迟", func(value string) error {
		n, err := strconv.Atoi(value)
		if err != nil {
			return errors.New("api-p95-ms requires an integer")
		}
		if err := ValidateAPIP95Threshold(n); err != nil {
			return err
		}
		*ms = n
		return nil
	})
}

// Share the immutable tool catalog, never a mutable process-wide threshold.
func (r *Registry) withAPIP95(ms int) *Registry {
	if ms == 0 {
		return r
	}
	configured := *r
	configured.apiP95MS = ms
	return &configured
}

// Keep the signal names stable for monitor deduplication. The evidence and
// verification text carry the actual timings and configured threshold.
func absoluteLatency(v map[string]int, ms int) string {
	if ms == 0 || v["p95_ms"] < ms {
		return ""
	}
	if v["previous_p95_ms"] >= ms {
		return latencySustained
	}
	return latencyAtLimit
}

func (h History) apiLatency() bool {
	return h.has("api", latencyRise) || h.apiAtLimit()
}

func (h History) apiAtLimit() bool {
	return h.has("api", latencyAtLimit) || h.has("api", latencySustained)
}
