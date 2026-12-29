package app

import (
	"context"
	"time"

	"github.com/sky-bai/opsagent/pkg/victorialogs"
)

// A plan is scoped to one closed window. Only fixed decisions and counts
// survive a restart. Per-attempt I/O remains in query_stats.
type investigation struct {
	Steps []investigationStep `json:"steps"`
	Stop  string              `json:"stop_reason"`
	Next  string              `json:"next_check"`
}

type investigationStep struct {
	Tool    string `json:"tool"`
	Reason  string `json:"reason"`
	Samples int    `json:"samples"`
	Matched int    `json:"matched"`
}

func (i *investigation) stop(reason, next string) *investigation {
	i.Stop, i.Next = reason, next
	return i
}

// Two possible reads, both shared across all routes. A second projection
// must never increment event counts or discard a verified first observation.
func (v victoriaInput) investigateWindow(ctx context.Context, d *discoveryReport, w *traceWindow, targets map[string]*eventLink, links map[string][]eventLink) *investigation {
	plan := &investigation{Steps: []investigationStep{}}
	if len(links) == 0 {
		return plan.stop("no_samples", "没有待补查的异常样本。")
	}
	if len(targets) == 0 {
		return plan.stop("no_unique_key", "核对采样请求的关联字段、唯一性和读取状态。")
	}
	v.matchEvents(ctx, d, w, targets)
	plan.Steps = append(plan.Steps, investigationStep{Tool: "application_events", Reason: "unique_request", Samples: len(targets)})
	if d.EventCoverage == nil {
		return plan.stop("events_unavailable", "核对事件查询权限、范围和容量，保留已有告警。")
	}
	selected, reason := dependencyTargets(d, w, links, &plan.Steps[0])
	if plan.Steps[0].Matched == 0 {
		return plan.stop("no_aligned_event", "核对请求与事件的时间范围和关联字段。")
	}
	if len(selected) == 0 {
		return plan.stop("no_dependency_signal", "已关联事件，但未发现慢样本或警告、错误，核对响应与业务结果。")
	}
	step := investigationStep{Tool: "dependency_timings", Reason: reason, Samples: len(selected)}
	batch := newDependencyBatch()
	started := time.Now()
	stats, err := v.client.ReadDependencies(ctx, d.Start, d.End, v.traceField, func(at time.Time, key, _ string, dep victorialogs.Dependency) error {
		batch.observe(at, selected[key], w.intervals[key], dep)
		return nil
	})
	d.QueryStats.add(started, stats, err)
	plan.Steps = append(plan.Steps, step)
	if err != nil {
		d.Dependencies = &dependencyWindow{State: "unavailable"}
		return plan.stop("dependencies_unavailable", "依赖补查未完成，保留已关联的应用事件，核对查询范围与容量。")
	}
	d.Dependencies = batch.finish(selected)
	for _, link := range selected {
		for _, kind := range dependencyKinds {
			if link.Dependencies.ByKind[kind].State != "missing" {
				plan.Steps[1].Matched++
				break
			}
		}
	}
	if plan.Steps[1].Matched == 0 {
		return plan.stop("no_request_timing", "未取得请求内的依赖耗时，核对埋点和调用边界，不能用同窗资源压力代替。")
	}
	return plan.stop("request_timing_found", "对比请求内的依赖耗时与未覆盖区间，核实重叠、等待和重试。")
}

// Return only qualifying samples. The trigger describes the entire query,
// so the slow and error signals can belong to different requests.
func dependencyTargets(d *discoveryReport, w *traceWindow, links map[string][]eventLink, first *investigationStep) (map[string]*eventLink, string) {
	selected := map[string]*eventLink{}
	slow, trouble := false, false
	for _, row := range d.Routes {
		for j, link := range links[row.ID] {
			if link.State != "matched" {
				continue
			}
			first.Matched++
			sample := row.RCA.Samples[j]
			latency := row.Policy != nil && (sample.DurationMS >= row.Policy.SlowMS || row.Policy.APIP95MS > 0 && sample.DurationMS >= row.Policy.APIP95MS)
			problem := link.Errors+link.Warnings > 0
			if !latency && !problem {
				continue
			}
			key := w.requests[projection{row.ID, sample}].key
			selected[key] = &links[row.ID][j]
			slow = slow || latency
			trouble = trouble || problem
		}
	}
	reason := "aligned_warning_or_error"
	if slow && trouble {
		reason = "slow_and_event_signals"
	} else if slow {
		reason = "slow_sample"
	}
	return selected, reason
}
