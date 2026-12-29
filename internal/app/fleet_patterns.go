package app

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

var errFleetSignals = errors.New("请检查业务信号的时间范围、服务别名、窗口序号、互斥错误分类及任务和重试计数，每个服务每窗至多一行，文件上限 256 KiB")

type fleetPattern struct {
	Missed  int    `json:"missed_starts,omitempty"`
	Failed  int    `json:"failed_jobs,omitempty"`
	Service string `json:"service"`
	Window  int    `json:"window"`
	Kind    string `json:"kind"`
	Count   int    `json:"count"`
	Note    string `json:"note"`
}

func (v fleetPattern) writeText(b *strings.Builder) {
	fmt.Fprintf(b, "业务信号 %s 第 %d 窗 %s %d  %s\n", v.Service, v.Window, v.Kind, v.Count, v.Note)
}

// The three business counters form disjoint subsets of the observed errors.
// Scheduler and retry counters have their own denominators and can be absent.
type fleetSignalRow struct {
	StatusGroups []fleetStatusGroup `json:"status_groups"`
	Service      string             `json:"service"`
	Window       int                `json:"window"`
	Errors       *int               `json:"errors"`
	Invalid      *int               `json:"invalid_input"`
	Timeout      *int               `json:"timeout"`
	Rejected     *int               `json:"rejected"`
	Expected     *int               `json:"jobs_expected"`
	Started      *int               `json:"jobs_started"`
	Failed       *int               `json:"jobs_failed"`
	Retries      *int               `json:"retries"`
	Operations   *int               `json:"retry_operations"`
}

// Each group represents disjoint error lines. Classify one protocol per
// group so an HTTP wrapper and RPC status cannot count the same lines twice.
type fleetStatusGroup struct {
	HTTP  *int `json:"http_status"`
	GRPC  *int `json:"grpc_code"`
	Count int  `json:"count"`
}

func (s *fleetSignalRow) classifyStatuses() bool {
	if s.StatusGroups == nil {
		return true
	}
	if s.Errors == nil || *s.Errors < 0 || *s.Errors > 1_000_000_000 || s.Invalid != nil || s.Timeout != nil || s.Rejected != nil {
		return false
	}
	s.Invalid, s.Timeout, s.Rejected = new(int), new(int), new(int)
	remaining := *s.Errors
	seen := map[int]bool{}
	for _, g := range s.StatusGroups {
		if g.Count < 1 || g.Count > remaining || (g.HTTP == nil) == (g.GRPC == nil) {
			return false
		}
		var n int
		if g.HTTP != nil {
			n = *g.HTTP
			if n < 400 || n > 599 {
				return false
			}
		} else {
			n = *g.GRPC
			if n < 1 || n > 16 {
				return false
			}
		}
		if seen[n] {
			return false
		}
		seen[n] = true
		switch n {
		case 400, 422, 3:
			*s.Invalid += g.Count
		case 408, 504, 4:
			*s.Timeout += g.Count
		case 401, 403, 429, 7, 8, 16:
			*s.Rejected += g.Count
		}
		remaining -= g.Count
	}
	return true
}

func (s fleetSignalRow) valid(w *fleetWindow) bool {
	if w == nil || s.Errors == nil || *s.Errors != w.Errors || s.Invalid == nil || s.Timeout == nil || s.Rejected == nil {
		return false
	}
	// Subtract only after checking each bound, including on 32-bit targets.
	remaining := w.Errors
	for _, n := range []int{*s.Invalid, *s.Timeout, *s.Rejected} {
		if n < 0 || n > remaining {
			return false
		}
		remaining -= n
	}
	if s.Expected != nil || s.Started != nil || s.Failed != nil {
		if s.Expected == nil || s.Started == nil || s.Failed == nil || *s.Expected > 1_000_000_000 ||
			*s.Failed < 0 || *s.Failed > *s.Started || *s.Started > *s.Expected {
			return false
		}
	}
	if s.Retries != nil || s.Operations != nil {
		if s.Retries == nil || s.Operations == nil || *s.Retries > 1_000_000_000 ||
			*s.Operations < 0 || *s.Operations > *s.Retries || (*s.Operations == 0) != (*s.Retries == 0) {
			return false
		}
	}
	return true
}

func analyzeFleetPatterns(r fleetReport, path string) ([]fleetPattern, error) {
	return readExport(path, func(src io.Reader) ([]fleetPattern, error) {
		var doc struct {
			Schema int              `json:"schema"`
			Start  time.Time        `json:"start"`
			End    time.Time        `json:"end"`
			Rows   []fleetSignalRow `json:"rows"`
		}
		raw, err := io.ReadAll(io.LimitReader(src, fleetMaxBytes+1))
		if err != nil || len(raw) > fleetMaxBytes || decodeLocalDocument(raw, &doc, 5, false) != nil || doc.Schema != 1 || !doc.Start.Equal(r.Start) || !doc.End.Equal(r.End) || doc.Rows == nil || len(doc.Rows) > 256*12 {
			return nil, errFleetSignals
		}
		series := make(map[string][]*fleetWindow, len(r.Services))
		for _, s := range r.Services {
			series[s.Service] = s.Windows
		}
		slices.SortFunc(doc.Rows, func(a, b fleetSignalRow) int {
			return cmp.Or(cmp.Compare(a.Service, b.Service), cmp.Compare(a.Window, b.Window))
		})
		var out []fleetPattern
		for i, s := range doc.Rows {
			ws := series[s.Service]
			if s.Window < 1 || s.Window > len(ws) || !s.classifyStatuses() || !s.valid(ws[s.Window-1]) ||
				(i > 0 && doc.Rows[i-1].Service == s.Service && doc.Rows[i-1].Window == s.Window) {
				return nil, errFleetSignals
			}
			out = s.appendPatterns(out, ws)
		}
		return out, nil
	})
}

func (s fleetSignalRow) appendPatterns(out []fleetPattern, ws []*fleetWindow) []fleetPattern {
	add := func(kind string, n int, note string) {
		if n > 0 {
			out = append(out, fleetPattern{Service: s.Service, Window: s.Window, Kind: kind, Count: n, Note: note})
		}
	}
	add("invalid_input", *s.Invalid, "参数校验信号，核对输入约束和调用方版本。")
	add("timeout", *s.Timeout, "超时信号，核对调用耗时和截止时间。")
	add("rejected", *s.Rejected, "业务拒绝信号，核对是否符合预期策略。")
	add("unclassified", *s.Errors-*s.Invalid-*s.Timeout-*s.Rejected, "其余错误行没有匹配到已知分类。")
	if s.Expected != nil && (*s.Expected > *s.Started || *s.Failed > 0) {
		missed := *s.Expected - *s.Started
		add("job_anomaly", missed+*s.Failed, fmt.Sprintf("到期任务 %d，未启动 %d，启动后失败 %d。核对调度与执行记录。", *s.Expected, missed, *s.Failed))
		out[len(out)-1].Missed = missed
		out[len(out)-1].Failed = *s.Failed
	}
	if s.Retries != nil && *s.Retries >= 6 && int64(*s.Retries) >= 3*int64(*s.Operations) {
		add("retry_storm", *s.Retries, fmt.Sprintf("%d 个操作触发重试，平均至少 3 次。核对重试预算与退避。", *s.Operations))
	}
	if s.Window >= 2 && fleetBurst(ws[s.Window-2], ws[s.Window-1]) {
		add("burst", *s.Errors, fmt.Sprintf("错误行从 %d 增至 %d，核对流量和任务记录，尚不能确认重试。", ws[s.Window-2].Errors, *s.Errors))
	}
	return out
}

// Require both raw volume and error share to rise. Only compare two
// adjacent fully labeled windows. The largest product is 2e18.
func fleetBurst(a, b *fleetWindow) bool {
	return a != nil && b != nil && a.Lines >= 20 && a.Labeled == a.Lines && b.Labeled == b.Lines &&
		b.Lines > a.Lines/5 && b.Errors >= 20 && b.Errors/3 >= a.Errors &&
		int64(b.Errors)*int64(a.Lines) >= 2*int64(a.Errors)*int64(b.Lines)
}
