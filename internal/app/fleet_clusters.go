package app

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	fleetEventLimit = 2048
	fleetEventGapMS = 60_000
)

var (
	errFleetEvents        = errors.New("请检查事件文件的 schema 1、完整时间范围、服务、匿名别名、类别和毫秒偏移，最多 2048 条、256 KiB")
	errFleetEventConflict = errors.New("同一服务的事件别名存在冲突，请核对事件类别、指纹和发生时间")
	fleetFingerprint      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
)

type fleetClusterEvent struct {
	Service     string `json:"service"`
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
	Kind        string `json:"kind"`
	AtMS        *int   `json:"at_ms"`
	duplicates  int
}

// Pattern is a report-local number. Input IDs, fingerprints and exact event
// timestamps never appear in the result. Windows are one-based and inclusive.
type fleetCluster struct {
	Service     string `json:"service"`
	Kind        string `json:"kind"`
	Pattern     int    `json:"pattern"`
	FirstWindow int    `json:"first_window"`
	LastWindow  int    `json:"last_window"`
	Count       int    `json:"count"`
	Duplicates  int    `json:"duplicates"`
}

func (v fleetCluster) writeText(b *strings.Builder) {
	fmt.Fprintf(b, "事件归并 %s  %s  模式 %d  第 %d 至 %d 窗  去重事件 %d  重复行 %d\n",
		v.Service, v.Kind, v.Pattern, v.FirstWindow, v.LastWindow, v.Count, v.Duplicates)
}

func clusterFleet(r fleetReport, path string) ([]fleetCluster, error) {
	return readExport(path, func(src io.Reader) ([]fleetCluster, error) {
		var doc struct {
			Schema int                 `json:"schema"`
			Start  time.Time           `json:"start"`
			End    time.Time           `json:"end"`
			Events []fleetClusterEvent `json:"events"`
		}
		raw, err := io.ReadAll(io.LimitReader(src, fleetMaxBytes+1))
		if err != nil || len(raw) > fleetMaxBytes || decodePolicy(raw, &doc) != nil || doc.Schema != 1 ||
			!doc.Start.Equal(r.Start) || !doc.End.Equal(r.End) || doc.Events == nil || len(doc.Events) > fleetEventLimit {
			return nil, errFleetEvents
		}
		services := make(map[string]bool, len(r.Services))
		for _, s := range r.Services {
			services[s.Service] = true
		}
		type eventKey struct{ service, id string }
		seen := make(map[eventKey]int)
		unique := make([]fleetClusterEvent, 0, len(doc.Events))
		for _, e := range doc.Events {
			if !services[e.Service] || !servicePattern.MatchString(e.ID) || !fleetFingerprint.MatchString(e.Fingerprint) ||
				e.AtMS == nil || *e.AtMS < 0 || int64(*e.AtMS) >= r.End.Sub(r.Start).Milliseconds() {
				return nil, errFleetEvents
			}
			switch e.Kind {
			case "error", "timeout", "panic", "slow", "business", "dependency", "unknown":
			default:
				return nil, errFleetEvents
			}
			key := eventKey{e.Service, e.ID}
			if i, ok := seen[key]; ok {
				prev := &unique[i]
				if prev.Fingerprint != e.Fingerprint || prev.Kind != e.Kind || *prev.AtMS != *e.AtMS {
					return nil, errFleetEventConflict
				}
				prev.duplicates++
				continue
			}
			seen[key] = len(unique)
			unique = append(unique, e)
		}
		return groupFleetEvents(unique, r.Minutes*60_000), nil
	})
}

// Group adjacent observations, not distance from the first observation.
// An episode may cross a bucket boundary or last longer than one gap.
func groupFleetEvents(events []fleetClusterEvent, windowMS int) []fleetCluster {
	slices.SortFunc(events, func(a, b fleetClusterEvent) int {
		return cmp.Or(cmp.Compare(a.Service, b.Service), cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.Fingerprint, b.Fingerprint), cmp.Compare(*a.AtMS, *b.AtMS))
	})
	out := []fleetCluster{}
	pattern := 0
	for i, e := range events {
		newPattern := i == 0 || events[i-1].Service != e.Service || events[i-1].Kind != e.Kind || events[i-1].Fingerprint != e.Fingerprint
		if newPattern {
			pattern++
		}
		window := *e.AtMS/windowMS + 1
		if newPattern || *e.AtMS-*events[i-1].AtMS > fleetEventGapMS {
			out = append(out, fleetCluster{Service: e.Service, Kind: e.Kind, Pattern: pattern, FirstWindow: window})
		}
		v := &out[len(out)-1]
		v.LastWindow = window
		v.Count++
		v.Duplicates += e.duplicates
	}
	return out
}
