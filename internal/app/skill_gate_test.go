package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSkillCLI(t *testing.T) {
	for _, tc := range []struct {
		args, status, state, events string
		tickets                     int
	}{
		{"", "supported", "pending", "", 0},
		{"-decision approve", "supported", "approved", "approved", 1},
		{"-decision repeat", "supported", "approved", "approved duplicate", 1},
		{"-decision reject", "supported", "rejected", "rejected", 0},
		{"-decision expired", "supported", "expired", "expired", 0},
		{"-case missing -decision approve", "missing", "no_proposal", "", 0},
		{"-case normal-hit -decision approve", "not_applicable", "no_proposal", "", 0},
		{"-case control -decision approve", "not_applicable", "no_proposal", "", 0},
		{"-budget 1", "unread", "no_proposal", "", 0},
		{"-budget 4 -decision repeat", "unread", "no_proposal", "", 0},
		{"-budget 7", "supported", "pending", "", 0},
	} {
		var out bytes.Buffer
		if err := skillCLI(context.Background(), strings.Fields(tc.args), &out); err != nil {
			t.Fatal(tc.args, err)
		}
		var r skillRun
		if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Skill.Status != tc.status ||
			r.State != tc.state || r.Tickets != tc.tickets || strings.Join(r.Events, " ") != tc.events ||
			len(r.Evidence) > r.Budget || (r.Proposal != nil) != (tc.status == "supported") {
			t.Fatal(tc.args, out.String())
		}
		for _, ref := range r.Skill.Refs {
			if r.Evidence.get(ref).Tool != ref {
				t.Fatal(tc.args, "unread reference", ref)
			}
		}
		if r.Proposal != nil && (r.Proposal.ID == "" || !slices.Equal(r.Skill.Refs, []string{"logs", "redis", "origin"})) {
			t.Fatal(tc.args, r)
		}
	}
	for _, args := range []string{"-case live", "-budget 0", "-budget 8", "-decision run", "extra"} {
		if skillCLI(context.Background(), strings.Fields(args), &bytes.Buffer{}) == nil {
			t.Fatal(args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := skillCLI(ctx, []string{"-decision", "approve"}, &bytes.Buffer{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestSkillMissingAndZero(t *testing.T) {
	h := History{
		{Tool: "logs", Values: map[string]int{"redis_timeouts": 1}},
		{Tool: "redis", Values: map[string]int{}},
		{Tool: "origin", Values: map[string]int{"fallback_queries": 1}},
	}
	if r := verifyFallback(h); r.Status != "missing" || len(r.Refs) != 2 {
		t.Fatal(r)
	}
	h[1].Values["hit_rate_pct"] = 0
	if r := verifyFallback(h); r.Status != "missing" || len(r.Refs) != 3 {
		t.Fatal(r)
	}
	h[2].Values["previous_fallback_queries"] = 0
	if r := verifyFallback(h); r.Status != "supported" {
		t.Fatal(r)
	}
	h[2].Values["previous_fallback_queries"] = 1
	if r := verifyFallback(h); r.Status != "not_applicable" {
		t.Fatal(r)
	}
}

func TestSkillApprovalGate(t *testing.T) {
	end := time.Unix(500, 0).UTC()
	before := end.Add(-time.Nanosecond)
	p := ticketProposal{ID: "1", Action: "simulate_verification_ticket", Service: "orders", Window: "A", ExpiresAt: end}
	for _, tc := range []struct {
		when           time.Time
		decision, want string
		tickets        int
	}{
		{before, "approve", "approved", 1},
		{before, "reject", "rejected", 0},
		{end, "approve", "expired", 0},
		{end.Add(time.Second), "approve", "expired", 0},
	} {
		g := approvalGate{proposal: p, state: "pending"}
		if g.decide(p, tc.decision, tc.when) != tc.want || g.decide(p, "approve", before) != "duplicate" ||
			g.state != tc.want || g.tickets != tc.tickets {
			t.Fatal(tc)
		}
	}
	g := approvalGate{proposal: p, state: "pending"}
	changed := []ticketProposal{p, p, p, p, p}
	changed[0].ID = "2"
	changed[1].Action = "other"
	changed[2].Service = "another"
	changed[3].Window = "B"
	changed[4].ExpiresAt = end.Add(time.Hour)
	for _, candidate := range changed {
		if g.decide(candidate, "approve", before) != "mismatch" || g.state != "pending" || g.tickets != 0 {
			t.Fatal(candidate)
		}
	}
	if g.decide(p, "other", before) != "invalid_decision" || g.tickets != 0 {
		t.Fatal("unexpected approval")
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g.decide(p, "approve", before)
		}()
	}
	wg.Wait()
	if g.state != "approved" || g.tickets != 1 {
		t.Fatal(g.state, g.tickets)
	}
}
