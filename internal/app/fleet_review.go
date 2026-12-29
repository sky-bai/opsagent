package app

import (
	"fmt"
	"strings"
)

// The model only receives counts. The service, local request aliases,
// deployment and code history stay on this side of the boundary.
type fleetLinkedCounts struct {
	Failed           int `json:"failed"`
	Successful       int `json:"successful"`
	Unknown          int `json:"unknown"`
	FailedLinked     int `json:"failed_linked"`
	SuccessfulLinked int `json:"successful_linked"`
}

func (r fleetReport) linkedCounts() map[string]fleetLinkedCounts {
	if len(r.RequestChecks) == 0 {
		return nil
	}
	out := map[string]fleetLinkedCounts{}
	for _, c := range r.RequestChecks {
		switch c.Kind {
		case "mysql", "redis", "mq":
		default:
			continue
		}
		a := out[c.Kind]
		a.Failed += c.Failed
		a.Successful += c.Successful
		a.Unknown += c.Unknown
		a.FailedLinked += c.FailedMatched
		a.SuccessfulLinked += c.SuccessfulMatched
		out[c.Kind] = a
	}
	return out
}

func (r fleetReport) writeRepairReview(b *strings.Builder) {
	for _, v := range r.Outcomes {
		fmt.Fprintf(b, "业务结果 %s  样本 %d  成功 %d  失败 %d（HTTP 错误 %d，2xx 业务失败 %d）  未知 %d  缺结果码 %d  缺规则 %d  零耗时 %d  手填 %d\n", v.Service, v.Requests, v.Successful, v.Failed, v.HTTPFailures, v.BusinessFailures2xx, v.Unknown, v.MissingCode, v.MissingPolicy, v.ZeroDuration, v.Manual)
	}
	for _, v := range r.Versions {
		fmt.Fprintf(b, "部署 %s  %s  %s\n", v.Service, v.Status, v.Revision)
	}
	for _, c := range r.RequestChecks {
		fmt.Fprintf(b, "请求核对 %s/%s  %s  失败关联 %d/%d  成功关联 %d/%d  结果未知 %d  区间内事件 %d  未关联 %d  时间不符 %d（其中结束时刻 %d）  精度受限 %d（区间内 %d）  仅关键词 %d\n", c.Service, c.Kind, c.Status, c.FailedMatched, c.Failed, c.SuccessfulMatched, c.Successful, c.Unknown, c.InRequest, c.Unlinked, c.TimeMismatch, c.AtRequestEnd, c.PrecisionLimited, c.PrecisionLimitedInside, c.Keywords)
	}
	if len(r.Repairs) > 0 {
		b.WriteString("以下仅供人工审核，未修改代码或执行修复。\n")
	}
	for _, v := range r.Repairs {
		fmt.Fprintf(b, "%s/%s [%s]  %s\n  前提  %s\n  建议  %s\n  回归  %s\n", v.Service, v.Kind, v.Status, v.Evidence, v.Prerequisite, v.Change, v.Test)
	}
}

// Only fixed, anonymous counts may cross the optional cloud boundary.
// Pointer fields distinguish absent observations from measured zeroes.
type fleetObservationCounts struct {
	Groups           int  `json:"event_groups,omitempty"`
	Events           int  `json:"unique_events,omitempty"`
	Hops             int  `json:"checked_services,omitempty"`
	Hints            int  `json:"hint_services,omitempty"`
	Rejected         int  `json:"rejected,omitempty"`
	Suspected        int  `json:"suspected_faults,omitempty"`
	Unclassified     int  `json:"unclassified,omitempty"`
	Linked           int  `json:"linked_requests,omitempty"`
	Leads            int  `json:"same_id_only,omitempty"`
	Gaps             int  `json:"gap_items,omitempty"`
	Ready            *int `json:"ready,omitempty"`
	CoveredAny       *int `json:"covered_any,omitempty"`
	Sampled          int  `json:"sampled"`
	Unknown          int  `json:"unknown"`
	BusinessFailures int  `json:"business_failures_2xx"`
	PrecisionLimited int  `json:"precision_limited"`
}

func (r fleetReport) observationCounts() *fleetObservationCounts {
	var out fleetObservationCounts
	out.Gaps = len(r.Gaps)
	out.Groups = len(r.Clusters)
	for _, c := range r.Clusters {
		out.Events += c.Count
	}
	if r.Follow != nil {
		for _, v := range r.Follow.Steps {
			if v.Status == "observed" {
				out.Hops++
				if v.HintOnly {
					out.Hints++
				}
			}
		}
	}
	for _, v := range r.Business {
		out.Rejected += v.Rejected
		out.Suspected += v.Faults
		out.Unclassified += v.Unclassified
	}
	for _, v := range r.Traces {
		if v.Status == "linked" {
			out.Linked++
		} else if len(v.ObservedPeers) > 0 {
			out.Leads++
		}
	}
	if r.Inventory != nil {
		out.Ready = &r.Inventory.Ready
		out.CoveredAny = &r.Inventory.CoveredAny
	}
	for _, v := range r.Outcomes {
		out.Sampled += v.Requests
		out.Unknown += v.Unknown
		out.BusinessFailures += v.BusinessFailures2xx
	}
	for _, c := range r.RequestChecks {
		out.PrecisionLimited += c.PrecisionLimited
	}
	if out.Groups == 0 && out.Hops == 0 && out.Ready == nil && out.Sampled == 0 && out.PrecisionLimited == 0 {
		return nil
	}
	return &out
}
