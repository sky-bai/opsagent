package app

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/sky-bai/opsagent/pkg/outcomes"
	bolt "go.etcd.io/bbolt"
)

// Bound stored incident size independently of the number of sampled routes.
const maxDiscoveryRCA = 8

type discoveryReport struct {
	Investigation  *investigation    `json:"investigation,omitempty"`
	CasebookStatus string            `json:"casebook_status,omitempty"`
	Dependencies   *dependencyWindow `json:"dependency_window,omitempty"`
	EventCoverage  *eventCoverage    `json:"event_coverage,omitempty"`

	RCAOmitted  int            `json:"rca_omitted,omitempty"`
	WatchCount  int            `json:"watch_count"`
	QueryStats  *queryStats    `json:"query_stats,omitempty"`
	Source      string         `json:"source"`
	State       string         `json:"state"`
	Start       time.Time      `json:"start"`
	End         time.Time      `json:"end"`
	MinRequests int            `json:"min_requests"`
	RouteCount  int            `json:"route_count"`
	AlertCount  int            `json:"alert_count"`
	Routes      []discoveryRow `json:"routes"`
	// A positive value freezes the comparison point while a relative alert
	// is open. A prolonged incident must not teach itself to be normal.
	Open       map[string]int `json:"open,omitempty"`
	Unresolved []string       `json:"unresolved,omitempty"`
}

func (m *monitor) discoveryRound(ctx context.Context, at time.Time) (incident, error) {
	m.evaluateMu.Lock()
	defer m.evaluateMu.Unlock()
	c := m.cfg
	end := at.UTC().Truncate(c.window)
	if c.vl.enabled {
		end = at.UTC().Add(-c.vl.delay).Truncate(c.window)
		if !c.vl.end.IsZero() {
			end = c.vl.end
		}
	}
	s := discoveryStore{investigate: c.aiInvestigate, rca: c.stream.rca, absolute: c.apiP95MS, rules: c.rules, db: m.journal.db, end: end, width: c.window, show: c.stream.showTemplates}
	d := &discoveryReport{Source: "cri", Start: end.Add(-c.window), End: end, MinRequests: c.rules.resolve("", c.stream.minRequests, c.apiP95MS).MinRequests, Routes: []discoveryRow{}}
	var last incident
	if prior := m.journal.snapshot().Incidents; len(prior) > 0 {
		last = prior[0]
	}
	var open map[string]int
	if last.Discovery != nil {
		open = last.Discovery.Open
	}
	if c.vl.enabled {
		d.Source = "victorialogs"
		d.QueryStats = &queryStats{}
		d.State = c.vl.read(ctx, &s, d.QueryStats)
	} else {
		v := m.consumeStream(ctx, &s, func(reader *bytes.Reader) error {
			return outcomes.ScanCRIRequestsWithBusiness(ctx, reader, c.service, c.criMessage, c.rules.business, s.visit)
		})
		d.State = v.State
		if v.HistoryGap || last.Discovery != nil && last.Discovery.State == "history_gap" {
			d.State = "history_gap"
		}
	}
	// VictoriaLogs windows are staged until classification. Persist safe
	// event summaries and baseline inputs together, never live trace keys.
	pending := c.vl.enabled && d.State == "ready" && len(s.delta) > 0
	if d.State == "ready" {
		if err := s.build(d, c.apiP95MS, open); err != nil {
			return incident{}, err
		}
	}
	if pending {
		if slot := s.delta[d.Start.Unix()]; slot != nil && c.vl.traceField != "" && d.State == "ready" {
			slot.Links = c.vl.correlate(ctx, s.traces, d)
			slot.Investigation = d.Investigation
			slot.Coverage = d.EventCoverage
			slot.Dependencies = d.Dependencies
		}
		if err := ctx.Err(); err != nil {
			return incident{}, err
		}
		if s.save(nil, nil) != nil {
			d = &discoveryReport{Source: d.Source, Start: d.Start, End: d.End, MinRequests: d.MinRequests, QueryStats: d.QueryStats, State: "unavailable", Routes: []discoveryRow{}}
		}
	}
	if d.State != "ready" {
		d.Open = open
		for id := range open {
			d.Unresolved = append(d.Unresolved, id)
		}
		slices.Sort(d.Unresolved)
	}
	if err := ctx.Err(); err != nil {
		return incident{}, err
	}
	e, err := m.discoveryTransition(ctx, at, d, last)
	if err != nil {
		return e, err
	}
	if c.stream.rca && c.book == nil {
		d.CasebookStatus = "disabled"
		trimCasebook(&e)
	}
	return e, m.journal.record(e)
}

func (s *discoveryStore) build(d *discoveryReport, absolute int, prior map[string]int) error {
	return s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(discoveryBucket))
		lookup := func(start int64) (*discoverySlot, error) {
			if slot := s.delta[start]; slot != nil {
				return slot, nil
			}
			return loadSlot(b, start)
		}
		current, err := lookup(d.Start.Unix())
		if err != nil {
			return err
		}
		if current == nil || !current.Capacity && len(current.Routes) == 0 {
			d.State = "empty"
			return nil
		}
		if current.Capacity {
			d.State = "capacity"
			return nil
		}
		history := func(step time.Duration) (map[string][]discoverySample, error) {
			out := make(map[string][]discoverySample)
			for i := 1; i <= discoveryDays; i++ {
				slot, err := lookup(d.Start.Add(-time.Duration(i) * step).Unix())
				if err != nil {
					return nil, err
				}
				if slot == nil || slot.Capacity {
					continue
				}
				for id, h := range slot.Routes {
					if current.Routes[id] != nil {
						out[id] = append(out[id], h.sample())
					}
				}
			}
			return out, nil
		}
		days, err := history(24 * time.Hour)
		if err != nil {
			return err
		}
		recent, err := history(s.width)
		if err != nil {
			return err
		}
		open := make(map[string]int)
		rows := make([]discoveryRow, 0, len(current.Routes))
		confirmed := make(map[string]bool)
		watches := 0
		for id, h := range current.Routes {
			sample := h.sample()
			policy := s.rules.resolve(id, d.MinRequests, absolute)
			row := classifyDiscovery(sample, days[id], recent[id], policy.MinRequests, policy.APIP95MS)
			if frozen := prior[id]; frozen > 0 && (row.BaselineMS == nil || *row.BaselineMS != frozen) {
				row = classifyAgainst(sample, policy.MinRequests, policy.APIP95MS, &frozen, "frozen", 0)
			}
			row.ID, row.Method, row.Template = id, h.Method, h.Template
			row.addEvidence(h, policy)
			old, wasOpen := prior[id]
			if row.Status == "watch" {
				watches++
			}
			if row.Status == "alert" {
				confirmed[id] = true
				open[id] = 0
				if slices.Contains(row.Reasons, "relative_p95") {
					open[id] = *row.BaselineMS
				} else if h.Requests < policy.MinRequests {
					open[id] = old
				}
			} else if wasOpen && (h.Requests < policy.MinRequests || row.Status == "unknown" || row.Status == "watch") {
				open[id] = old
			}
			rows = append(rows, row)
		}
		for id, old := range prior {
			if current.Routes[id] == nil {
				open[id] = old
			}
		}
		if len(open) > maxDiscovered {
			d.State = "capacity"
			return nil
		}
		slices.SortFunc(rows, func(a, b discoveryRow) int {
			if a.priority() != b.priority() {
				return cmp.Compare(a.priority(), b.priority())
			}
			if a.P95MS != b.P95MS {
				return cmp.Compare(b.P95MS, a.P95MS)
			}
			return cmp.Compare(a.ID, b.ID)
		})
		for id := range open {
			if !confirmed[id] {
				d.Unresolved = append(d.Unresolved, id)
			}
		}
		slices.Sort(d.Unresolved)
		d.WatchCount = watches
		d.Open, d.RouteCount, d.AlertCount = open, len(rows), len(open)-len(d.Unresolved)
		d.Routes = rows[:min(64, len(rows))]
		if s.rca {
			d.Investigation = current.Investigation
			d.EventCoverage = current.Coverage
			d.Dependencies = current.Dependencies
			// Current alerts and watches sort before all other rows. Include
			// only evidence from this closed window, never from the baseline.
			active := d.AlertCount + d.WatchCount
			d.RCAOmitted = active
			for i := 0; i < min(active, maxDiscoveryRCA); i++ {
				row := &d.Routes[i]
				row.RCA = diagnoseDiscovery(*row, current.Routes[row.ID].Samples)
				if row.RCA != nil {
					d.RCAOmitted--
					row.RCA.withEvents(current.Links[row.ID])
				}
			}
		}
		return nil
	})
}

func (m *monitor) discoveryTransition(ctx context.Context, at time.Time, d *discoveryReport, last incident) (incident, error) {
	e := incident{Service: m.cfg.service, Sources: m.cfg.sources, At: at, Discovery: d, Status: "ok", AIStatus: "disabled", NotifyStatus: "disabled", LastAlert: last.LastAlert, Signals: []string{}, Findings: []Finding{}}
	var prior map[string]int
	oldState := "ready"
	if last.Discovery != nil {
		prior = last.Discovery.Open
		oldState = last.Discovery.State
	}
	switch {
	case d.State == "history_gap":
		e.Status = "alert"
		e.Signals = []string{"日志历史可能不完整，请核实归档并使用新历史库"}
	case d.State != "ready" || len(d.Unresolved) > 0 && d.AlertCount == 0:
		e.Status = "incomplete"
	case d.AlertCount > 0:
		e.Status = "alert"
		e.Signals = []string{fmt.Sprintf("发现 %d 个异常接口", d.AlertCount)}
		for _, row := range d.Routes[:min(len(d.Routes), 3)] {
			if row.Status == "alert" {
				line := fmt.Sprintf("%s P95 %d ms，最大 %d ms，5xx %d/%d", row.ID, row.P95MS, row.MaxMS, row.Errors5xx, row.Requests)
				if row.BusinessFailures > 0 {
					line += fmt.Sprintf("，业务失败 %d 次", row.BusinessFailures)
				}
				e.Signals = append(e.Signals, line)
			}
		}
	case len(prior) > 0:
		e.Status = "recovered"
	case d.WatchCount > 0:
		e.Status = "watch"
	}
	if d.WatchCount > 0 {
		e.Signals = append(e.Signals, fmt.Sprintf("%d 个接口需要观察", d.WatchCount))
	}
	if d.State != "ready" {
		e.Missing = []string{d.Source}
	}
	if len(d.Unresolved) > 0 {
		e.Signals = append(e.Signals, fmt.Sprintf("%d 个接口仍待有效样本", len(d.Unresolved)))
	}
	e.OpenNotice = last.OpenNotice
	if m.cfg.notify.Channel != "" {
		e.NotifyStatus = "skipped"
	}
	// Ignore rank/latency fluctuations. Missing evidence preserves the same
	// set and cannot create either a recovery or another notification.
	changed := !maps.Equal(prior, d.Open)
	gap := d.State == "history_gap" && oldState != d.State
	active := e.Status == "alert"
	e.Pending = last.Pending && len(d.Open) > 0
	send := gap || active && d.State == "ready" && (changed || e.Pending)
	if send && !gap && e.LastAlert != nil && at.Before(e.LastAlert.Add(m.cfg.cooldown)) {
		send = false
		e.Pending = true
	}
	recovered := e.Status == "recovered"
	if changed || watchChanged(last.Discovery, d) || d.State != oldState || (e.Status == "incomplete") != (last.Status == "incomplete") || send {
		if err := e.markChanged(); err != nil {
			return e, err
		}
	}
	if send {
		e.Pending = false
	}
	if m.cfg.notify.Channel != "" && (send || recovered && last.OpenNotice == m.cfg.notify.Channel) {
		e.NotifyStatus = "sent"
		if err := m.send(ctx, m.cfg.notify, e.discoveryNotice()); err != nil {
			e.NotifyStatus = "failed"
		} else if active {
			e.OpenNotice = m.cfg.notify.Channel
		}
		if active {
			e.LastAlert = &at
		}
	}
	if recovered {
		e.OpenNotice = ""
	}
	m.cfg.recallCases(&e)
	// Deliver the local alert first. Ranking never gates notification,
	// alters the open set, or changes the cooldown or recovery state.
	if m.cfg.ai && m.cfg.stream.rca {
		e.AIAttempts = new(int)
		e.AIStatus, e.AIThinking = "skipped", m.cfg.thinking
		if send && active && d.State == "ready" {
			m.reviewDiscovery(ctx, &e, prior, last.Pending)
		}
		e.AIBudget = m.budget.snapshot(m.cfg.budget, m.cfg.outputLimit())
	}
	if m.cfg.incidentReport {
		e.Report = buildIncidentReport(&e)
	}
	if (m.cfg.ai || e.Report != nil) && d.CasebookStatus != "" {
		trimCasebook(&e) // Review metadata and budget usage also occupy journal space.
	}
	return e, ctx.Err()
}

// A watch-list change is journaled locally, but never arms a notification.
func watchChanged(a, b *discoveryReport) bool {
	ids := func(d *discoveryReport) []string {
		var out []string
		if d != nil {
			for _, row := range d.Routes {
				if row.Status == "watch" {
					out = append(out, row.ID)
				}
			}
		}
		slices.Sort(out)
		return out
	}
	return !slices.Equal(ids(a), ids(b))
}

// discoveryNotice projects the local transition before any model review.
// Signals are built in discoveryTransition from counts and anonymous IDs.
// Do not pass route templates, request samples or ranked findings to send.
func (e incident) discoveryNotice() string {
	return incident{
		At: e.At, Service: e.Service, Status: e.Status,
		Signals: e.Signals, Missing: e.Missing,
	}.message()
}
