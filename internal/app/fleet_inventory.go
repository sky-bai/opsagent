package app

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// --inventory covers the entire export. Source keys are fleet service
// aliases, not the non-unique fleet source label. Kinds: container/direct/otel.
type fleetInventory struct {
	Schema   int                     `json:"schema"`
	Start    time.Time               `json:"start"`
	End      time.Time               `json:"end"`
	Ready    []string                `json:"ready"`
	Mappings []fleetInventoryMapping `json:"mappings"`
}

type fleetInventoryMapping struct {
	Identity string `json:"identity"`
	Service  string `json:"service"`
	Kind     string `json:"kind"`
}

type fleetInventoryReport struct {
	Ready           int                      `json:"ready"`
	Mapped          int                      `json:"mapped"`
	CoveredAny      int                      `json:"covered_any"`
	CoveredLatest   int                      `json:"covered_latest"`
	CoveredAll      int                      `json:"covered_all"`
	UnmappedSources []string                 `json:"unmapped_sources"`
	Windows         []fleetInventoryCounts   `json:"windows"`
	Identities      []fleetInventoryIdentity `json:"identities"`
}

type fleetInventoryCounts struct {
	Covered  int `json:"covered"`
	Empty    int `json:"empty"`
	Missing  int `json:"missing"`
	Unmapped int `json:"unmapped"`
}

type fleetInventoryIdentity struct {
	Identity string                  `json:"identity"`
	Sources  []fleetInventoryMapping `json:"sources"`
	Windows  []string                `json:"windows"`
}

var (
	errFleetInventory = errors.New("请检查就绪清单的 schema 1、完整时间范围、1–1024 个唯一就绪身份和最多 1024 条来源映射，文件上限 256 KiB")
	errFleetMapping   = errors.New("日志来源映射有歧义，同一服务别名只能对应一个就绪身份和一种来源类型")
)

func inspectFleetInventory(r fleetReport, path string) (*fleetInventoryReport, error) {
	return readExport(path, func(rd io.Reader) (*fleetInventoryReport, error) {
		var doc fleetInventory
		raw, err := io.ReadAll(io.LimitReader(rd, fleetMaxBytes+1))
		if err != nil || len(raw) > fleetMaxBytes || decodePolicy(raw, &doc) != nil || doc.Schema != 1 ||
			!doc.Start.Equal(r.Start) || !doc.End.Equal(r.End) || len(doc.Ready) == 0 || len(doc.Ready) > 1024 ||
			doc.Mappings == nil || len(doc.Mappings) > 1024 {
			return nil, errFleetInventory
		}
		return doc.inspect(r)
	})
}

func (doc fleetInventory) inspect(r fleetReport) (*fleetInventoryReport, error) {
	slices.Sort(doc.Ready)
	byIdentity := make(map[string][]fleetInventoryMapping, len(doc.Ready))
	for _, id := range doc.Ready {
		if !servicePattern.MatchString(id) || byIdentity[id] != nil {
			return nil, errFleetInventory
		}
		byIdentity[id] = []fleetInventoryMapping{}
	}
	series := make(map[string][]*fleetWindow, len(r.Services))
	for _, s := range r.Services {
		series[s.Service] = s.Windows
	}
	byService := make(map[string]fleetInventoryMapping)
	for _, m := range doc.Mappings {
		if byIdentity[m.Identity] == nil || series[m.Service] == nil ||
			(m.Kind != "container" && m.Kind != "direct" && m.Kind != "otel") {
			return nil, errFleetInventory
		}
		if old, ok := byService[m.Service]; ok && old != m {
			return nil, errFleetMapping
		}
		byService[m.Service] = m
	}

	// Traverse each alias once, independent of mapping order and duplicates.
	x := &fleetInventoryReport{
		Ready: len(doc.Ready), UnmappedSources: []string{},
		Windows: make([]fleetInventoryCounts, len(r.Coverage)),
	}
	for _, s := range r.Services {
		if m, ok := byService[s.Service]; ok {
			byIdentity[m.Identity] = append(byIdentity[m.Identity], m)
		} else {
			x.UnmappedSources = append(x.UnmappedSources, s.Service)
		}
	}
	slices.Sort(x.UnmappedSources)
	for _, id := range doc.Ready {
		sources := byIdentity[id]
		if len(sources) > 0 {
			x.Mapped++
		}
		item := fleetInventoryIdentity{Identity: id, Sources: sources}
		covered := 0
		for i := range x.Windows {
			state := fleetInventoryState(sources, series, i)
			item.Windows = append(item.Windows, state)
			switch state {
			case "covered":
				covered++
				x.Windows[i].Covered++
			case "empty":
				x.Windows[i].Empty++
			case "missing":
				x.Windows[i].Missing++
			case "unmapped":
				x.Windows[i].Unmapped++
			}
		}
		if covered > 0 {
			x.CoveredAny++
		}
		if covered == len(x.Windows) {
			x.CoveredAll++
		}
		x.Identities = append(x.Identities, item)
	}
	x.CoveredLatest = x.Windows[len(x.Windows)-1].Covered
	return x, nil
}

// Take the union of positive observations, never the sum of log rows.
// A zero-row sample confirms a read but cannot establish service health.
func fleetInventoryState(sources []fleetInventoryMapping, series map[string][]*fleetWindow, i int) string {
	if len(sources) == 0 {
		return "unmapped"
	}
	state := "missing"
	for _, m := range sources {
		if w := series[m.Service][i]; w != nil {
			if w.Lines > 0 {
				return "covered"
			}
			state = "empty"
		}
	}
	return state
}

func (x *fleetInventoryReport) writeText(b *strings.Builder) {
	w := x.Windows[len(x.Windows)-1]
	fmt.Fprintf(b, "就绪身份 %d 个，已映射 %d 个。至少一窗有日志 %d 个，末窗有日志 %d 个，每窗都有日志 %d 个。\n",
		x.Ready, x.Mapped, x.CoveredAny, x.CoveredLatest, x.CoveredAll)
	fmt.Fprintf(b, "末窗零行 %d 个，缺少观测 %d 个，未映射身份 %d 个。未映射来源 %d 个。\n",
		w.Empty, w.Missing, w.Unmapped, len(x.UnmappedSources))
}
