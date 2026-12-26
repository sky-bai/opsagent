package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sky-bai/opsagent/pkg/notify"
)

type monitor struct {
	cfg        monitorConfig
	reg        *Registry
	journal    *journal
	evaluateMu sync.Mutex
	budget     monitorBudget
	transport  http.RoundTripper
	send       func(context.Context, notify.Config, string) error
}

type incident struct {
	AIThinking   string              `json:"ai_thinking,omitempty"`
	ID           string              `json:"id"`
	Service      string              `json:"service"`
	At           time.Time           `json:"at"`
	Status       string              `json:"status"`
	Changed      bool                `json:"changed"`
	Sources      []string            `json:"sources"`
	Missing      []string            `json:"missing,omitempty"`
	Signals      []string            `json:"signals"`
	Findings     []Finding           `json:"findings"`
	Samples      []sourceSample      `json:"samples"`
	AI           *Finding            `json:"ai,omitempty"`
	Alternative  *Finding            `json:"alternative,omitempty"`
	AIStatus     string              `json:"ai_status"`
	AIProvider   string              `json:"ai_provider,omitempty"`
	AIModel      string              `json:"ai_model,omitempty"`
	AIReason     string              `json:"ai_reason,omitempty"`
	AIBudget     *monitorBudgetStats `json:"ai_budget,omitempty"`
	Usage        *cloudUsage         `json:"usage,omitempty"`
	NotifyStatus string              `json:"notify_status"`
	LastAlert    *time.Time          `json:"last_alert_action,omitempty"`
	Pending      bool                `json:"pending,omitempty"`
	OpenNotice   string              `json:"open_notice,omitempty"`
}

func (m *monitor) observations(samples []sourceSample) (History, error) {
	h := History{}
	for _, s := range samples {
		if s.Source == "cri" {
			h = append(h, Observation{Tool: "cri", Values: s.Metrics, Signals: criSignals(s.Metrics, m.cfg.apiP95MS)})
			continue
		}
		if s.Source == "outcomes" {
			v := s.Metrics
			h = append(h, Observation{Tool: "outcomes", Values: v, Signals: outcomeSignals(v["failure"], v["http_200_failures"], v["errors_5xx"], v["matched"])})
			continue
		}
		if s.Source == "aliyun" {
			o := Observation{Tool: "aliyun", Values: s.Metrics}
			if s.Metrics["cpu_pct"] >= 90 {
				o.Signals = []string{"ECS CPU 使用率高"}
			}
			h = append(h, o)
			continue
		}
		name := s.Source
		if name == "rabbitmq" {
			name = "mq"
		}
		snap := Snapshot{registry: m.reg, Signals: map[string]map[string]int{name: s.Metrics}}
		o, err := snap.read(name)
		if err != nil {
			return nil, err
		}
		h = append(h, o)
	}
	return h, nil
}

func (m *monitor) summarize(at time.Time, samples []sourceSample, missing []string) (incident, error) {
	e := incident{At: at, Service: m.cfg.service, Sources: m.cfg.sources, Samples: samples, Missing: missing, Signals: []string{}, Findings: []Finding{}, Status: "ok", AIStatus: "disabled", NotifyStatus: "disabled"}
	h, err := m.observations(samples)
	if err != nil {
		return e, err
	}
	for _, o := range h {
		e.Signals = append(e.Signals, o.Signals...)
		if (o.Tool == "outcomes" || o.Tool == "cri") && o.Values["decidable"] == 0 {
			e.Missing = append(e.Missing, o.Tool)
		}
	}
	// Keep the times of each source independent. The existing report builder
	// produces candidate checks; its synthetic single-window header is unused.
	r := report(Snapshot{registry: m.reg}, h)
	e.Findings = append(e.Findings, r.Findings...)
	for i, f := range e.Findings {
		if slices.Contains(f.Sources, "mq") {
			e.Findings[i].Sources = []string{"rabbitmq"}
			e.Findings[i].Verify = "核对手动确认、消费者处理时长、重投和消息过期。"
		}
	}
	add := func(source, lead, check string) {
		e.Findings = append(e.Findings, Finding{Hypothesis: lead, Verify: check, Sources: []string{source}})
	}
	if o := h.get("cri"); len(o.Signals) > 0 {
		add("cri", strings.Join(o.Signals, "、"), "按请求方法与路由模板核对慢请求、HTTP 状态和业务结果，检查结果码映射。")
	}
	if len(h.get("aliyun").Signals) > 0 {
		add("aliyun", "ECS 实例 CPU 使用率高", "核对同一实例的进程占用和请求峰值，确认是否与受影响请求重合。")
	}
	if len(h.get("api").Signals) > 0 && !h.apiAtLimit() {
		add("api", strings.Join(h.get("api").Signals, "、"), "按路由对比慢请求与失败请求，拆分网关、应用和依赖耗时。")
	}
	if h.has("mq", "生产快于消费") && !h.has("mq", "积压增长") {
		add("rabbitmq", "发布速率高于确认速率，积压尚未增长", "核实队列过期、其他移除方式和统计刷新间隔。")
	}
	switch {
	case len(e.Signals) > 0:
		e.Status = "alert"
	case len(e.Missing) > 0:
		e.Status = "incomplete"
	}
	return e, nil
}

// Only transitions enter the journal. An unavailable source can never clear
// an alert. Persist cooldown state across restarts when a history file is used.
func (m *monitor) evaluate(ctx context.Context, at time.Time, samples []sourceSample, missing []string) (incident, error) {
	// Serialize transition detection through persistence, including concurrent
	// submissions of the same signal before the first response is available.
	m.evaluateMu.Lock()
	defer m.evaluateMu.Unlock()
	if err := ctx.Err(); err != nil {
		return incident{}, err
	}
	e, err := m.summarize(at, samples, missing)
	if err != nil {
		return e, err
	}
	prior := m.journal.snapshot().Incidents
	var last incident
	if len(prior) > 0 {
		last = prior[0]
	}
	if e.Status == "ok" && (last.Status == "alert" || last.Status == "incomplete") {
		e.Status = "recovered"
	}
	e.Changed = e.Status != "ok" && (e.Status != last.Status || !slices.Equal(e.Signals, last.Signals) || !slices.Equal(e.Missing, last.Missing))
	e.LastAlert = last.LastAlert
	if m.cfg.ai {
		e.AIStatus = "skipped"
		p, _ := m.cfg.rankProvider()
		e.AIThinking = m.cfg.thinking
		e.AIProvider, e.AIModel = p.command, p.model
	}
	if m.cfg.notify.Channel != "" {
		e.NotifyStatus = "skipped"
	}
	active := e.Status == "alert" || e.Status == "incomplete"
	cooled := e.LastAlert == nil || !at.Before(e.LastAlert.Add(m.cfg.cooldown))
	if active {
		e.OpenNotice = last.OpenNotice
	}
	if active && last.Pending && cooled {
		e.Changed = true
	}
	if e.Changed {
		var id [12]byte
		if _, err := rand.Read(id[:]); err != nil {
			return e, err
		}
		e.ID = hex.EncodeToString(id[:])
		if active && !cooled {
			e.Pending = true
		} else {
			if e.Status == "alert" && m.cfg.ai {
				m.rank(ctx, &e)
			}
			// A short recurrence suppressed by cooldown must not generate
			// an orphan recovery message in a group that never saw it.
			if m.cfg.notify.Channel != "" && ctx.Err() == nil && (active || last.OpenNotice == m.cfg.notify.Channel) {
				e.NotifyStatus = "sent"
				if err := m.send(ctx, m.cfg.notify, e.message()); err != nil {
					e.NotifyStatus = "failed"
				} else if active {
					e.OpenNotice = m.cfg.notify.Channel
				}
			}
			if active && (e.AIStatus == "selected" || e.AIStatus == "fallback" || e.NotifyStatus == "sent" || e.NotifyStatus == "failed") {
				e.LastAlert = &at
			}
		}
	}
	if m.cfg.ai {
		e.AIBudget = m.budget.snapshot(m.cfg.budget, m.cfg.outputLimit())
	}
	if ctx.Err() != nil {
		return e, ctx.Err()
	}
	return e, m.journal.record(e)
}

func (e incident) message() string {
	label := map[string]string{"alert": "异常", "incomplete": "采集不完整", "recovered": "采集完整，当前指标已恢复"}[e.Status]
	text := fmt.Sprintf("OpsAgent · %s · %s\n%s UTC", e.Service, label, e.At.UTC().Format("2006-01-02 15:04:05"))
	if len(e.Signals) > 0 {
		text += "\n" + strings.Join(e.Signals, "、")
	}
	if len(e.Missing) > 0 {
		text += "\n待补数据 " + strings.Join(e.Missing, ", ")
	}
	if len(e.Findings) > 0 {
		lead := e.Findings[0]
		if e.AI != nil {
			lead = *e.AI
		}
		text += "\n优先核实 " + lead.Hypothesis + "\n" + lead.Verify
	}
	return text
}
