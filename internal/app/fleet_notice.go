package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sky-bai/opsagent/pkg/notify"
)

type fleetNotice struct {
	Escalated  int               `json:"escalated,omitempty"`
	Checks     []*noticeDecision `json:"checks,omitempty"`
	Suppressed int               `json:"suppressed,omitempty"`
	Check      *noticeDecision   `json:"check,omitempty"`
	Status     string            `json:"status"`
	Opened     int               `json:"opened"`
	Recovered  int               `json:"recovered"`
	Preview    string            `json:"preview,omitempty"`
}

type fleetNoticeActive struct {
	Source string `json:"source"`
	Clean  int    `json:"clean"`
}

// Only confirmed openings are eligible for subsequent recovery notices.
type fleetNoticeState struct {
	Cases   map[string]string            `json:"cases,omitempty"`
	Last    time.Time                    `json:"reserved_at"`
	Used    int                          `json:"attempts"`
	Schema  int                          `json:"schema"`
	End     time.Time                    `json:"end"`
	Minutes int                          `json:"minutes"`
	Active  map[string]fleetNoticeActive `json:"active"`
}

const (
	fleetNoticeInterval = 30 * time.Minute
	fleetNoticeDaily    = 6
)

// Count delivery attempts by wall clock, never by timestamps in input files.
func noticeDay(t time.Time) string {
	return t.UTC().Add(8 * time.Hour).Format(time.DateOnly)
}

var errFleetNoticeState = errors.New("钉钉通知状态不可用，请检查专用文件、权限、窗口长度和锁")

func fleetNoticeSender(mode, path, review string, in fleetInputs) (func(context.Context, string) error, error) {
	if mode == "" && path == "" {
		return nil, nil
	}
	if in.collector != "" || in.followCollector != "" || review == "preview" {
		return nil, errors.New("钉钉通知不能与外部采集器或云端预览混用")
	}
	if mode == "preview" && path == "" && review == "off" {
		return nil, nil
	}
	if mode != "dingtalk" || path == "" || path == in.state {
		return nil, errors.New("离线预览请指定 --notify preview，正式投递需 --notify dingtalk 和独立 --notify-state")
	}
	cfg := notify.Config{Channel: mode, Webhook: os.Getenv("OPSAGENT_NOTIFY_WEBHOOK"), Secret: os.Getenv("OPSAGENT_NOTIFY_SECRET")}
	if cfg.Secret == "" {
		return nil, errors.New("钉钉群通知需要加签密钥")
	}
	if err := notify.Validate(cfg); err != nil {
		return nil, err
	}
	return func(ctx context.Context, text string) error { return notify.Send(ctx, cfg, text) }, nil
}

func readNoticeState(path string, minutes int) (fleetNoticeState, error) {
	empty := fleetNoticeState{Schema: 1, Minutes: minutes, Active: map[string]fleetNoticeActive{}}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return empty, nil
	}
	const limit = 128 << 10
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > limit {
		return empty, errFleetNoticeState
	}
	return readExport(path, func(r io.Reader) (fleetNoticeState, error) {
		var s fleetNoticeState
		raw, err := io.ReadAll(io.LimitReader(r, limit+1))
		if err != nil || len(raw) > limit || decodePolicy(raw, &s) != nil || s.Schema != 1 || s.End.IsZero() || s.Minutes != minutes || s.Active == nil || len(s.Active) > 256 {
			return empty, errFleetNoticeState
		}
		if s.Used < 0 || s.Used > fleetNoticeDaily || s.Last.IsZero() != (s.Used == 0) {
			return empty, errFleetNoticeState
		}
		if len(s.Cases) > 256 {
			return s, errFleetNoticeState
		}
		for key, status := range s.Cases {
			if !caseKeyPattern.MatchString(key) || !caseKeyPattern.MatchString(strings.TrimPrefix(status, "high-")) {
				return s, errFleetNoticeState
			}
		}
		for name, v := range s.Active {
			if !servicePattern.MatchString(name) || !servicePattern.MatchString(v.Source) || v.Clean < 0 || v.Clean >= 3 {
				return empty, errFleetNoticeState
			}
		}
		return s, nil
	})
}

func writeNoticeState(path string, s fleetNoticeState) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".fleet-notice-*")
	if err != nil {
		return errFleetNoticeState
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(s)
	if err == nil {
		err = f.Sync()
	}
	if f.Close() != nil || err != nil || os.Rename(f.Name(), path) != nil {
		return errFleetNoticeState
	}
	return nil
}

// Render from local tables only. A model may select a check but cannot
// supply a message, set the priority or change which services are notified.
func (r fleetReport) noticeGrade(name string) (string, bool) {
	if r.Incident == nil {
		return "", false
	}
	for _, g := range r.Incident.Grades {
		if g.Service != name {
			continue
		}
		for _, rule := range incidentReasons {
			if g.Level == rule.level && g.Reason == rule.reason {
				label := map[string]string{"urgent": "紧急", "review": "待核查", "info": "信息"}[rule.level]
				if label != "" {
					return " · " + label + "\n" + rule.summary, rule.level == "urgent"
				}
			}
		}
	}
	return "", false
}

func (r fleetReport) noticeHint(name string, checked bool) string {
	p := r.noticeAdvice
	if p == nil {
		p = r.Proposal
	}
	if p == nil || p.Service != name {
		return ""
	}
	label := "待验证"
	if p.Source == "model" && p.Fallback == "" {
		label = "模型建议（待验证）"
	} else if checked || p.Source != "rules" {
		return ""
	}
	for _, o := range proposalOptions(p.Signal) {
		if p.Hypothesis == o.Hypothesis && p.Check == o.Check && p.Refute == o.Refute {
			return "\n" + name + " " + label + " · " + o.note
		}
	}
	return ""
}

// Construct the outbound text from counters, approved aliases and local templates.
// Do not forward the full report, source names, model replies or diagnostic errors.
func (r fleetReport) noticePlan(prev fleetNoticeState) (fleetNoticeState, fleetNotice, string, error) {
	result := fleetNotice{Status: "quiet"}
	next := fleetNoticeState{Cases: prev.Cases, Schema: 1, End: r.End, Minutes: r.Minutes, Active: map[string]fleetNoticeActive{}, Last: prev.Last, Used: prev.Used}
	for name, a := range prev.Active {
		next.Active[name] = fleetNoticeActive{Source: a.Source}
	}
	adjacent := r.End.Sub(prev.End) == time.Duration(r.Minutes)*time.Minute
	var lines, urgent []string
	for i, t := range analyzeFleetTrends(r) {
		name := t.Service
		source := r.Services[i].Source
		a, active := prev.Active[name]
		if active && a.Source != source {
			return next, result, "", errFleetNoticeState
		}
		if !active {
			if t.Latest < 20 && t.Kind != "spike" && t.Kind != "sustained" {
				continue
			}
			d := r.checkFor(name)
			if d != nil && d.Reason == "isolated_cancellations" {
				result.Suppressed++
				continue
			}
			next.Active[name] = fleetNoticeActive{Source: source}
			result.Opened++
			grade, high := r.noticeGrade(name)
			line := fmt.Sprintf("告警 %s · %d 行错误 / %d 行日志", name, t.Latest, t.Current.Lines) + grade
			if d != nil {
				line += "\n" + d.Summary
			}
			// Keep the hint in the same bounded block as its opening. A
			// truncated service must not leave behind an orphan suggestion.
			line += r.noticeHint(name, d != nil)
			if high {
				urgent = append(urgent, line)
			} else {
				lines = append(lines, line)
			}
			continue
		}
		c := t.Current
		if c == nil || c.Lines < 20 || c.Labeled != c.Lines || c.Errors != 0 || (t.Previous != nil && c.Lines <= t.Previous.Lines/5) {
			continue
		}
		if !adjacent || t.Previous == nil || t.Previous.Errors > 0 || t.Previous.Lines < 20 || t.Previous.Labeled != t.Previous.Lines {
			a.Clean = 0
		}
		a.Clean++
		if a.Clean < 3 {
			next.Active[name] = a
			continue
		}
		delete(next.Active, name)
		result.Recovered++
		lines = append(lines, "恢复 "+name+" · 连续 3 窗未见错误行")
	}
	if len(next.Active) > 256 {
		return next, result, "", errFleetNoticeState
	}
	lines = append(urgent, lines...)
	if len(lines) == 0 {
		return next, result, "", nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "OpsAgent · 新告警 %d · 恢复 %d\n%s UTC · 最近 %d 分钟\n", result.Opened, result.Recovered, r.End.UTC().Format("2006-01-02 15:04"), r.Minutes)
	for i, line := range lines {
		if b.Len()+len(line) > 1500 {
			fmt.Fprintf(&b, "另有 %d 项，详见本地报告。\n", len(lines)-i)
			break
		}
		b.WriteString(line + "\n")
	}
	b.WriteString("请按请求核对业务结果，错误行数不代表失败请求数。")
	return next, result, b.String(), nil
}

func (r fleetReport) deliverNotice(ctx context.Context, path string, send func(context.Context, string) error) (fleetNotice, error) {
	return r.deliverNoticeAt(ctx, path, send, time.Now().UTC())
}

func (r fleetReport) deliverNoticeAt(ctx context.Context, path string, send func(context.Context, string) error, now time.Time) (fleetNotice, error) {
	if err := ctx.Err(); err != nil {
		return fleetNotice{}, err
	}
	if send == nil {
		_, n, text, err := r.noticePlan(fleetNoticeState{})
		n.Status, n.Preview = "preview", text
		return n, err
	}
	lock := path + ".lock"
	if path == "" || os.Mkdir(lock, 0700) != nil {
		return fleetNotice{}, errFleetNoticeState
	}
	defer os.Remove(lock)
	prev, err := readNoticeState(path, r.Minutes)
	if err != nil {
		return fleetNotice{}, err
	}
	if !r.End.After(prev.End) {
		return fleetNotice{Status: "replayed"}, nil
	}
	next, n, text, err := r.noticePlan(prev)
	if err != nil {
		return n, err
	}
	if text == "" {
		return n, writeNoticeState(path, next)
	}
	// Carry forward confirmed incidents only. A throttled opening must still
	// qualify on a later window. Keep two clean windows for pending recoveries
	// so a new error, bad coverage or a time gap can invalidate the recovery.
	prev.End = r.End
	for name, a := range prev.Active {
		if updated, ok := next.Active[name]; ok {
			prev.Active[name] = updated
		} else {
			a.Clean = 2
			prev.Active[name] = a
		}
	}
	return commitNotice(ctx, path, send, now, prev, next, n, text)
}

// Preview uses the same gate against a disposable copy of state. Only the
// live path below reserves against wall time and consumes failed attempts.
func noticeLimit(prev *fleetNoticeState, now time.Time) string {
	if !prev.Last.IsZero() && now.Sub(prev.Last) < fleetNoticeInterval {
		return "cooldown"
	}
	if noticeDay(prev.Last) != noticeDay(now) {
		prev.Used = 0
	}
	if prev.Used >= fleetNoticeDaily {
		return "daily_limit"
	}
	return ""
}

func commitNotice(ctx context.Context, path string, send func(context.Context, string) error, now time.Time, prev, next fleetNoticeState, n fleetNotice, text string) (fleetNotice, error) {
	if text == "" {
		return n, writeNoticeState(path, next)
	}
	if limit := noticeLimit(&prev, now); limit != "" {
		n.Status = limit
		return n, writeNoticeState(path, prev)
	}
	// Reserve before I/O. A timeout may mean the group already got the message.
	prev.Used++
	prev.Last = now.UTC()
	next.Last, next.Used = prev.Last, prev.Used
	if err := writeNoticeState(path, prev); err != nil {
		return n, err
	}
	if err := send(ctx, text); err != nil {
		n.Status = "failed"
		return n, errors.New("钉钉未确认投递，同一窗口不重发，请检查机器人及群权限")
	}
	n.Status = "sent"
	return n, writeNoticeState(path, next)
}
