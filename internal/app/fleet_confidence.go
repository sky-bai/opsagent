package app

import (
	"fmt"
	"strings"
)

// Grades describe observational support for one hypothesis. They are
// independent of queue position, model choices and log volume.
type fleetAssessment struct {
	Service string   `json:"service"`
	Kind    string   `json:"kind"`
	Level   string   `json:"level"`
	Support []string `json:"support"`
	Counter []string `json:"counter"`
	Missing []string `json:"missing"`
}

func (v fleetAssessment) writeText(b *strings.Builder) {
	fmt.Fprintf(b, "%s/%s [%s]  支持 %s  反例 %s  待补 %s\n", v.Service, v.Kind, v.Level, observationsText(v.Support), observationsText(v.Counter), observationsText(v.Missing))
}

func observationsText(values []string) string {
	if len(values) == 0 {
		return "未观测到"
	}
	return strings.Join(values, "。")
}

func assessFleet(r fleetReport) []fleetAssessment {
	byService := map[string]fleetBusinessReview{}
	for _, b := range r.Business {
		byService[b.Service] = b
	}
	outcomes := map[string]fleetOutcomeSummary{}
	for _, o := range r.Outcomes {
		outcomes[o.Service] = o
	}
	checks := map[string][]fleetRequestCheck{}
	for _, c := range r.RequestChecks {
		if c.Kind != "application" {
			checks[c.Service] = append(checks[c.Service], c)
		}
	}
	rows := map[string]fleetEvidence{}
	if r.Investigation != nil {
		for _, v := range r.Investigation.Rows {
			rows[v.Service] = v
		}
	}
	var out []fleetAssessment
	for _, s := range r.Services {
		name := s.Service
		b, o := byService[name], outcomes[name]
		before := len(out)
		candidates := checks[name]
		if len(candidates) == 0 {
			for _, kind := range []string{"mysql", "redis", "mq"} {
				candidates = append(candidates, fleetRequestCheck{Kind: kind, Service: name})
			}
		}
		for _, c := range candidates {
			n := 0
			if row := rows[name]; row.Errors == s.latestErrors() {
				n = row.matches(c.Kind)
			}
			if c.FailedMatched+c.SuccessfulMatched+c.Keywords+c.Unlinked+c.TimeMismatch+c.PrecisionLimitedInside+c.UnknownEvents+n == 0 {
				continue
			}
			a := fleetAssessment{name, c.Kind, "insufficient", []string{}, []string{}, []string{}}
			if n+c.Keywords > 0 {
				a.Support = append(a.Support, fmt.Sprintf("关键词命中日志 %d 行、请求内关键词 %d 条，仅供检索", n, c.Keywords))
			}
			if c.FailedMatched > 0 {
				a.Level = "weak"
				a.Support = append(a.Support, fmt.Sprintf("失败样本关联 %d/%d，含 %d 条错误和 %d 条慢调用", c.FailedMatched, c.Failed, c.Errors, c.Slow))
			}
			if c.Errors == 0 {
				a.Missing = append(a.Missing, "缺少失败请求区间内的依赖错误")
			}
			if c.Successful == 0 {
				a.Missing = append(a.Missing, "缺少成功对照")
			}
			if c.SuccessfulMatched > 0 {
				a.Counter = append(a.Counter, fmt.Sprintf("成功样本也有关联 %d/%d", c.SuccessfulMatched, c.Successful))
			}
			if b.Rejected > 0 {
				a.Counter = append(a.Counter, "失败样本含已知业务拒绝，需分离后重新核对")
			}
			gaps := c.Unlinked + c.TimeMismatch + c.PrecisionLimitedInside + c.UnknownEvents
			if gaps > 0 || c.Unknown > 0 {
				a.Missing = append(a.Missing, "部分事件无法归属或请求结果未知")
			}
			if c.Errors > 0 && c.FailedMatched > 0 && c.Successful > 0 && b.Rejected == 0 {
				switch {
				case c.FailedMatched*c.Successful <= c.SuccessfulMatched*c.Failed:
					a.Counter = append(a.Counter, "失败组关联比例不高于成功组")
				case c.SuccessfulMatched == 0 && c.Successful >= 3 && c.FailedMatched >= 3 && c.FailedMatched == c.Failed && c.Slow == 0 && gaps+c.Unknown == 0 && b.Unclassified == 0:
					a.Level = "strong"
				default:
					a.Level = "moderate"
				}
			}
			if b.Unclassified > 0 {
				a.Missing = append(a.Missing, "排除未分类业务拒绝")
			}
			if c.FailedMatched > 0 && c.FailedMatched < c.Failed {
				a.Counter = append(a.Counter, "部分失败请求没有对应的依赖信号")
			}
			if c.Errors > 0 && c.Successful > 0 && (c.Successful < 3 || c.FailedMatched < 3) {
				a.Missing = append(a.Missing, "扩大失败关联和成功对照样本")
			}
			a.Missing = append(a.Missing, "复现依赖错误如何传递到业务结果")
			out = append(out, a)
		}
		if o.Failed > 0 || len(out) == before && s.latestErrors() > 0 {
			a := fleetAssessment{name, "application", "insufficient", []string{}, []string{}, []string{}}
			if s.latestErrors() > 0 {
				a.Support = append(a.Support, fmt.Sprintf("末窗有 %d 行应用错误，需核对实际请求", s.latestErrors()))
			}
			if b.Rejected > 0 {
				a.Counter = append(a.Counter, fmt.Sprintf("%d 次失败符合预期拒绝规则", b.Rejected))
			}
			if b.Faults+o.HTTPFailures > 0 {
				a.Level = "weak"
				a.Support = append(a.Support, fmt.Sprintf("HTTP 失败 %d 次，业务码疑似异常 %d 次", o.HTTPFailures, b.Faults))
			}
			if b.Unclassified > 0 {
				a.Missing = append(a.Missing, "核对未分类业务码")
			}
			if o.Failed == 0 {
				a.Missing = append(a.Missing, "确认业务是否失败")
			}
			a.Missing = append(a.Missing, "核实部署提交和失败请求实际经过的返回分支")
			out = append(out, a)
		}
	}
	return out
}
