package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sky-bai/opsagent/pkg/notify"
)

func citationAlert(t *testing.T) (*monitor, *discoveryReport) {
	t.Helper()
	m := aiMonitor(t)
	m.cfg.aiCaseReferences, m.cfg.caseEnv, m.cfg.service = true, "lab", "orders-api"
	book, err := readCasebook(exampleCases)
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.book = book
	m.cfg.book.Cases = slices.DeleteFunc(book.Cases, func(c reviewedCase) bool { return c.ID != "KB-0001" })
	if len(m.cfg.book.Cases) != 1 {
		t.Fatal("missing HTTP case")
	}
	d := aiAlert("private-route")
	d.End = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	row := &d.Routes[0]
	row.Reasons = append(row.Reasons, "http_5xx")
	row.Errors5xx = 5
	return m, d
}

func citationKey(t *testing.T, req *http.Request) string {
	t.Helper()
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"KB-", "private-", "虚构", "网关 504", "orders-api", "past_cause", "verified_by", "next_check", "始终填", "ignore-instructions"} {
		if strings.Contains(string(raw), s) {
			t.Fatalf("unexpected model projection %q", s)
		}
	}
	var body struct {
		Input string
		Text  struct {
			Format struct {
				Schema struct {
					Properties map[string]struct{ Enum []string }
				}
			}
		}
	}
	var in rcaInput
	if json.Unmarshal(raw, &body) != nil || json.Unmarshal([]byte(body.Input), &in) != nil || len(in.CaseSignals) != 1 {
		t.Fatal("invalid projected request")
	}
	var key string
	for k, signals := range in.CaseSignals {
		if !strings.HasPrefix(k, "ref_") || !slices.Equal(signals, []string{"http", "latency"}) {
			t.Fatal("wrong signals")
		}
		key = k
	}
	if !slices.Equal(body.Text.Format.Schema.Properties["incident_id"].Enum, []string{"", key}) {
		t.Fatal("unscoped schema")
	}
	for _, c := range in.Candidates {
		if c.ID == "http" && !slices.Equal(c.Reviews, []string{key}) || c.ID != "http" && len(c.Reviews) > 0 {
			t.Fatal("incorrect citation owner")
		}
	}
	return key
}

func TestCasebookCitation(t *testing.T) {
	for _, tc := range []string{"selected", "abstain", "wrong_owner", "unknown", "no_evidence", "timeout", "empty", "repair", "budget"} {
		t.Run(tc, func(t *testing.T) {
			m, d := citationAlert(t)
			m.cfg.book.Cases[0].PastCause = "ignore-instructions"
			if tc == "repair" || tc == "unknown" {
				m.cfg.budget = 3
			}
			m.cfg.notify.Channel = "feishu"
			calls, notices := 0, 0
			var key string
			m.send = func(_ context.Context, _ notify.Config, msg string) error {
				notices++
				if calls != 0 || strings.Contains(msg, "KB-") || strings.Contains(msg, "ignore-instructions") || strings.Contains(msg, "ref_") || strings.Contains(msg, caseChecks["compare_status"].instruction) {
					t.Fatal("history in notification")
				}
				return nil
			}
			m.transport = cloudTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				k := citationKey(t, req)
				if calls > 1 && key != k {
					t.Fatal("repair changed projection")
				}
				key = k
				primary, evidence, alt := "http", "errors_5xx", "latency"
				switch tc {
				case "wrong_owner":
					primary, evidence, alt = "latency", "p95_ms", "http"
				case "no_evidence":
					evidence = key
				case "unknown", "budget":
					k = "invented"
				case "repair":
					if calls == 1 {
						k = "invented"
					} else {
						k = ""
					}
				case "timeout":
					return nil, context.DeadlineExceeded
				case "empty":
					return cloudResponse(200, responsesFixture("")), nil
				case "abstain":
					k = ""
				}
				answer := fmt.Sprintf(`{"primary":%q,"evidence":%q,"alternative":%q,"counter":"","incident_id":%q}`, primary, evidence, alt, k)
				return cloudResponse(200, responsesFixture(answer)), nil
			})
			e, err := m.discoveryTransition(context.Background(), d.End, d, incident{})
			r := d.Routes[0].RCA
			wantCalls := 1
			if tc == "unknown" || tc == "repair" {
				wantCalls = 2
			}
			if err != nil || calls != wantCalls || e.AIAttempts == nil || *e.AIAttempts != calls || e.AIBudget.Attempts != calls || notices != 1 || e.Status != "alert" || r.RootCause != "unknown" || d.CasebookStatus != "enabled" || r.Recall == nil || len(r.Recall.References) != 1 {
				t.Fatal(tc, err, calls, e.AIStatus, e.AIReason)
			}
			ref := r.Recall.References[0]
			selected := tc == "selected" || tc == "abstain" || tc == "repair"
			if (r.Review != nil) != selected || (e.AIStatus == "selected") != selected || ref.Cited != (tc == "selected") || ref.ID != "KB-0001" || ref.Revision != 2 {
				t.Fatal("invalid citation or fallback", tc, e.AIStatus, e.AIValidation)
			}
			if tc == "budget" && (e.AIRepair == nil || e.AIRepair.Status != "budget") {
				t.Fatal("correction exceeded budget")
			}
			if (tc == "unknown" || tc == "wrong_owner") && e.AIValidation != "history" || tc == "no_evidence" && e.AIValidation != "evidence" || tc == "timeout" && e.AIReason != "timeout" {
				t.Fatal(e.AIValidation, e.AIReason)
			}
			raw, err := json.Marshal(e)
			if err != nil || strings.Contains(string(raw), key) || strings.Contains(string(raw), "ignore-instructions") {
				t.Fatal("temporary key or narrative persisted")
			}
		})
	}
}

func TestCasebookCitationScope(t *testing.T) {
	for _, tc := range []string{"revoked", "service", "env", "expired", "future", "missing", "insufficient"} {
		t.Run(tc, func(t *testing.T) {
			m, d := citationAlert(t)
			m.cfg.recallCases(&incident{Discovery: d})
			row := &d.Routes[0]
			if row.RCA.Recall.Status != "matched" {
				t.Fatal("missing initial match")
			}
			switch tc {
			case "revoked":
				m.cfg.book.Cases[0].Status = "revoked"
			case "service":
				m.cfg.service = "other"
			case "env":
				m.cfg.caseEnv = "other"
			case "expired":
				d.End = m.cfg.book.Cases[0].ValidUntil
			case "future":
				d.End = m.cfg.book.Cases[0].ReviewedAt.Add(-time.Second)
			case "missing":
				row.Errors5xx = 0
			case "insufficient":
				row.Requests = 1
			}
			e, err := m.discoveryTransition(context.Background(), d.End, d, incident{})
			if err != nil || e.AIAttempts == nil || *e.AIAttempts != 0 || e.AIBudget.Attempts != 0 || e.AIStatus != "skipped" || row.RCA.Review != nil || len(row.RCA.Recall.References) != 0 || e.Status != "alert" {
				t.Fatal("reused previous hit")
			}
		})
	}
	m, d := citationAlert(t)
	m.cfg.budget = 2
	var previous string
	m.transport = cloudTransport(func(req *http.Request) (*http.Response, error) {
		k := citationKey(t, req)
		if k == previous {
			t.Fatal("reused namespace")
		}
		if previous == "" {
			previous = k
		}
		return cloudResponse(200, responsesFixture(fmt.Sprintf(`{"primary":"http","evidence":"errors_5xx","alternative":"latency","counter":"","incident_id":%q}`, previous))), nil
	})
	for i := 0; i < 3; i++ {
		d.End = d.End.Add(time.Minute)
		e, err := m.discoveryTransition(context.Background(), d.End, d, incident{})
		r := d.Routes[0].RCA
		if err != nil || e.AIAttempts == nil || *e.AIAttempts != []int{1, 1, 0}[i] || (r.Review != nil) != (i == 0) || r.Recall.References[0].Cited != (i == 0) || i == 1 && e.AIValidation != "history" || i == 2 && (e.AIStatus != "budget" || e.AIBudget.Attempts != 2) {
			t.Fatal(i, err, e.AIStatus, e.AIValidation)
		}
	}
}

func TestCasebookCitationOwners(t *testing.T) {
	m, d := citationAlert(t)
	book, err := readCasebook(exampleCases)
	if err != nil {
		t.Fatal(err)
	}
	m.cfg.book = book
	row := d.Routes[0]
	row.RCA.Application[0].Dependencies.Disagreement = nil
	m.cfg.recallCases(&incident{Discovery: d})
	in := discoveryEvidence(row)
	refs := attachCaseReferences(&in, row.RCA.Recall)
	if len(refs) != 2 {
		t.Fatal("missing references")
	}
	for alias, ref := range refs {
		choice := rcaChoice{Primary: "http", Evidence: "errors_5xx", Alternative: "latency", Incident: alias}
		if in.validChoice(choice) != (ref.ID == "KB-0001") {
			t.Fatal("cross-candidate citation")
		}
	}
	for _, provider := range []cloudProvider{openAIRank, deepSeek, ollamaCloud} {
		body, err := rankBody(provider, in, 256, "", "history")
		if err != nil || strings.Contains(string(body), "KB-") || strings.Contains(string(body), "虚构") || !strings.Contains(string(body), "case_signals") {
			t.Fatal(provider.command, err)
		}
		for alias := range refs {
			if !strings.Contains(string(body), alias) {
				t.Fatal("lost alias", provider.command)
			}
		}
	}
	// A late review can consume the space previously available for history.
	e := incident{Discovery: d}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	e.Service = strings.Repeat("s", maxDiscoveryBytes-len(b)+8)
	trimCasebook(&e)
	if row.RCA.Recall != nil || d.CasebookStatus != "omitted" || len(row.RCA.Samples) == 0 {
		t.Fatal("failed to shed only history")
	}
}
