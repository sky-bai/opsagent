package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

var errNoticeAudit = errors.New("通知审计不可用，请检查专用私有目录、窗口冲突与空间，核实投递状态后再处理")

// Store one complete window per file. A hard link publishes the sealed file
// without replacing a prior result or following an existing destination link.
// Only pass explicitly projected counters and fixed enums as summary.
func writeNoticeAudit(dir string, end time.Time, minutes int, summary any) error {
	if !privateCaseDir(dir) || end.IsZero() || !end.Equal(end.Truncate(time.Minute)) || minutes < 1 || minutes > 60 || summary == nil {
		return errNoticeAudit
	}
	end = end.UTC()
	path := filepath.Join(dir, fmt.Sprintf("notice-%s-%02dm.json", end.Format("20060102T150405Z"), minutes))
	f, err := os.CreateTemp(dir, ".notice-*")
	if err != nil {
		return errNoticeAudit
	}
	defer os.Remove(f.Name())
	record := struct {
		Schema  int       `json:"schema"`
		End     time.Time `json:"end"`
		Minutes int       `json:"minutes"`
		Summary any       `json:"summary"`
	}{1, end, minutes, summary}
	if err = json.NewEncoder(f).Encode(record); err == nil {
		err = f.Chmod(0400)
	}
	if err == nil {
		err = f.Sync()
	}
	if f.Close() != nil || err != nil || os.Link(f.Name(), path) != nil {
		return errNoticeAudit
	}
	return nil
}

type noticeAuditSummary struct {
	Escalated       int    `json:"escalated,omitempty"`
	Status          string `json:"status"`
	Opened          int    `json:"opened"`
	Recovered       int    `json:"recovered"`
	Suppressed      int    `json:"suppressed"`
	Checked         int    `json:"checked"`
	Partial         int    `json:"partial"`
	AdviceAvailable bool   `json:"model_advice_available"`
	ModelRequests   int    `json:"model_requests"`
	UnknownUsage    int    `json:"unknown_usage"`
	Tokens          int64  `json:"known_tokens"`
}

// Count each invocation here, not by walking reports where the same model
// result may be referenced repeatedly. Replaying a handoff incurs no call.
func (a *noticeAuditSummary) meter(query fleetQuery) fleetQuery {
	return func(ctx context.Context, m []chatMessage) (string, *cloudUsage, string) {
		reply, u, reason := query(ctx, m)
		if countToolRequest(reason) {
			r := toolRun{Tokens: a.Tokens}
			r.charge(u)
			a.ModelRequests++
			a.Tokens = r.Tokens
			a.UnknownUsage += r.UnknownUsage
		}
		return reply, u, reason
	}
}

func (a noticeAuditSummary) save(dir string, r fleetReport) error {
	n := r.Notification
	if dir == "" || n == nil || n.Status == "replayed" {
		return nil
	}
	switch n.Status {
	case "quiet", "failed", "sent", "daily_limit", "cooldown":
		a.Status = n.Status
	default:
		return errNoticeAudit
	}
	a.Escalated = n.Escalated
	a.Opened, a.Recovered, a.Suppressed = n.Opened, n.Recovered, n.Suppressed
	a.AdviceAvailable = r.noticeAdvice != nil || r.Proposal != nil && r.Proposal.Source == "model" && r.Proposal.Service != "" && r.Proposal.Fallback == ""
	for _, s := range r.Services {
		if d := r.checkFor(s.Service); d != nil {
			a.Checked++
			if d.Reason == "partial" {
				a.Partial++
			}
		}
	}
	return writeNoticeAudit(dir, r.End, r.Minutes, a)
}
