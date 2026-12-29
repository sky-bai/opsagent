package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	fleetDailyEntries = 2048
	fleetDailyBytes   = 32 << 20
	fleetDailySources = 256
)

var (
	errDailyDir     = errors.New("请使用固定的本地窗口导出目录，拒绝符号链接，最多 2048 个条目、合计 32 MiB")
	errDailyDate    = errors.New("请提供有效的 IANA 时区和 YYYY-MM-DD 日期")
	errDailyOverlap = errors.New("同一服务来源的观测存在重叠或计数冲突，请核对原始窗口")
)

type fleetDailySource struct {
	Service      string `json:"service"`
	Source       string `json:"source"`
	Lines        int64  `json:"lines"`
	Labeled      int64  `json:"labeled"`
	Errors       int64  `json:"errors"`
	Windows      int    `json:"windows"`
	Empty        int    `json:"empty_windows"`
	Missing      int    `json:"missing_minutes"`
	ErrorWindows int    `json:"error_windows"`
	Peak         int    `json:"peak_errors"`
	PeakStart    string `json:"peak_start,omitempty"`
	PeakMinutes  int    `json:"peak_minutes,omitempty"`
}

type fleetDailyReport struct {
	Date       string             `json:"date"`
	Zone       string             `json:"timezone"`
	Start      time.Time          `json:"start"`
	End        time.Time          `json:"end"`
	Minutes    int                `json:"minutes"`
	Status     string             `json:"status"`
	Files      int                `json:"files"`
	Duplicates int                `json:"duplicate_windows"`
	Lines      int64              `json:"lines"`
	Labeled    int64              `json:"labeled"`
	Errors     int64              `json:"errors"`
	RootCause  string             `json:"root_cause"`
	Sources    []fleetDailySource `json:"sources"`
}

func fleetDailyCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("fleet daily", flag.ContinueOnError)
	dir, date, zone, format := "", "", "UTC", "markdown"
	singleString(fs, &dir, "dir", "只含固定 fleet 窗口导出的目录")
	singleString(fs, &date, "date", "YYYY-MM-DD，默认目标时区的前一个自然日")
	singleString(fs, &zone, "tz", "IANA 时区，默认 UTC")
	singleString(fs, &format, "format", "markdown（默认）或 json")
	if err := parseLocal(ctx, fs, args, out); err != nil {
		return err
	}
	if dir == "" || format != "json" && format != "markdown" {
		return errors.New("请指定 fleet daily --dir，支持 markdown 或 json")
	}
	r, err := fleetDay(date, zone, time.Now())
	if err != nil {
		return err
	}
	if err := r.collect(ctx, dir); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if format == "json" {
		return json.NewEncoder(out).Encode(r)
	}
	return r.markdown(out)
}

func fleetDay(date, zone string, now time.Time) (fleetDailyReport, error) {
	var r fleetDailyReport
	if zone == "Local" || zone == "" || len(zone) > 100 || strings.ContainsAny(zone, "\\\r\n`") {
		return r, errDailyDate
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return r, errDailyDate
	}
	if date == "" {
		y, m, d := now.In(loc).Date()
		date = time.Date(y, m, d-1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	}
	start, err := time.ParseInLocation(time.DateOnly, date, loc)
	if err != nil || start.Year() < 1 || start.Format(time.DateOnly) != date || start.Hour() != 0 {
		return r, errDailyDate
	}
	end := start.AddDate(0, 0, 1)
	if end.Year() > 9999 || !end.After(start) || end.Hour() != 0 || start.Unix()%60 != 0 || end.Unix()%60 != 0 {
		return r, errDailyDate
	}
	return fleetDailyReport{Date: date, Zone: zone, Start: start, End: end, Minutes: int(end.Sub(start) / time.Minute), Status: "no_data", RootCause: "unknown", Sources: []fleetDailySource{}}, nil
}

type dailyPair struct{ service, source string }
type dailyObservation struct {
	fleetWindow
	minutes int
}

// Minute offsets are elapsed time from local midnight. The repeated wall
// clock hour on a fall-back day therefore has distinct positions.
type dailyTimeline map[dailyPair]map[int]dailyObservation

func (r *fleetDailyReport) collect(ctx context.Context, dir string) error {
	timeline := dailyTimeline{}
	err := walkFleetExports(ctx, dir, fleetMaxBytes, func(path string) error {
		data, err := readExport(path, readFleet)
		if err != nil {
			return err
		}
		return r.add(data, timeline)
	})
	if err != nil {
		return err
	}
	return r.summarize(timeline)
}

func walkFleetExports(ctx context.Context, dir string, maxFile int64, visit func(string) error) error {
	dir = filepath.Clean(dir)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return errDailyDir
	}
	f, err := os.Open(dir)
	if err != nil {
		return errDailyDir
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return errDailyDir
	}
	entries, err := f.ReadDir(fleetDailyEntries + 1)
	if (err != nil && !errors.Is(err, io.EOF)) || len(entries) > fleetDailyEntries {
		return errDailyDir
	}
	var bytes int64
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errDailyDir
		}
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		file, err := entry.Info()
		if err != nil || !file.Mode().IsRegular() || file.Size() > maxFile {
			return errDailyDir
		}
		bytes += file.Size()
		if bytes > fleetDailyBytes {
			return errDailyDir
		}
		if err := visit(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	after, err := f.Stat()
	if err != nil || !after.ModTime().Equal(opened.ModTime()) {
		return errDailyDir
	}
	return nil
}

func (r *fleetDailyReport) add(f fleetExport, timeline dailyTimeline) error {
	if !f.Start.Before(r.End) || !f.end().After(r.Start) {
		return nil
	}
	r.Files++
	offset := int(f.Start.Sub(r.Start) / time.Minute)
	for _, s := range f.Services {
		key := dailyPair{s.Service, s.Source}
		if timeline[key] == nil {
			if len(timeline) >= fleetDailySources {
				return errors.New("日报最多包含 256 个服务来源组合")
			}
			timeline[key] = map[int]dailyObservation{}
		}
		series := timeline[key]
		for i, w := range s.Windows {
			at := offset + i*f.Minutes
			if at >= r.Minutes || at+f.Minutes <= 0 {
				continue
			}
			if at < 0 || at+f.Minutes > r.Minutes {
				return errors.New("单个窗口跨越当地午夜，请在导出前对齐边界")
			}
			if w == nil {
				continue
			}
			obs := dailyObservation{*w, f.Minutes}
			if old, ok := series[at]; ok {
				if old != obs {
					return errDailyOverlap
				}
				r.Duplicates++
				continue
			}
			series[at] = obs
		}
	}
	return nil
}

func (r *fleetDailyReport) summarize(timeline dailyTimeline) error {
	if len(timeline) > 0 {
		r.Status = "complete"
	}
	for pair, series := range timeline {
		s := fleetDailySource{Service: pair.service, Source: pair.source, Missing: r.Minutes}
		positions := make([]int, 0, len(series))
		for at := range series {
			positions = append(positions, at)
		}
		slices.Sort(positions)
		next := 0
		for _, at := range positions {
			w := series[at]
			if at < next {
				return errDailyOverlap
			}
			next = at + w.minutes
			s.Windows++
			s.Missing -= w.minutes
			s.Lines += int64(w.Lines)
			s.Labeled += int64(w.Labeled)
			s.Errors += int64(w.Errors)
			if w.Lines == 0 {
				s.Empty++
			}
			if w.Errors > 0 {
				s.ErrorWindows++
			}
			if w.Errors > s.Peak {
				s.Peak = w.Errors
				s.PeakStart = r.Start.Add(time.Duration(at) * time.Minute).Format(time.RFC3339)
				s.PeakMinutes = w.minutes
			}
		}
		if s.Missing > 0 || s.Labeled < s.Lines {
			r.Status = "partial"
		}
		r.Sources = append(r.Sources, s)
		r.Errors += s.Errors
		r.Lines += s.Lines
		r.Labeled += s.Labeled
	}
	slices.SortFunc(r.Sources, func(a, b fleetDailySource) int {
		return cmp.Or(cmp.Compare(b.Errors, a.Errors), strings.Compare(a.Service, b.Service), strings.Compare(a.Source, b.Source))
	})
	return nil
}

func (r fleetDailyReport) markdown(out io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# 故障日报 · %s（%s）\n\n覆盖状态 `%s`，当日 %d 分钟。%d 份相关导出，%d 个服务来源组合，已排除 %d 条重复窗口记录。\n\n", r.Date, r.Zone, r.Status, r.Minutes, r.Files, len(r.Sources), r.Duplicates)
	if len(r.Sources) == 0 {
		b.WriteString("缺少当天窗口，无法判断服务状态。请核对日期、时区和采集范围。\n")
	} else {
		fmt.Fprintf(&b, "观测到 %d 行日志，其中 %d 行有级别，%d 行错误。不同来源可能记录同一事件，无法据此确定事故数或根因。\n\n", r.Lines, r.Labeled, r.Errors)
		if s := r.Sources[0]; s.Errors > 0 {
			fmt.Fprintf(&b, "优先核查 `%s`（`%s`）从 %s 开始的 %d 分钟窗口，按请求对照业务结果和重试记录。\n\n", s.Service, s.Source, s.PeakStart, s.PeakMinutes)
		}
		b.WriteString("| 服务 | 来源 | 错误行 | 有错误窗口 / 观测窗口 | 空窗 | 未标级别行 | 缺失分钟 | 单窗峰值与起点 |\n|---|---|---:|---:|---:|---:|---:|---|\n")
		for _, s := range r.Sources {
			peak := "—"
			if s.Peak > 0 {
				peak = fmt.Sprintf("%d · %s（%d 分钟）", s.Peak, s.PeakStart, s.PeakMinutes)
			}
			fmt.Fprintf(&b, "| `%s` | `%s` | %d | %d / %d | %d | %d | %d | %s |\n", s.Service, s.Source, s.Errors, s.ErrorWindows, s.Windows, s.Empty, s.Lines-s.Labeled, s.Missing, peak)
		}
		b.WriteString("\n空窗表示已观测到零行。缺失时间、缺少级别和未列出的服务应单独核查。窗口长度会影响峰值比较。\n")
	}
	_, err := io.WriteString(out, b.String())
	return err
}
