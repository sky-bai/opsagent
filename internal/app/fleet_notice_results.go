package app

import (
	"fmt"
	"slices"

	"github.com/sky-bai/opsagent/pkg/correlation"
)

// The adapter joins inside its trust boundary. One anonymous group represents
// one distinct trace in one service, never a count of failed requests.
type noticeResultEvidence struct {
	noticePartial
	ResultService string                    `json:"result_service"`
	ResultSource  string                    `json:"result_source"`
	Scope         string                    `json:"scope"`
	Groups        []correlation.ResultGroup `json:"groups"`
}

// Results are scoped to the terminal record's producer. A successful gateway
// response, for example, cannot prove that a device applied a command.
type noticeResults struct {
	Scope           string `json:"scope"`
	ResultService   string `json:"result_service"`
	Success         int    `json:"success"`
	Failure         int    `json:"failure"`
	Cancelled       int    `json:"cancelled"`
	Unknown         int    `json:"unknown"`
	TransportFailed int    `json:"transport_failed"`
	Missing         int    `json:"missing"`
	Ambiguous       int    `json:"ambiguous"`
	TimeMismatch    int    `json:"time_mismatch"`
	Untraced        int    `json:"untraced_lines"`
}

func (v *noticeResults) add(g correlation.ResultGroup, window int64) bool {
	if g.Candidates == nil || *g.Candidates < 0 || *g.Candidates > 1_000_000 {
		return false
	}
	if *g.Candidates != 1 {
		if g.Before != nil || g.After != nil || g.Transport != nil || g.Outcome != nil {
			return false
		}
		if *g.Candidates == 0 {
			v.Missing++
		} else {
			v.Ambiguous++
		}
		return true
	}
	if g.Before == nil || g.After == nil || *g.Before < -window || *g.Before > window || *g.After < -window || *g.After > window ||
		*g.Before+*g.After > window || g.Transport == nil || g.Outcome == nil ||
		!slices.Contains([]string{"ok", "failed", "unknown"}, *g.Transport) ||
		!slices.Contains([]string{"success", "failure", "cancelled", "unknown"}, *g.Outcome) {
		return false
	}
	switch {
	case *g.Before < 0 || *g.After < 0:
		v.TimeMismatch++
	case *g.Transport == "failed":
		v.TransportFailed++
	case *g.Transport != "ok":
		v.Unknown++
	case *g.Outcome == "success":
		v.Success++
	case *g.Outcome == "failure":
		v.Failure++
	case *g.Outcome == "cancelled":
		v.Cancelled++
	default:
		v.Unknown++
	}
	return true
}

func (r fleetReport) assessResults(e noticeResultEvidence) *noticeDecision {
	scope := map[string]string{"gateway": "网关", "rpc": "RPC", "device": "设备", "job": "任务"}[e.Scope]
	if scope == "" || len(e.Groups) == 0 || len(e.Groups) > 32 || len(e.Groups) != e.Traces {
		return nil
	}
	i := slices.IndexFunc(r.Services, func(s fleetFinding) bool { return s.Service == e.ResultService && s.Source == e.ResultSource })
	if i < 0 {
		return nil
	}
	windows := r.Services[i].Windows
	if len(windows) == 0 {
		return nil
	}
	w := windows[len(windows)-1]
	if w == nil || w.Lines == 0 {
		return nil
	}
	v := noticeResults{Scope: e.Scope, ResultService: e.ResultService, Untraced: e.Errors - e.Traced}
	remaining := e.Traced
	for _, g := range e.Groups {
		if g.Lines < 1 || g.Lines > remaining || !v.add(g, int64(r.Minutes)*60_000_000) {
			return nil
		}
		remaining -= g.Lines
	}
	if remaining != 0 {
		return nil
	}
	// These checks only add context. Even complete success cannot cross the
	// separate suppression gate for a fully verified local cancellation.
	summary := fmt.Sprintf("取消 %d 行，超时 %d 行，严重 %d 行。%s %s 关联 %d 组：成功 %d，失败 %d，取消 %d，未知 %d，传输失败 %d。未匹配 %d，多候选 %d，时间不符 %d，缺编号 %d 行。",
		e.Canceled, e.Timeouts, e.Critical, scope, e.ResultService, e.Traces, v.Success, v.Failure, v.Cancelled, v.Unknown, v.TransportFailed, v.Missing, v.Ambiguous, v.TimeMismatch, v.Untraced)
	return &noticeDecision{critical: e.Critical > 0, Service: e.Service, Reason: "correlated", Results: &v, Summary: summary}
}
