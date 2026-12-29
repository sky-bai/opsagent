package app

import (
	"fmt"
	"strings"
)

// Window numbers are one-based in export order. Mapping issues do not
// describe observations, so neither window list is populated for them.
type fleetGap struct {
	Kind           string `json:"kind"`
	Identity       string `json:"identity,omitempty"`
	Service        string `json:"service,omitempty"`
	MissingWindows []int  `json:"missing_windows,omitempty"`
	EmptyWindows   []int  `json:"empty_windows,omitempty"`
	NextCheck      string `json:"next_check"`
}

func discoverFleetGaps(r fleetReport) []fleetGap {
	if r.Inventory == nil {
		return nil
	}
	series := make(map[string][]*fleetWindow, len(r.Services))
	for _, s := range r.Services {
		series[s.Service] = s.Windows
	}
	gaps := []fleetGap{}
	for _, id := range r.Inventory.Identities {
		if g := identityGap(id); g.Kind != "" {
			gaps = append(gaps, g)
		}
		if len(id.Sources) < 2 {
			continue
		}
		// A path can be obscured by a sibling only when the identity has
		// positive coverage. Other windows already belong to identityGap.
		for _, src := range id.Sources {
			g := fleetGap{Kind: "path_gap", Identity: id.Identity, Service: src.Service}
			for i, state := range id.Windows {
				if state != "covered" {
					continue
				}
				if w := series[src.Service][i]; w == nil {
					g.MissingWindows = append(g.MissingWindows, i+1)
				} else if w.Lines == 0 {
					g.EmptyWindows = append(g.EmptyWindows, i+1)
				}
			}
			if len(g.MissingWindows)+len(g.EmptyWindows) > 0 {
				switch src.Kind {
				case "container":
					g.NextCheck = "对照同身份的其他来源，核对该容器的输出、采集标签和轮转位置。"
				case "direct":
					g.NextCheck = "对照同身份的其他来源，核对该直写路径的写入条件、队列积压和目标流。"
				case "otel":
					g.NextCheck = "对照同身份的其他来源，核对 OpenTelemetry 日志管道的过滤、队列和导出计数。"
				}
				gaps = append(gaps, g)
			}
		}
	}
	for _, service := range r.Inventory.UnmappedSources {
		gaps = append(gaps, fleetGap{
			Kind: "unmapped_source", Service: service,
			NextCheck: "核对来源归属和就绪清单范围，确认后再补充显式映射。",
		})
	}
	return gaps
}

// Select one explanation per identity, preserving all affected windows.
// A successful read with zero lines is distinct from a missing sample.
func identityGap(id fleetInventoryIdentity) fleetGap {
	g := fleetGap{Identity: id.Identity}
	if len(id.Sources) == 0 {
		g.Kind = "unmapped_identity"
		g.NextCheck = "核对就绪身份与日志别名，确认采集路径后补充映射。"
		return g
	}
	for i, state := range id.Windows {
		switch state {
		case "missing":
			g.MissingWindows = append(g.MissingWindows, i+1)
		case "empty":
			g.EmptyWindows = append(g.EmptyWindows, i+1)
		}
	}
	n, missing, empty := len(id.Windows), len(g.MissingWindows), len(g.EmptyWindows)
	switch {
	case missing+empty == 0:
		return fleetGap{}
	case missing == n:
		g.Kind = "missing_all"
		g.NextCheck = "所有窗口都缺少观测，核对采集任务是否执行、查询权限和时间范围。"
	case empty == n:
		g.Kind = "empty_all"
		g.NextCheck = "每窗采样均为零行，核对同期流量、日志输出条件和过滤规则。"
	case missing+empty == n:
		g.Kind = "missing_and_empty"
		g.NextCheck = "缺观测与零行并存，先核对缺窗的采集记录，再对照零行窗口的流量。"
	case id.Windows[n-1] == "missing":
		g.Kind = "latest_missing"
		g.NextCheck = "此前有日志，末窗缺少观测，核对末窗采集进度、导出完成时间和写入延迟。"
	case id.Windows[n-1] == "empty":
		g.Kind = "latest_empty"
		g.NextCheck = "此前有日志，末窗采样为零行，核对流量变化、输出条件和过滤规则。"
	default:
		g.Kind = "intermittent"
		g.NextCheck = "末窗有日志，逐窗对照此前的流量、采集进度和写入延迟。"
	}
	return g
}

func (g fleetGap) writeText(b *strings.Builder) {
	fmt.Fprintf(b, "覆盖核查 %s", g.Kind)
	if g.Identity != "" {
		fmt.Fprintf(b, " 身份 %s", g.Identity)
	}
	if g.Service != "" {
		fmt.Fprintf(b, " 来源 %s", g.Service)
	}
	if len(g.MissingWindows) != 0 {
		fmt.Fprintf(b, " 缺观测窗 %v", g.MissingWindows)
	}
	if len(g.EmptyWindows) != 0 {
		fmt.Fprintf(b, " 零行窗 %v", g.EmptyWindows)
	}
	fmt.Fprintf(b, "  %s\n", g.NextCheck)
}
