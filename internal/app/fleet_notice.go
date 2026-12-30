package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sky-bai/opsagent/pkg/notify"
)

type fleetNotice struct {
	urgent     bool              // local decision only, never supplied by a model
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
	Urgent bool   `json:"urgent,omitempty"`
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
				if rule.reason == "unverified_errors" {
					// The same evidence gap applies to every unverified service.
					return label, false
				}
				if label != "" {
					return label + "\n" + rule.summary, rule.level == "urgent"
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
	label := "核查建议（待验证）"
	if p.Source == "model" && p.Fallback == "" {
		label = "模型建议（待验证）"
	} else if checked || p.Source != "rules" {
		return ""
	}
	for _, o := range proposalOptions(p.Signal) {
		if p.Hypothesis == o.Hypothesis && p.Check == o.Check && p.Refute == o.Refute {
			if p.Source == "rules" && p.Hypothesis == "repeated_logging" {
				return "\n建议（待验证） · 按请求去重，确认错误是否来自重复打印。"
			}
			return "\n" + name + " " + label + " · " + o.note
		}
	}
	return ""
}

// Only non-zero counts are useful on a phone. Include both dates when the
// evaluated interval crosses midnight in the delivery budget's time zone.
func noticeHeader(end time.Time, minutes, opened, escalated, recovered int) string {
	to := end.UTC().Add(8 * time.Hour)
	from := to.Add(-time.Duration(minutes) * time.Minute)
	layout := "15:04"
	if from.Day() != to.Day() {
		layout = "2006-01-02 15:04"
	}
	var b strings.Builder
	b.WriteString("OpsAgent")
	for _, v := range []struct {
		label string
		count int
	}{{"新告警", opened}, {"恶化", escalated}, {"恢复", recovered}} {
		if v.count > 0 {
			fmt.Fprintf(&b, " · %s %d", v.label, v.count)
		}
	}
	fmt.Fprintf(&b, "\n北京时间 %s–%s", from.Format("2006-01-02 15:04"), to.Format(layout))
	return b.String()
}

const unverifiedNotice = "\n影响 · 未确认失败请求数。\n建议 · 按请求去重，核对业务返回码和下游响应。"

// Group only plain, unverified openings. A service with distinct evidence,
// a local finding or a model hint keeps its own block.
func (r fleetReport) opening(t fleetTrend, d *noticeDecision, burst string) (text string, urgent, shared bool) {
	if burst != "" {
		title := "请求耗时突增"
		if v := r.Burst.Routes; v != nil {
			switch v.Scope {
			case "all_observed":
				title = "活跃接口全部变慢"
			case "multiple":
				title = "多个接口变慢"
			case "single":
				title = "发现 1 个慢接口"
			}
		}
		return "【紧急】告警 " + t.Service + " · " + title + "\n" + burst, true, false
	}
	grade, high := r.noticeGrade(t.Service)
	label, advice, _ := strings.Cut(grade, "\n")
	if label == "" {
		label = "待核查"
	}
	signal := fmt.Sprintf("记录到 %d 行错误", t.Latest)
	switch t.Kind {
	case "spike":
		signal = fmt.Sprintf("错误日志突增（上窗 %d 行，本窗 %d 行）", t.Previous.Errors, t.Latest)
	case "sustained":
		signal = fmt.Sprintf("错误占比连续 %d 窗偏高，本窗 %d 行错误", t.HighWindows, t.Latest)
	}
	line := fmt.Sprintf("【%s】告警 %s · %s", label, t.Service, signal)
	hint := r.noticeHint(t.Service, d != nil)
	if label == "待核查" && d == nil && advice == "" && hint == "" {
		return line, false, true
	}
	switch {
	case d != nil:
		summary, _, _ := strings.Cut(d.Summary, "\n线索 · ")
		line += "\n影响 · " + summary
	case !high && label == "待核查":
		line += "\n影响 · 未确认失败请求数。"
	}
	if hint != "" && !high {
		// Keep one check per service instead of repeating generic advice.
		return line + hint, high, false
	}
	switch {
	case d != nil && d.Reason == "business_nonzero" && !high:
		advice = "核对非零业务码的含义，检查取消来源。"
	case advice == "":
		advice = "按请求去重，核对业务返回码和下游响应。"
	}
	return line + "\n建议 · " + advice + hint, high, false
}

// Construct the outbound text from counters, approved aliases and local templates.
// Do not forward the full report, source names, model replies or diagnostic errors.
func (r fleetReport) noticePlan(prev fleetNoticeState) (fleetNoticeState, fleetNotice, string, error) {
	result := fleetNotice{Status: "quiet"}
	next := fleetNoticeState{Cases: prev.Cases, Schema: 1, End: r.End, Minutes: r.Minutes, Active: map[string]fleetNoticeActive{}, Last: prev.Last, Used: prev.Used}
	for name, a := range prev.Active {
		next.Active[name] = fleetNoticeActive{Source: a.Source, Urgent: a.Urgent}
	}
	adjacent := r.End.Sub(prev.End) == time.Duration(r.Minutes)*time.Minute
	type block struct{ name, text string }
	var lines, urgent, bursts, shared []block
	sharedAt := 0
	for i, t := range analyzeFleetTrends(r) {
		name := t.Service
		source := r.Services[i].Source
		a, active := prev.Active[name]
		if active && a.Source != source {
			return next, result, "", errFleetNoticeState
		}
		burst := r.burstNotice(name)
		if !active || (burst != "" && !a.Urgent) {
			if burst == "" && t.Latest < 20 && t.Kind != "spike" && t.Kind != "sustained" {
				continue
			}
			d := r.checkFor(name)
			if burst == "" && d != nil && d.Reason == "isolated_cancellations" {
				result.Suppressed++
				continue
			}
			line, high, common := r.opening(t, d, burst)
			next.Active[name] = fleetNoticeActive{Source: source, Urgent: high}
			if active {
				result.Escalated++
			} else {
				result.Opened++
			}
			item := block{name, line}
			switch {
			case burst != "":
				bursts = append(bursts, item)
			case high:
				urgent = append(urgent, item)
			case common:
				if len(shared) == 0 {
					sharedAt = len(lines)
				}

				shared = append(shared, item)
			default:
				lines = append(lines, item)
			}
			continue
		}
		c := t.Current
		if burst != "" || c == nil || c.Lines < 20 || c.Labeled != c.Lines || c.Errors != 0 || (t.Previous != nil && c.Lines <= t.Previous.Lines/5) {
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
		lines = append(lines, block{name, fmt.Sprintf("恢复 %s · 连续 %d 分钟未见错误日志", name, 3*r.Minutes)})
	}
	sharedAdvice := unverifiedNotice
	if len(bursts) > 0 {
		sharedAdvice = ""
		counts := map[string]int{}
		for _, service := range r.Services {
			counts[service.Service] = service.latestErrors()
		}
		for i := range shared {
			shared[i].text = fmt.Sprintf("%s %d 行", shared[i].name, counts[shared[i].name])
		}
	}
	urgent = append(bursts, urgent...)
	result.urgent = len(urgent) > 0
	// Preserve the first occurrence, so a model hint cannot promote a
	// low-priority service ahead of earlier openings.
	lines = append(urgent, slices.Insert(lines, sharedAt, shared...)...)
	sharedAt += len(urgent)
	sharedEnd := sharedAt + len(shared)
	if len(lines) == 0 {
		return next, result, "", nil
	}
	var b strings.Builder
	b.WriteString(noticeHeader(r.End, r.Minutes, result.Opened, result.Escalated, result.Recovered))
	for i, line := range lines {
		separator, reserve := "\n\n", 0
		if i >= sharedAt && i < sharedEnd {
			reserve = len(sharedAdvice)
			if len(bursts) > 0 {
				separator = "\n\n同期错误日志 · "
				if i > sharedAt {
					separator = "，"
				}
			} else if i > sharedAt {
				separator = "\n"
			}
		}
		if b.Len()+len(line.text)+len(separator)+reserve > 1500 {
			// Keep the batch totals visible, but never treat a hidden opening,
			// escalation or recovery as a confirmed delivery.
			for _, hidden := range lines[i:] {
				old, ok := prev.Active[hidden.name]
				if !ok {
					delete(next.Active, hidden.name)
					continue
				}
				if _, pending := next.Active[hidden.name]; pending {
					old.Clean = 0
				} else {
					old.Clean = 2
				}
				next.Active[hidden.name] = old
			}
			if i > sharedAt && i < sharedEnd {
				b.WriteString(sharedAdvice)
			}
			fmt.Fprintf(&b, "\n\n另有 %d 项，详见本地报告。", len(lines)-i)
			break
		}
		b.WriteString(separator + line.text)
		if i == sharedEnd-1 && i >= sharedAt {
			b.WriteString(sharedAdvice)
		}
	}
	if len(next.Active) > 256 {
		return next, result, "", errFleetNoticeState
	}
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
			// An escalation only becomes confirmed after successful delivery.
			updated.Urgent = a.Urgent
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
func noticeLimit(prev *fleetNoticeState, now time.Time, urgent bool) string {
	if !prev.Last.IsZero() && now.Sub(prev.Last) < fleetNoticeInterval {
		return "cooldown"
	}
	if noticeDay(prev.Last) != noticeDay(now) {
		prev.Used = 0
	}
	// The last attempt belongs to a locally verified urgent batch.
	// Old state already at six remains exhausted, including for emergencies.
	if prev.Used >= fleetNoticeDaily || (!urgent && prev.Used >= fleetNoticeDaily-1) {
		return "daily_limit"
	}
	return ""
}

func commitNotice(ctx context.Context, path string, send func(context.Context, string) error, now time.Time, prev, next fleetNoticeState, n fleetNotice, text string) (fleetNotice, error) {
	if text == "" {
		return n, writeNoticeState(path, next)
	}
	if limit := noticeLimit(&prev, now, n.urgent); limit != "" {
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
