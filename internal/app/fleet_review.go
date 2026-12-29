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
	for _, v := range r.Versions {
		fmt.Fprintf(b, "部署 %s  %s  %s\n", v.Service, v.Status, v.Revision)
	}
	for _, c := range r.RequestChecks {
		fmt.Fprintf(b, "请求核对 %s/%s  %s  失败关联 %d/%d  成功关联 %d/%d  结果未知 %d  区间内事件 %d  未关联 %d  时间不符 %d（其中结束时刻 %d）  仅关键词 %d\n", c.Service, c.Kind, c.Status, c.FailedMatched, c.Failed, c.SuccessfulMatched, c.Successful, c.Unknown, c.InRequest, c.Unlinked, c.TimeMismatch, c.AtRequestEnd, c.Keywords)
	}
	if len(r.Repairs) > 0 {
		b.WriteString("以下仅供人工审核，未修改代码或执行修复。\n")
	}
	for _, v := range r.Repairs {
		fmt.Fprintf(b, "%s/%s [%s]  %s\n  前提  %s\n  建议  %s\n  回归  %s\n", v.Service, v.Kind, v.Status, v.Evidence, v.Prerequisite, v.Change, v.Test)
	}
}
