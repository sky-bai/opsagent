package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

var errBurst = errors.New("请核对短窗授权、来源、末窗、服务与按序完整的聚合响应")

type burstConfig struct {
	Stages        []stageSpec       `json:"business_stages,omitempty"`
	Chain         *deadlineChain    `json:"deadline_chain,omitempty"`
	Purposes      []burstPurpose    `json:"function_purposes,omitempty"`
	SourcePaths   []burstSourcePath `json:"source_paths,omitempty"`
	CodeLocations bool              `json:"code_locations"`
	RoutePaths    []string          `json:"route_paths"`
	Schema        int               `json:"schema"`
	Source        string            `json:"source"`
	Service       string            `json:"service"`
	Dependencies  []string          `json:"dependencies"`
}

// A replay is a trusted aggregate export, never a free-form query. Bind each
// response to its observation scope and the time picked by the preceding step.
type burstResponse struct {
	Source   string    `json:"source"`
	Services []string  `json:"services"`
	Kind     string    `json:"kind"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	Complete bool      `json:"complete"`
	Body     string    `json:"body"`
}

type burstLinks struct {
	DatabaseErrors *int `json:"database_errors,omitempty"`
	Distinct       int  `json:"distinct_slow"`
	TimedOut       int  `json:"timed_out"`
	Database       int  `json:"database"`
}

type burstReport struct {
	Chain        *chainReport      `json:"deadline_chain,omitempty"`
	Code         *burstCallers     `json:"code,omitempty"`
	DatabasePlan *burstDBPlan      `json:"database_plan,omitempty"`
	Routes       *burstRoutes      `json:"routes,omitempty"`
	Service      string            `json:"service"`
	Status       string            `json:"status"`
	Reads        int               `json:"reads"`
	Peak         *burstPeak        `json:"peak,omitempty"`
	Dependencies []burstDependency `json:"dependencies,omitempty"`
	Links        *burstLinks       `json:"links,omitempty"`
	Summary      string            `json:"summary,omitempty"`
}

type burstRead func(context.Context, probeRequest) ([]byte, error)

// Keep trace keys inside VictoriaLogs. The same trace may be in both
// intersections, so they must never be summed as independent failures.
func burstLinkQuery(names []string) string {
	if burstDependencyScope(names) == nil {
		return ""
	}
	var quoted []string
	for _, name := range names {
		quoted = append(quoted, strconv.Quote(name))
	}
	entry := "service:=" + quoted[0]
	slow := entry + " AND latency_ms:range[1500,86400000]"
	deadline := entry + ` AND error:~"(?i)deadline exceeded"`
	db := `_msg:="slow query" OR ` + burstFallbackFilter
	return "service:in(" + strings.Join(quoted, ",") + `) AND traceid:~"^[a-zA-Z0-9_.-]{8,128}$" AND NOT traceid:~"^[0_.-]+$" AND ((` + slow + ") OR (" + deadline + ") OR " + db + " OR " + dbWaitSignal + ")" +
		" | stats by (traceid) count() if (" + slow + ") as slow, count() if (" + deadline + ") as deadline, count() if (" + db + ") as db, count() if (" + dbWaitSignal + ") as db_error" +
		" | stats count() if (slow:>0) as distinct_slow, count() if (slow:>0 AND deadline:>0) as timed_out, count() if (slow:>0 AND db:>0) as database, count() if (slow:>0 AND db_error:>0) as database_errors"
}

func parseBurstLinks(raw []byte, slow int) *burstLinks {
	var fields map[string]string
	if len(raw) > 512 || decodePolicy(raw, &fields) != nil || (len(fields) != 3 && len(fields) != 4) {
		return nil
	}
	var v burstLinks
	counts := map[string]*int{"distinct_slow": &v.Distinct, "timed_out": &v.TimedOut, "database": &v.Database}
	if len(fields) == 4 {
		v.DatabaseErrors = new(int)
		counts["database_errors"] = v.DatabaseErrors
	}
	for k, dst := range counts {
		n, e := strconv.ParseUint(fields[k], 10, 31)
		if e != nil || int(n) > slow || strconv.FormatUint(n, 10) != fields[k] {
			return nil
		}
		*dst = int(n)
	}
	if max(v.TimedOut, v.Database) > v.Distinct || v.DatabaseErrors != nil && *v.DatabaseErrors > v.Distinct {
		return nil
	}
	return &v
}

func (r *fleetReport) runBurst(ctx context.Context, config, file, collector string) error {
	c, err := readExport(config, readCollection[burstConfig])
	names := append([]string{c.Service}, c.Dependencies...)
	if err != nil || c.Schema != 1 || !validBurstPaths(c.RoutePaths) || !c.validChain() || !c.validStages() || r.Minutes > 5 || len(names) < 2 || len(names) > 5 || burstDependencyScope(names) == nil || r.End.After(time.Now()) {
		return errBurst
	}
	paths, ok := c.sourceMap(names)
	if !ok {
		return errBurst
	}
	purposes, ok := c.purposeMap(names)
	if !ok {
		return errBurst
	}
	allowed := map[string]bool{}
	trigger := false
	for _, t := range analyzeFleetTrends(*r) {
		if t.Service == c.Service {
			trigger = t.Latest >= 20 || t.Kind == "spike" || t.Kind == "sustained"
		}
	}
	for _, s := range r.Services {
		if s.Source == c.Source {
			allowed[s.Service] = true
		}
	}
	for _, name := range names {
		if !allowed[name] {
			return errBurst
		}
	}
	r.Burst = &burstReport{Service: c.Service, Status: "not_triggered"}
	if !trigger {
		return nil
	}
	var rows []burstResponse
	if file != "" {
		rows, err = readExport(file, readCollection[[]burstResponse])
		if err != nil || len(rows) == 0 || len(rows) > 11 {
			return errBurst
		}
	}
	read := func(ctx context.Context, q probeRequest) ([]byte, error) {
		if file == "" {
			return runFleetCollector(ctx, collector, q)
		}
		if len(rows) == 0 {
			return nil, errBurst
		}
		x := rows[0]
		rows = rows[1:]
		if x.Source != q.Source || !slices.Equal(x.Services, names) || x.Kind != q.Kind || !x.Start.Equal(q.Start) || !x.End.Equal(q.End) || !x.Complete {
			return nil, errBurst
		}
		return []byte(x.Body), nil
	}
	child, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	start := r.End.Add(-time.Duration(r.Minutes) * time.Minute)
	b := r.Burst
	b.collect(child, c.Source, names, start, r.End, read)
	b.DatabasePlan = b.databasePlan()
	if c.RoutePaths != nil && b.Peak != nil {
		if child.Err() == nil && b.Status != "invalid" {
			b.Reads++
			req := probeRequest{c.Source, "routes", start, r.End, burstRouteLimit, burstRouteQuery(c.Service, *b.Peak)}
			raw, e := read(child, req)
			if e == nil && child.Err() == nil {
				b.Routes = parseBurstRoutes(raw, *b.Peak, c.RoutePaths)
			}
		}
		if b.Routes == nil {
			if file != "" {
				return errBurst
			}
			b.Status = "partial"
		}
		b.Summary = b.describe()
	}
	if c.CodeLocations && b.Peak != nil && b.Status != "invalid" {
		complete := b.probeCallers(child, c.Source, names, read)
		b.Code.paths = paths
		b.Code.purposes = purposes
		if !complete || !b.deepen(ctx, c, read) {
			if file != "" {
				return errBurst
			}
			b.Status = "partial"
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if file != "" && (len(rows) > 0 || r.Burst.Status == "unavailable" || r.Burst.Status == "invalid") {
		return errBurst
	}
	if r.Burst.Status == "invalid" {
		r.Burst.Status = "partial"
	}
	return nil
}

func (b *burstReport) collect(ctx context.Context, source string, names []string, start, end time.Time, read burstRead) {
	query := func(kind, expr string, limit int) ([]byte, error) {
		if ctx.Err() != nil || expr == "" {
			return nil, errBurst
		}
		b.Reads++
		raw, err := read(ctx, probeRequest{source, kind, start, end, limit, expr})
		if err != nil || ctx.Err() != nil || len(raw) > fleetMaxBytes || len(raw) > 0 && !bytes.HasSuffix(raw, []byte("\n")) || bytes.Count(raw, []byte("\n")) >= limit {
			return nil, errBurst
		}
		return raw, nil
	}
	b.Status = "unavailable"
	raw, err := query("slices", burstSliceQuery(b.Service), int(end.Sub(start)/burstStep)+1)
	if err != nil {
		return
	}
	p, err := detectBurst(raw, start, end)
	if err != nil {
		return
	}
	if p == nil {
		b.Status = "no_burst"
		return
	}
	b.Peak = p
	start, end = p.Start, p.End
	b.Status = "invalid"
	defer func() { b.Summary = b.describe() }()
	raw, err = query("signals", burstDependencyQuery(names), len(names)+1)
	if err != nil {
		return
	}
	b.Dependencies, err = parseBurstDependencies(raw, names)
	if err != nil || len(b.Dependencies) == 0 {
		return
	}
	raw, err = query("links", burstLinkQuery(names), 2)
	if err != nil {
		return
	}
	b.Links = parseBurstLinks(raw, p.Slow)
	if b.Links == nil {
		return
	}
	if len(b.Dependencies) != len(names) || b.Links.Distinct < p.Slow {
		b.Status = "partial"
		return
	}
	b.Status = "complete"
}

func (b burstReport) describe() string {
	p := b.Peak
	bj := time.FixedZone("UTC+8", 8*60*60)
	stamp := func(t time.Time) string { return t.In(bj).Format("15:04:05") }
	s := fmt.Sprintf("%s–%s · %d 次慢请求（≥1.5 秒）", stamp(p.Start), stamp(p.End), p.Slow)
	if scope := b.Routes.message(); scope != "" {
		s += "\n" + scope
	} else {
		s += fmt.Sprintf("\n峰值 · 5 秒内慢请求占 %.1f%%，P95 约 %.1f 秒", 100*float64(p.PeakSlow)/float64(p.PeakRequests), p.P95/1000)
		if b.Status != "complete" {
			s += "\n部分证据缺失，影响范围待核实"
		}
	}
	if v := b.databasePlan(); v != nil {
		s += "\n同期核查 · " + v.Evidence + "\n修改方案 · " + v.Change
	}
	return s
}

// Prefer an independently failed health check. A trace intersection is
// across the whole configured group and cannot identify a specific member.
func (b burstReport) databaseCandidate() string {
	var candidate string
	matches := 0
	for _, d := range b.Dependencies {
		if d.SlowQueries > 0 && d.HealthFailures > 0 {
			return d.Service
		}
		if d.SlowQueries > 0 && b.Links != nil && b.Links.Database > 0 {
			candidate = d.Service
			matches++
		}
	}
	if matches != 1 {
		return ""
	}
	return candidate
}

func (r fleetReport) burstNotice(name string) string {
	if r.Burst == nil || r.Burst.Service != name || r.Burst.Peak == nil {
		return ""
	}
	return r.Burst.Summary
}
