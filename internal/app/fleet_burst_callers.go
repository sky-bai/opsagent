package app

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Both queries aggregate on the server. Never pass a raw message, URI or trace
// to the resolver. A method-shaped token in a log is not a verified function.
const (
	callerFilter   = `caller:~"^[a-zA-Z0-9_./-]{1,128}[.]go:[1-9][0-9]{0,5}$"`
	callerOp       = ` | format "" as op | extract_regexp "^[A-Z][a-zA-Z0-9_]{1,63}[ :]+[a-zA-Z0-9_.]{1,80}[.](?P<op>[A-Z][a-zA-Z0-9_]{1,47}) (?:err|failed)" from _msg`
	callerDeadline = `error:~"(?i)deadline exceeded"`
	callerLimit    = 129
)

var callerOperation = regexp.MustCompile(`^[A-Z][a-zA-Z0-9_]{1,47}$`)

type burstCaller struct {
	Purpose        string        `json:"purpose_zh,omitempty"`
	Location       fleetLocation `json:"location"`
	Caller         string        `json:"caller"`
	Operation      string        `json:"logged_operation,omitempty"`
	Events         int           `json:"events"`
	Deadlines      int           `json:"deadlines"`
	SlowQueries    int           `json:"slow_queries"`
	HealthFailures int           `json:"health_failures"`
	Matches        []callerMatch `json:"matches,omitempty"`
}
type callerMatch struct {
	Path   string `json:"path"`
	Slow   int    `json:"slow_requests"`
	Hits   int    `json:"traces"`
	Signal string `json:"signal"`
	Linked int    `json:"with_query_timeout"`
}
type burstCallers struct {
	purposes burstPurposes
	paths    map[burstPathKey]string
	Change   string        `json:"change,omitempty"`
	Verify   string        `json:"verify,omitempty"`
	Status   string        `json:"status"`
	Sites    []burstCaller `json:"sites,omitempty"`
}

func callerScope(names []string) string {
	if burstDependencyScope(names) == nil {
		return ""
	}
	var values []string
	for _, name := range names {
		values = append(values, strconv.Quote(name))
	}
	return "service:in(" + strings.Join(values, ",") + ")"
}

func entryError(service string) string {
	return "service:=" + strconv.Quote(service) + ` AND level:in("ERROR","Error","error","FATAL","Fatal","fatal","PANIC","Panic","panic")`
}

func callerQuery(names []string) string {
	scope := callerScope(names)
	if scope == "" {
		return ""
	}
	return scope + " AND " + callerFilter + " AND ((" + entryError(names[0]) + `) OR error:~"(?i)(deadline exceeded|rpc error)" OR _msg:in("slow query","database health check failed","query error"))` + callerOp +
		` | stats by (service,caller,op) count() as events, count() if (` + callerDeadline + `) as deadlines, count() if (_msg:="slow query") as slow_queries, count() if (_msg:="database health check failed") as health_failures`
}

func callerLinkQuery(names, paths []string) string {
	scope := callerScope(names)
	if scope == "" || len(paths) == 0 || len(paths) > 3 || !validBurstPaths(paths) {
		return ""
	}
	var selected []string
	for _, p := range paths {
		selected = append(selected, strconv.Quote(p))
	}
	slow := "service:=" + strconv.Quote(names[0]) + " AND latency_ms:range[1500,86400000]"
	site := callerFilter + " AND (" + callerDeadline + " OR (" + entryError(names[0]) + "))"
	// Count only traces with one slow entry. uniq_values collapses duplicate
	// log lines at the same position but preserves separate caller positions.
	return scope + ` AND traceid:~"^[a-zA-Z0-9_.-]{8,128}$" AND NOT traceid:~"^[0_.-]+$" AND ((` + slow + ") OR (" + site + ") OR (" + dbQueryTimeout + "))" +
		` | format "" as endpoint | extract_regexp "^(?P<endpoint>/[^?# ]{0,160})(?:[?#]|$)" from uri` + callerOp +
		` | format "<service>|<caller>|<op>|error" as site | format if (` + callerDeadline + `) "<service>|<caller>|<op>|deadline" as site | stats by (traceid) count() if (` + slow + `) as slow, values(endpoint) if (` + slow + ` AND endpoint:in(` + strings.Join(selected, ",") + `)) as paths, uniq_values(site) if (` + site + `) as sites, count() if (` + dbQueryTimeout + `) as db` +
		` | filter slow:=1 AND NOT paths:="[]" AND NOT sites:="[]" | unroll by (sites) | stats by (paths,sites) count() as hits, count() if (db:>0) as linked`
}

func callerCount(v string, max int) (int, bool) {
	n, err := strconv.ParseUint(v, 10, 31)
	return int(n), err == nil && int(n) <= max && strconv.FormatUint(n, 10) == v
}

func callerRows(raw []byte, apply func(map[string]string) bool) bool {
	if len(raw) > fleetMaxBytes || bytes.Count(raw, []byte("\n")) >= callerLimit {
		return false
	}
	for len(raw) > 0 {
		line, rest, ok := bytes.Cut(raw, []byte("\n"))
		var row map[string]string
		if !ok || len(line) > 1024 || decodeLocalDocument(line, &row, 2, false) != nil || !apply(row) {
			return false
		}
		raw = rest
	}
	return true
}

func parseCallers(raw []byte, names []string) ([]burstCaller, bool) {
	allowed := burstDependencyScope(names)
	if allowed == nil {
		return nil, false
	}
	seen := map[string]bool{}
	var sites []burstCaller
	ok := callerRows(raw, func(row map[string]string) bool {
		service, at, op := row["service"], row["caller"], row["op"]
		file, line, _ := strings.Cut(at, ":")
		n, valid := callerCount(line, 999999)
		_, hasOp := row["op"]
		if !valid || n < 1 || !allowed[service] || len(file) > 131 || !fleetGoPath.MatchString(file) || op != "" && !callerOperation.MatchString(op) || len(row) != 6 && len(row) != 7 || hasOp != (len(row) == 7) {
			return false
		}
		key := service + "|" + at + "|" + op
		if seen[key] {
			return false
		}
		seen[key] = true
		site := burstCaller{Caller: at, Operation: op, Location: fleetLocation{fleetFrame: fleetFrame{Service: service, File: file, Line: n}, Status: "frame_only"}}
		var good bool
		if site.Events, good = callerCount(row["events"], 1_000_000_000); !good || site.Events == 0 {
			return false
		}
		for k, v := range map[string]*int{"deadlines": &site.Deadlines, "slow_queries": &site.SlowQueries, "health_failures": &site.HealthFailures} {
			if *v, good = callerCount(row[k], site.Events); !good {
				return false
			}
		}
		sites = append(sites, site)
		return true
	})
	if !ok {
		return nil, false
	}
	return sites, true
}

func attachCallerLinks(sites []burstCaller, raw []byte, selected map[string]int, entry string) bool {
	index := map[string]int{}
	for i, s := range sites {
		index[s.Location.Service+"|"+s.Caller+"|"+s.Operation] = i
	}
	matches := make([][]callerMatch, len(sites))
	used := map[string]int{}
	ok := callerRows(raw, func(row map[string]string) bool {
		var paths []string
		key := row["sites"]
		split := strings.LastIndexByte(key, '|')
		if split < 0 {
			return false
		}
		signal := key[split+1:]
		if signal != "deadline" && signal != "error" {
			return false
		}
		i, found := index[key[:split]]
		if !found || len(row) != 4 || decodePolicy([]byte(row["paths"]), &paths) != nil || len(paths) != 1 {
			return false
		}
		path := paths[0]
		hits, ok := callerCount(row["hits"], selected[path])
		bound := sites[i].Deadlines
		if signal == "error" {
			if sites[i].Location.Service != entry {
				return false
			}
			bound = sites[i].Events - sites[i].Deadlines
		}
		if !ok || hits == 0 || hits > bound-used[key] {
			return false
		}
		linked, ok := callerCount(row["linked"], hits)
		if !ok {
			return false
		}
		for _, m := range matches[i] {
			if m.Path == path && m.Signal == signal {
				return false
			}
		}
		used[key] += hits
		matches[i] = append(matches[i], callerMatch{path, selected[path], hits, signal, linked})
		return true
	})
	if !ok {
		return false
	}
	for i, v := range matches {
		slices.SortFunc(v, func(a, b callerMatch) int {
			return cmp.Or(cmp.Compare(b.Hits, a.Hits), strings.Compare(a.Path, b.Path), strings.Compare(a.Signal, b.Signal))
		})
		sites[i].Matches = v
	}
	return true
}

func (b *burstReport) probeCallers(ctx context.Context, src string, names []string, read burstRead) bool {
	c := &burstCallers{Status: "unavailable"}
	b.Code = c
	run := func(kind, q string) ([]byte, error) {
		if ctx.Err() != nil || q == "" {
			return nil, errBurst
		}
		b.Reads++
		return read(ctx, probeRequest{src, kind, b.Peak.Start, b.Peak.End, callerLimit, q})
	}
	raw, e := run("callers", callerQuery(names))
	if e != nil || ctx.Err() != nil {
		return false
	}
	sites, ok := parseCallers(raw, names)
	if !ok {
		return false
	}
	c.Sites = sites
	c.Status = "no_callers"
	if len(sites) == 0 {
		return true
	}
	c.Status = "window_only"
	var paths []string
	selected := map[string]int{}
	if b.Routes != nil {
		for _, v := range b.Routes.Top {
			if v.Path != "" {
				paths = append(paths, v.Path)
				selected[v.Path] = v.Slow
			}
		}
	}
	if len(paths) == 0 {
		return true
	}
	raw, e = run("caller_links", callerLinkQuery(names, paths))
	if e != nil || ctx.Err() != nil || !attachCallerLinks(sites, raw, selected, names[0]) {
		c.Status = "partial"
		return false
	}
	c.Status = "no_match"
	for _, s := range sites {
		if len(s.Matches) > 0 {
			c.Status = "matched"
			break
		}
	}
	return true
}

func (c *burstCallers) resolve(ctx context.Context, repo string, versions []fleetVersion) {
	if c == nil {
		return
	}
	hits := func(v burstCaller) int {
		if len(v.Matches) > 0 {
			return v.Matches[0].Hits
		}
		return 0
	}
	slices.SortFunc(c.Sites, func(a, b burstCaller) int {
		return cmp.Or(cmp.Compare(hits(b), hits(a)), cmp.Compare(b.HealthFailures, a.HealthFailures), cmp.Compare(b.SlowQueries, a.SlowQueries), cmp.Compare(b.Events, a.Events), strings.Compare(a.Location.Service, b.Location.Service), strings.Compare(a.Caller, b.Caller), strings.Compare(a.Operation, b.Operation))
	})
	if c.Status == "matched" && len(c.Sites) > 0 && hits(c.Sites[0]) > 0 {
		v := c.Sites[0]
		c.Change = fmt.Sprintf("按事故版本核对 %s 的 %s，在对应调用前后记录剩余超时预算、实际耗时和尝试次数。", v.Location.Service, v.Caller)
		c.Verify = fmt.Sprintf("按同一请求对齐上下游，在同等负载下复测 %s 的超时率和慢请求占比。", v.Matches[0].Path)
	}
	frames := make([]fleetFrame, len(c.Sites))
	for i, s := range c.Sites {
		frames[i] = s.Location.fleetFrame
	}
	for i, l := range resolveBurstFrames(ctx, frames, repo, versions, c.paths) {
		c.Sites[i].Location = l
		c.Sites[i].Purpose = c.purposes.lookup(l)
	}
}

func (c *burstCallers) text() string {
	if c == nil {
		return ""
	}
	var s strings.Builder
	fmt.Fprintf(&s, "代码位置 · %s（日志记录位置，不能证明根因）\n", c.Status)
	for _, v := range c.Sites[:min(len(c.Sites), 6)] {
		fmt.Fprintf(&s, "%s %s [%s]", v.Location.Service, v.Caller, v.Location.Status)
		if logged, _, _ := strings.Cut(v.Caller, ":"); v.Location.File != "" && v.Location.File != logged {
			fmt.Fprintf(&s, " 源文件 %s", v.Location.File)
		}
		if v.Operation != "" {
			fmt.Fprintf(&s, " 日志操作 %s", v.Operation)
		}
		if v.Location.Function != "" {
			if v.Location.Status == "tag_candidate" {
				fmt.Fprintf(&s, " 候选函数 %s", v.Location.Function)
			} else {
				fmt.Fprintf(&s, " 函数 %s", v.Location.Function)
			}
			if v.Purpose != "" {
				fmt.Fprintf(&s, "（%s）", v.Purpose)
			}
		}
		fmt.Fprintf(&s, " · %d 条相关记录，%d 条超时\n", v.Events, v.Deadlines)
		for _, m := range v.Matches {
			signal := "超时"
			if m.Signal == "error" {
				signal = "其他错误"
			}
			fmt.Fprintf(&s, "  %s · %d/%d 个慢请求与该位置的%s匹配，其中 %d 个同时匹配数据库查询超时\n", m.Path, m.Hits, m.Slow, signal, m.Linked)
		}
	}
	if c.Change != "" {
		fmt.Fprintf(&s, "修改方案 · %s\n验收 · %s\n", c.Change, c.Verify)
	}
	return s.String()
}
