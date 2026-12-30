package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The ordering, shared budget and upstream method are operator-reviewed facts
// about a particular call path, never inferred from log order or filenames.
type deadlineChain struct {
	Path       string `json:"path"`
	First      string `json:"first_site"`
	Second     string `json:"second_site"`
	RPCService string `json:"rpc_service"`
	Method     string `json:"rpc_method"`
	Budget     int    `json:"budget_ms"`
}

var chainSite = regexp.MustCompile(`^([a-zA-Z0-9_][a-zA-Z0-9_.-]*/)*[a-zA-Z0-9_][a-zA-Z0-9_.-]*\.go:[1-9][0-9]{0,5}$`)
var chainMethod = regexp.MustCompile(`^/[a-zA-Z_][a-zA-Z0-9_.]{0,119}/[a-zA-Z_][a-zA-Z0-9_]{0,79}$`)

func (c burstConfig) validChain() bool {
	p := c.Chain
	return p == nil || c.CodeLocations && slices.Contains(c.RoutePaths, p.Path) && slices.Contains(c.Dependencies, p.RPCService) &&
		p.First != p.Second && len(p.First) <= 138 && len(p.Second) <= 138 && chainSite.MatchString(p.First) && chainSite.MatchString(p.Second) &&
		chainMethod.MatchString(p.Method) && p.Budget >= 100 && p.Budget <= 30000
}

type chainReport struct {
	Stages  *stageReport `json:"business_stages,omitempty"`
	Stop    string       `json:"stop_reason,omitempty"`
	Path    string       `json:"path"`
	First   string       `json:"first_site"`
	Second  string       `json:"second_site"`
	Service string       `json:"rpc_service"`
	Method  string       `json:"rpc_method"`
	Status  string       `json:"status"`
	Steps   []string     `json:"steps"`
	Budget  int          `json:"budget_ms"`
	Pair    *pairTiming  `json:"pair,omitempty"`
	RPC     *rpcTiming   `json:"first_rpc,omitempty"`
	DB      *chainDB     `json:"database,omitempty"`
	Finding string       `json:"finding,omitempty"`
	Change  string       `json:"change,omitempty"`
}
type pairTiming struct {
	Both      int `json:"both"`
	Unique    int `json:"one_each"`
	Same      int `json:"same_ms"`
	Close     int `json:"within_one_ms"`
	Near      int `json:"first_near_budget"`
	LaterOnly int `json:"second_only"`
}
type rpcTiming struct {
	Measured      int     `json:"measured"`
	Near          int     `json:"near_budget"`
	Median        float64 `json:"median_ms"`
	Control       int     `json:"control_measured"`
	ControlNear   int     `json:"control_near"`
	ControlMedian float64 `json:"control_median_ms"`
}
type chainDB struct {
	QueryErrors   int `json:"query_errors"`
	Missing       int `json:"errors_without_duration"`
	CommitTimeout int `json:"commit_timeout"`
	Slow          int `json:"slow_query"`
	Pool          int `json:"pool_timeout"`
	Lock          int `json:"lock_error"`
}

func (p deadlineChain) eligible(b *burstReport) (int, int) {
	if b.Code == nil || b.Code.Status != "matched" {
		return 0, 0
	}
	hits := map[string]int{}
	for _, s := range b.Code.Sites {
		if s.Location.Service != b.Service {
			continue
		}
		for _, m := range s.Matches {
			if m.Path == p.Path && m.Signal == "deadline" {
				hits[s.Caller] += m.Hits
			}
		}
	}
	return hits[p.First], hits[p.Second]
}

// The three reads use identical entry predicates. Only aggregate counts and
// timings may leave the log store. Never subtract clocks on different hosts.
func (p deadlineChain) query(entry, kind string) string {
	e := "service:=" + strconv.Quote(entry)
	slow := e + " AND latency_ms:range[1500,86400000]"
	target := slow + " AND uri:~" + strconv.Quote("^"+regexp.QuoteMeta(p.Path)+"(?:[?#]|$)")
	site := func(file string) string { return e + " AND caller:=" + strconv.Quote(file) + " AND " + callerDeadline }
	a, b := site(p.First), site(p.Second)
	server := "service:=" + strconv.Quote(p.RPCService)
	rpc := server + " AND method:=" + strconv.Quote(p.Method)
	db := server + ` AND (_msg:in("slow query","query error") OR ` + dbWaitSignal + ")"
	query := `traceid:~"^[a-zA-Z0-9_.-]{8,128}$" AND NOT traceid:~"^[0_.-]+$" AND ((` + slow + ") OR (" + a + ") OR (" + b + "))"
	agg := fmt.Sprintf("count() if (%s) as sc, count() if (%s) as target, count() if (%s) as ac, count() if (%s) as bc", slow, target, a, b)
	threshold := strconv.Itoa(p.Budget - 10)
	pair := " | filter sc:=1 AND target:=1 AND ac:=1 AND bc:=1"
	switch kind {
	case "pair":
		return query + " | math _time / 1000000 as ms | stats by (traceid) " + agg +
			fmt.Sprintf(", min(ms) if (%s) as first, min(ms) if (%s) as second, max(ms) if (%s) as done, max(latency_ms) if (%s) as elapsed", a, b, target, target) +
			" | filter sc:=1 AND target:=1 AND bc:>0 | math second - first as delta, first - done + elapsed as pre" +
			" | stats count() if (ac:>0) as both, count() if (ac:=1 AND bc:=1) as unique, count() if (ac:=0 AND bc:=1) as controls," +
			" count() if (ac:=1 AND bc:=1 AND delta:=0) as same, count() if (ac:=1 AND bc:=1 AND delta:range[0,1.001]) as close," +
			" count() if (ac:=1 AND bc:=1 AND pre:>=" + threshold + " AND pre:<=" + strconv.Itoa(p.Budget+10) + ") as near"
	case "rpc":
		resp := rpc + ` AND _msg:="GRPC response"`
		return query[:len(query)-1] + " OR (" + rpc + ")) | stats by (traceid) " + agg +
			", count() if (" + rpc + ` AND _msg:="GRPC request") as starts, count() if (` + resp + ") as ends, max(duration) if (" + resp + ") as dur" +
			" | filter sc:=1 AND target:=1 AND bc:=1 AND starts:=1 AND ends:=1 AND dur:range[0,86400000]" +
			" | stats count() if (ac:=1) as measured, count() if (ac:=1 AND dur:>=" + threshold + ") as near, quantile(0.5,dur) if (ac:=1) as median," +
			" count() if (ac:=0) as controls, count() if (ac:=0 AND dur:>=" + threshold + ") as control_near, quantile(0.5,dur) if (ac:=0) as control_median"
	case "database":
		errq := server + ` AND _msg:="query error"`
		return query[:len(query)-1] + " OR (" + db + ")) | stats by (traceid) " + agg +
			", count() if (" + errq + ") as err, count() if (" + errq + " AND NOT elapsed:*) as missing," +
			" count() if (" + errq + ` AND sql:~"(?i)^commit" AND error:~"(?i)timeout|deadline exceeded") as commit_err, count() if (` + server + ` AND _msg:="slow query") as slow, ` +
			"count() if (" + server + " AND " + dbPoolTimeout + ") as pool, count() if (" + server + " AND " + dbLockError + ") as locks" + pair +
			" | stats count() as unique, count() if (err:>0) as errors, count() if (missing:>0) as missing, count() if (commit_err:>0) as commits, count() if (slow:>0) as slow, count() if (pool:>0) as pool, count() if (locks:>0) as locks"
	}
	return ""
}

func chainCounts(raw []byte, bound int, keys string, timings bool) (map[string]int, map[string]float64, bool) {
	var row map[string]string
	if len(raw) > 1024 || !bytes.HasSuffix(raw, []byte("\n")) || bytes.Count(raw, []byte("\n")) != 1 || decodePolicy(raw, &row) != nil {
		return nil, nil, false
	}
	counts := map[string]int{}
	for _, k := range strings.Fields(keys) {
		n, ok := callerCount(row[k], bound)
		if !ok {
			return nil, nil, false
		}
		counts[k] = n
		delete(row, k)
	}
	ms := map[string]float64{}
	if timings {
		for key, count := range map[string]string{"median": "measured", "control_median": "controls"} {
			val := row[key]
			delete(row, key)
			if counts[count] == 0 && (val == "" || val == "NaN") {
				continue
			}
			x, err := strconv.ParseFloat(val, 64)
			if err != nil || !burstDecimal.MatchString(val) || math.IsNaN(x) || x > 86400000 || counts[count] == 0 {
				return nil, nil, false
			}
			ms[key] = x
		}
	}
	return counts, ms, len(row) == 0
}

func (b *burstReport) deepen(ctx context.Context, c burstConfig, read burstRead) bool {
	p := c.Chain
	if p == nil {
		return true
	}
	first, second := p.eligible(b)
	if min(first, second) == 0 {
		return true
	}
	parent := ctx
	d := &chainReport{Path: p.Path, First: p.First, Second: p.Second, Service: p.RPCService, Method: p.Method, Budget: p.Budget, Status: "partial"}
	b.Chain = d
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	fetch := func(kind, keys string) (map[string]int, map[string]float64, bool) {
		if ctx.Err() != nil {
			return nil, nil, false
		}
		q := p.query(c.Service, kind)
		// Bind replay aggregates to the approved locations, method and budget.
		id := fmt.Sprintf("chain_%s_%x", kind, sha256.Sum256([]byte(fmt.Sprintf("%v %s", *p, q))))
		b.Reads++
		d.Steps = append(d.Steps, kind)
		raw, err := read(ctx, probeRequest{c.Source, id, b.Peak.Start, b.Peak.End, 2, q})
		if err != nil || ctx.Err() != nil {
			return nil, nil, false
		}
		return chainCounts(raw, second, keys, kind == "rpc")
	}
	a, _, ok := fetch("pair", "both unique controls same close near")
	if !ok || a["both"] > first || a["both"]+a["controls"] > second || a["unique"] > a["both"] || a["same"] > a["close"] || max(a["near"], a["close"]) > a["unique"] {
		return false
	}
	d.Pair = &pairTiming{a["both"], a["unique"], a["same"], a["close"], a["near"], a["controls"]}
	if d.Pair.Unique == 0 {
		d.Status = "no_unique_pair"
		d.Stop = "没有两处各报一次超时的唯一慢请求，停止补查。"
		return true
	}
	r, ms, ok := fetch("rpc", "measured near controls control_near")
	if !ok || r["measured"] > d.Pair.Unique || r["near"] > r["measured"] || r["controls"] > d.Pair.LaterOnly || r["control_near"] > r["controls"] {
		return false
	}
	d.RPC = &rpcTiming{r["measured"], r["near"], ms["median"], r["controls"], r["control_near"], ms["control_median"]}
	if d.RPC.Measured == 0 {
		d.Status = "no_rpc_timing"
		d.Stop = "缺少可唯一对应的服务端收发和耗时记录，无法判断第一步用时。"
		return true
	}
	if d.RPC.Near == 0 {
		d.Status = "budget_not_reproduced"
		d.Stop = "已观测的第一步服务端耗时未接近共享预算，无法解释连续超时。"
		return true
	}
	x, _, ok := fetch("database", "unique errors missing commits slow pool locks")
	if !ok || x["unique"] != d.Pair.Unique || max(x["missing"], x["commits"]) > x["errors"] || max(x["errors"], x["slow"], x["pool"], x["locks"]) > d.Pair.Unique {
		return false
	}
	d.DB = &chainDB{x["errors"], x["missing"], x["commits"], x["slow"], x["pool"], x["locks"]}
	d.Status = "checked"
	if d.RPC.Near == d.Pair.Unique && d.Pair.Close == d.Pair.Unique && d.Pair.Near == d.Pair.Unique {
		d.Finding = "可计时的双超时请求中，第一步服务端耗时已接近或超过共享预算，两条报错相隔约 1 毫秒以内。未直接测得第二步启动时的剩余预算。"
		d.Change = "记录两步调用前的剩余预算和上下文状态。父上下文已过期时按业务契约处理补偿，避免继续使用失效上下文。"
	} else {
		d.Finding = "部分请求的第一步服务端耗时接近或超过共享预算，不能由此判断其余请求。"
		d.Change = "分别记录两次调用前的剩余预算和上下文状态。"
	}
	if d.DB.Missing > 0 {
		d.Change += "保留查询失败时的阶段、耗时和错误类别。"
	}
	if d.DB.Lock > 0 {
		d.Change += "按事务与阻塞链核实锁错误，不根据同一追踪直接归因。"
	}
	if d.DB.Pool > 0 {
		d.Change += "分开采集获取连接耗时、池利用率与事务持有时间。"
	}
	if d.DB.Lock+d.DB.Pool == 0 {
		d.Change += "拆分取连接、事务开始、语句执行和提交耗时，暂不据此扩池。"
	}
	return b.probeStages(parent, c, read)
}

func (d *chainReport) text() string {
	if d == nil {
		return ""
	}
	var s strings.Builder
	fmt.Fprintf(&s, "连续超时核查 · %s · %d 毫秒预算 · %s\n", d.Path, d.Budget, d.Status)
	fmt.Fprintf(&s, "核对位置 · %s → %s，第一步服务端 %s %s\n", d.First, d.Second, d.Service, d.Method)
	if p := d.Pair; p != nil {
		fmt.Fprintf(&s, "同一慢请求两处超时 %d 个，两处各报一次 %d 个。其中 %d 个同毫秒，%d 个相隔约 1 毫秒以内（含同毫秒）。\n", p.Both, p.Unique, p.Same, p.Close)
	}
	if r := d.RPC; r != nil && r.Measured > 0 {
		fmt.Fprintf(&s, "第一步服务端耗时中位数 %.2f 毫秒，%d/%d 个达到 %d 毫秒。\n", r.Median, r.Near, r.Measured, d.Budget-10)
		if r.Control > 0 {
			fmt.Fprintf(&s, "对照组仅第二处报超时，%d 个可计时，第一步中位数 %.2f 毫秒。\n", r.Control, r.ControlMedian)
		}
	}
	if db := d.DB; db != nil {
		fmt.Fprintf(&s, "同追踪查询错误 %d 个，缺少耗时 %d 个，提交超时 %d 个，慢查询 %d 个，连接池超时 %d 个，锁错误 %d 个。未命中不排除等待。\n", db.QueryErrors, db.Missing, db.CommitTimeout, db.Slow, db.Pool, db.Lock)
	}
	if d.Stop != "" {
		fmt.Fprintln(&s, d.Stop)
	}
	if d.Finding != "" {
		fmt.Fprintf(&s, "%s\n修改方案 · %s\n", d.Finding, d.Change)
	}
	s.WriteString(d.stageText())
	return s.String()
}
