package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"slices"
	"sync"
	"time"
)

type skillResult struct {
	Name   string   `json:"name"`
	Status string   `json:"status"`
	Refs   []string `json:"refs"`
	Limit  string   `json:"limit"`
}

// Only observations from a single service and window enter the skill. It has
// no snapshot, reader or authority to create a ticket.
func verifyFallback(h History) skillResult {
	r := skillResult{Name: "verify_cache_fallback", Status: "not_applicable",
		Refs: []string{}, Limit: "同窗指标仅支持进一步核实，不能证明回源导致慢请求。"}
	for _, name := range []string{"logs", "redis", "origin"} {
		o := h.get(name)
		if o.Tool == "" {
			r.Status = "unread"
			return r
		}
		r.Refs = append(r.Refs, name)
		if o.Missing {
			r.Status = "missing"
			return r
		}
		switch name {
		case "logs":
			count, ok := o.Values["redis_timeouts"]
			if !ok || count < 0 {
				r.Status = "missing"
				return r
			}
			if count == 0 {
				return r
			}
		case "redis":
			hit, ok := o.Values["hit_rate_pct"]
			if !ok || hit < 0 || hit > 100 {
				r.Status = "missing"
				return r
			}
			if !slices.Contains((redisTool{}).Execute(o.Values), "Redis 缓存命中率低") {
				return r
			}
		case "origin":
			prev, ok1 := o.Values["previous_fallback_queries"]
			cur, ok2 := o.Values["fallback_queries"]
			if !ok1 || !ok2 || prev < 0 || cur < 0 {
				r.Status = "missing"
				return r
			}
			if cur <= prev {
				return r
			}
		}
	}
	r.Status = "supported"
	return r
}

type ticketProposal struct {
	ID        string    `json:"id"`
	Action    string    `json:"action"`
	Service   string    `json:"service"`
	Window    string    `json:"window"`
	ExpiresAt time.Time `json:"expires_at"`
}

// One in-memory gate per proposal. No external ticket system or durable store.
type approvalGate struct {
	mu       sync.Mutex
	proposal ticketProposal
	state    string
	tickets  int
}

func (g *approvalGate) decide(p ticketProposal, decision string, at time.Time) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case p != g.proposal || p.ID == "" || p.Action != "simulate_verification_ticket":
		return "mismatch"
	case g.state != "pending":
		return "duplicate"
	case !at.Before(g.proposal.ExpiresAt):
		g.state = "expired"
	case decision == "reject":
		g.state = "rejected"
	case decision == "approve":
		g.state = "approved"
		g.tickets++
	default:
		return "invalid_decision"
	}
	return g.state
}

type skillRun struct {
	Case     string          `json:"case"`
	Budget   int             `json:"read_budget"`
	Evidence History         `json:"evidence"`
	Skill    skillResult     `json:"skill"`
	Proposal *ticketProposal `json:"proposal,omitempty"`
	Decision string          `json:"decision"`
	State    string          `json:"approval_state"`
	Events   []string        `json:"events,omitempty"`
	Tickets  int             `json:"simulated_tickets"`
}

func skillCLI(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("skill", flag.ContinueOnError)
	fs.SetOutput(out)
	name := fs.String("case", "cache", "虚构场景 cache、control、normal-hit、missing")
	budget := fs.Int("budget", 5, "离线读取上限 1 到 7")
	decision := fs.String("decision", "pending", "模拟审批 pending、approve、reject、expired、repeat，仅输出 JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *budget < 1 || *budget > 7 ||
		!slices.Contains([]string{"pending", "approve", "reject", "expired", "repeat"}, *decision) {
		return errors.New("请使用 skill -h 查看参数")
	}
	s, read, err := builtins.planFixture(*name)
	if err != nil {
		return err
	}
	run := planRun{Mode: "offline", Budget: *budget}
	if err := run.execute(ctx, s, read, "", nil); err != nil {
		return err
	}
	h := run.Report.Evidence
	r := skillRun{Case: *name, Budget: *budget, Evidence: h, Skill: verifyFallback(h), Decision: *decision, State: "no_proposal"}
	if r.Skill.Status == "supported" {
		// Anchor the simulated clock at the end of this fictional window.
		now := s.Start.UTC().Add(time.Duration(s.Minutes) * time.Minute)
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return err
		}
		p := ticketProposal{ID: hex.EncodeToString(id[:]), Action: "simulate_verification_ticket",
			Service: s.Service, Window: run.Report.Window, ExpiresAt: now.Add(5 * time.Minute)}
		g := approvalGate{proposal: p, state: "pending"}
		switch *decision {
		case "expired":
			r.Events = []string{g.decide(p, "approve", p.ExpiresAt)}
		case "repeat":
			r.Events = []string{g.decide(p, "approve", now), g.decide(p, "approve", now)}
		case "approve", "reject":
			r.Events = []string{g.decide(p, *decision, now)}
		}
		r.Proposal, r.State, r.Tickets = &p, g.state, g.tickets
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}
