package victorialogs

import (
	"bytes"
	"context"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sky-bai/opsagent/pkg/applog"
)

// A second pass partitions only "other". Keep the original four signals first.
// Match hints, not identifiers. No expression or free text comes from callers.
var extraSignals = []struct{ alias, expression string }{
	{"db_lock", "deadlock|lock wait|database is locked|死锁"},
	{"pool", "connection pool|pool exhausted|too many connections|连接池"},
	{"cache", "redis|memcache|cache miss|缓存"},
	{"queue", "rabbitmq|kafka|amqp|message queue|消息队列"},
	{"resource", "out of memory|no space left|too many open files|resource exhausted|内存不足"},
	{"validation", "invalid (argument|param)|validation failed|参数错误|参数校验"},
	{"not_found", "not found|no rows|does not exist|不存在|未找到"},
	{"auth", "unauth|forbidden|permission denied|access denied|鉴权失败|无权限"},
	{"upstream", "upstream|bad gateway|rpc error|service unavailable|上游"},
}

var allSignals = slices.Concat(fixedSignals, extraSignals)

// ClusterCount includes all fixed signals and the remaining "other" bucket.
func (c PatternConfig) ClusterCount() int {
	return len(allSignals) + 1
}

// Treat the output as ordinary per-pattern counters in the shared strict
// parser. Validate the original scope rather than the derived projection.
func (c PatternConfig) clusterProjection() (PatternConfig, error) {
	c = c.normalized()
	if c.Endpoint == "" {
		c.Endpoint = "http://127.0.0.1"
	}
	if !c.ClassifyErrors || c.Validate() != nil {
		return PatternConfig{}, errConfig
	}
	c.ClassifyErrors = false
	c.Patterns = make([]string, 0, c.ClusterCount()-1)
	for _, sig := range allSignals {
		key := "p" + strconv.Itoa(len(c.Patterns))
		for _, name := range []string{c.ServiceField, c.LevelField, c.NamespaceField} {
			if strings.EqualFold(key, name) {
				return PatternConfig{}, errConfig
			}
		}
		c.Patterns = append(c.Patterns, sig.alias)
	}
	return c, nil
}

// ClusterFilter returns only the message expression for one fixed bucket,
// including other. Scope it to the same services, error levels and window as
// ClusterQuery before using it. Arbitrary expressions are never accepted.
func (c PatternConfig) ClusterFilter(alias string) (string, error) {
	if !c.ClassifyErrors || c.PatternField != "" || len(c.Patterns) != 0 {
		return "", errConfig
	}
	var prior []string
	for _, sig := range allSignals {
		if alias == sig.alias {
			condition := clusterRegex(sig.expression)
			if len(prior) > 0 {
				condition += " AND NOT " + clusterRegex(strings.Join(prior, "|"))
			}
			return condition, nil
		}
		prior = append(prior, sig.expression)
	}
	if alias == "other" {
		return "NOT " + clusterRegex(strings.Join(prior, "|")), nil
	}
	return "", errConfig
}

func clusterRegex(expr string) string {
	return "_msg:~" + strconv.Quote("(?i)("+expr+")")
}

// ClusterQuery builds a first-match breakdown of the error count for each
// service. Use the same start and end as HTTP parameters. Subsequent matches
// exclude all earlier signals with a single fixed RE2 alternation.
func (c PatternConfig) ClusterQuery(start, end time.Time) (string, error) {
	projection, err := c.clusterProjection()
	if err != nil {
		return "", err
	}
	base := projection
	base.Patterns = nil
	q, err := base.Query(start, end)
	if err != nil {
		return "", err
	}
	// The allowlist is exact. Compact large sets before URL encoding.
	if len(base.Services) > 1 {
		names := make([]string, len(base.Services))
		for i, name := range base.Services {
			names[i] = strconv.Quote(name)
		}
		_, suffix, ok := strings.Cut(q, ")")
		if !ok {
			return "", errConfig
		}
		q = strconv.Quote(base.ServiceField) + ":in(" + strings.Join(names, ",") + ")" + suffix
	}
	failed := strconv.Quote(base.LevelField) + `:~"(?i)^(err|error|fatal|panic|dpanic|critical)$"`
	var b strings.Builder
	b.WriteString(q)
	for i, alias := range projection.Patterns {
		cond, err := c.ClusterFilter(alias)
		if err != nil {
			return "", err
		}
		b.WriteString(", count() if (" + failed + " AND " + cond + ") as p" + strconv.Itoa(i))
	}
	return b.String(), nil
}

// ParseClusters validates a complete ClusterQuery response. As with Parse,
// reject failed, truncated or partial responses before passing their body.
func (c PatternConfig) ParseClusters(body []byte) ([]PatternWindow, error) {
	p, err := c.clusterProjection()
	if err != nil {
		return nil, err
	}
	if len(body) > applog.MaxBytes {
		return nil, ErrLimit
	}
	return p.scanPatterns(context.Background(), bytes.NewReader(body))
}

// ReadClusters executes exactly one bounded query. It never reads raw messages.
func (c PatternConfig) ReadClusters(ctx context.Context, start, end time.Time) ([]PatternWindow, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.Endpoint == "" {
		return nil, errConfig
	}
	q, err := c.ClusterQuery(start, end)
	if err != nil {
		return nil, err
	}
	projection, err := c.clusterProjection()
	if err != nil {
		return nil, err
	}
	args := url.Values{"query": {q}, "start": {start.UTC().Format(time.RFC3339)}, "end": {end.UTC().Format(time.RFC3339)}, "limit": {strconv.Itoa(len(c.Services) + 1)}, "timeout": {timeout.String()}, "allow_partial_response": {"0"}}
	addr := strings.TrimSuffix(c.Endpoint, "/") + "/select/logsql/query?" + args.Encode()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var rows []PatternWindow
	err = projection.base().fetch(ctx, addr, func(r io.Reader) error {
		var e error
		rows, e = projection.scanPatterns(ctx, r)
		return e
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}
