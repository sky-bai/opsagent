package app

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
)

// Signals overlap. They describe log lines within a common time range, not
// independent requests, causality, or the outcome of a fallback attempt.
type burstDependency struct {
	DB             *burstDBSignals `json:"db_checks,omitempty"`
	Service        string          `json:"service"`
	Lines          int             `json:"lines"`
	Deadlines      int             `json:"deadlines"`
	SlowQueries    int             `json:"slow_queries"`
	HealthFailures int             `json:"health_failures"`
	Fallbacks      int             `json:"fallbacks"`
}

// A DAO may use a FromPG method suffix. Avoid arbitrary suffix matches
// such as ".jpg" or selecting ordinary successful reads.
const burstFallbackFilter = `_msg:~"(?i)((^|[^a-z0-9_])(pg|postgres(ql)?)|frompg) .*(失败|熔断|fall ?back|circuit open)"`

var errBurstDependencies = errors.New("短窗依赖统计无效")

func burstDependencyScope(services []string) map[string]bool {
	if len(services) == 0 || len(services) > 16 {
		return nil
	}
	allowed := make(map[string]bool, len(services))
	for _, name := range services {
		if !servicePattern.MatchString(name) || allowed[name] {
			return nil
		}
		allowed[name] = true
	}
	return allowed
}

// An empty query means invalid scope. Only counts and approved service aliases
// can leave the log platform. The caller binds the detected time range.
func burstDependencyQuery(services []string) string {
	if burstDependencyScope(services) == nil {
		return ""
	}
	names := make([]string, len(services))
	for i, name := range services {
		names[i] = strconv.Quote(name)
	}
	return "service:in(" + strings.Join(names, ",") + ") | stats by (service) count() as lines" +
		`, count() if (error:~"(?i)deadline exceeded" OR _msg:~"(?i)deadline exceeded") as deadlines` +
		`, count() if (_msg:="slow query") as slow_queries` +
		`, count() if (_msg:="database health check failed") as health_failures` +
		`, count() if (` + burstFallbackFilter + `) as fallbacks` +
		", count() if (" + dbQueryTimeout + ") as query_timeouts" +
		", count() if (" + dbHealthTimeout + ") as health_timeouts" +
		", count() if (" + dbPoolTimeout + ") as pool_timeouts" +
		", count() if (" + dbConnectionLimit + ") as connection_limits" +
		", count() if (" + dbLockError + ") as lock_errors"
}

// Reject malformed batches atomically. A service missing from a complete
// response stays unobserved, so the caller can report partial coverage.
func parseBurstDependencies(raw []byte, services []string) ([]burstDependency, error) {
	allowed := burstDependencyScope(services)
	if allowed == nil || len(raw) > len(services)*1024 {
		return nil, errBurstDependencies
	}
	observed := make(map[string]burstDependency, len(services))
	for len(raw) > 0 {
		line, rest, ok := bytes.Cut(raw, []byte{'\n'})
		var row map[string]string
		if !ok || len(line) > 1024 || decodeLocalDocument(line, &row, 2, false) != nil || (len(row) != 6 && len(row) != 11) || !allowed[row["service"]] {
			return nil, errBurstDependencies
		}
		raw = rest
		d := burstDependency{Service: row["service"]}
		delete(allowed, d.Service)
		counts := map[string]*int{
			"lines": &d.Lines, "deadlines": &d.Deadlines, "slow_queries": &d.SlowQueries,
			"health_failures": &d.HealthFailures, "fallbacks": &d.Fallbacks,
		}
		if len(row) == 11 {
			d.DB = &burstDBSignals{}
			counts["query_timeouts"] = &d.DB.QueryTimeouts
			counts["health_timeouts"] = &d.DB.HealthTimeouts
			counts["pool_timeouts"] = &d.DB.PoolTimeouts
			counts["connection_limits"] = &d.DB.ConnectionLimits
			counts["lock_errors"] = &d.DB.LockErrors
		}
		for key, dst := range counts {
			n, err := strconv.ParseUint(row[key], 10, 31)
			if err != nil || n > 1_000_000_000 || strconv.FormatUint(n, 10) != row[key] {
				return nil, errBurstDependencies
			}
			*dst = int(n)
		}
		if d.Lines == 0 || max(d.Deadlines, d.SlowQueries, d.HealthFailures, d.Fallbacks) > d.Lines {
			return nil, errBurstDependencies
		}
		if z := d.DB; z != nil && (z.HealthTimeouts > d.HealthFailures || max(z.QueryTimeouts, z.PoolTimeouts, z.ConnectionLimits, z.LockErrors) > d.Lines) {
			return nil, errBurstDependencies
		}
		observed[d.Service] = d
	}
	var out []burstDependency
	for _, name := range services {
		if d, ok := observed[name]; ok {
			out = append(out, d)
		}
	}
	return out, nil
}
