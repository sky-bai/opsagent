package app

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFleetAutoToolsFeedback(t *testing.T) {
	signal := toolObservation{"partial", 36, 4, 15}
	calls := map[string]int{}
	tools := map[string]func() toolObservation{}
	values := map[string]toolObservation{
		"signal":         signal,
		"requests":       {"partial", 12, 4, 1},
		"dependencies":   {"observed", 8, 1, 0},
		"history":        {"missing", 0, 0, 0},
		"baseline":       {"observed", 100, 1, 0},
		"private-marker": {"observed", 100, 1, 0},
	}
	for name, value := range values {
		tools[name] = func() toolObservation { calls[name]++; return value }
	}
	rounds := 0
	var deadline time.Time
	query := func(ctx context.Context, m []chatMessage) (string, *cloudUsage, string) {
		d, ok := ctx.Deadline()
		if !ok || time.Until(d) > 90*time.Second || !deadline.IsZero() && !deadline.Equal(d) {
			t.Fatal("missing shared deadline")
		}
		deadline = d
		if len(m) != 2 || m[0].Role != "system" || m[1].Role != "user" || strings.Contains(m[0].Content+m[1].Content, "private-marker") {
			t.Fatal("unsafe messages")
		}
		var p toolPrompt
		if err := json.Unmarshal([]byte(m[1].Content), &p); err != nil || p.Signal == nil || *p.Signal != signal || len(p.Observations) != rounds || p.Remaining != 3-rounds {
			t.Fatal(m, err)
		}
		rounds++
		switch rounds {
		case 1:
			if !slices.Equal(p.Allowed, []string{"requests", "dependencies", "baseline", "history", "stop"}) {
				t.Fatal(p)
			}
			return `{"tool":"requests"}`, &cloudUsage{2, 3, 5}, ""
		case 2:
			if slices.Contains(p.Allowed, "requests") || p.Observations[0] != (toolStep{"requests", values["requests"]}) {
				t.Fatal(p)
			}
			return `{"tool":"history"}`, nil, ""
		default:
			if !slices.Equal(p.Allowed, []string{"dependencies", "baseline", "stop"}) || p.Observations[1] != (toolStep{"history", values["history"]}) {
				t.Fatal(p)
			}
			return `{"tool":"stop"}`, &cloudUsage{5, 4, 9}, ""
		}
	}
	run := investigateTools(context.Background(), "ollama-cloud", 3, tools, query)
	if run.Requests != 3 || run.Valid != 3 || run.UnknownUsage != 1 || run.Tokens != 14 || run.Stop != "model_stop" || len(run.Steps) != 2 || len(run.Preview) > 0 {
		t.Fatal(run)
	}
	if len(calls) != 3 || calls["signal"] != 1 || calls["requests"] != 1 || calls["history"] != 1 {
		t.Fatal(calls)
	}
}

func TestFleetAutoToolsLocalAndBudget(t *testing.T) {
	var reads, queries int
	read := func() toolObservation { reads++; return toolObservation{Status: "observed", Count: 10} }
	tools := map[string]func() toolObservation{"requests": read, "baseline": read, "dependencies": read, "history": read, "private-marker": read}
	query := func(_ context.Context, m []chatMessage) (string, *cloudUsage, string) {
		queries++
		var p toolPrompt
		if err := json.Unmarshal([]byte(m[1].Content), &p); err != nil {
			t.Fatal(err)
		}
		return `{"tool":"` + p.Allowed[0] + `"}`, nil, ""
	}
	for _, tc := range []struct {
		mode                   string
		budget, reads, queries int
		stop                   string
	}{
		{"rules", 0, 3, 0, "budget"}, {"preview", 0, 0, 0, "preview"},
		{"ollama-cloud", 0, 0, 0, "budget"}, {"ollama-cloud", 1, 1, 1, "budget"},
		{"ollama-cloud", 3, 3, 3, "budget"}, {"ollama-cloud", 4, 0, 0, "invalid_config"},
		{"ollama-cloud", -1, 0, 0, "invalid_config"}, {"cloud", 1, 0, 0, "invalid_config"},
	} {
		reads, queries = 0, 0
		run := investigateTools(context.Background(), tc.mode, tc.budget, tools, query)
		if run.Stop != tc.stop || reads != tc.reads || queries != tc.queries || run.Requests != queries || run.Valid != queries || run.UnknownUsage != queries || len(run.Steps) != reads {
			t.Fatal(tc, run)
		}
		if tc.mode == "preview" && len(run.Preview) != 2 {
			t.Fatal(run)
		}
	}
	only := map[string]func() toolObservation{"requests": read, "history": nil}
	if run := investigateTools(context.Background(), "ollama-cloud", 3, only, query); run.Stop != "exhausted" || run.Requests != 1 {
		t.Fatal(run)
	}
	if run := investigateTools(context.Background(), "ollama-cloud", 3, nil, query); run.Stop != "exhausted" || run.Requests != 0 {
		t.Fatal(run)
	}
	if run := investigateTools(context.Background(), "ollama-cloud", 3, tools, nil); run.Stop != "unavailable" || run.Requests != 0 {
		t.Fatal(run)
	}
}

func TestFleetAutoToolsReject(t *testing.T) {
	for _, reply := range []string{
		`{"tool":"requests"}`, `{"tool":"signal"}`, `{"tool":"private-marker"}`,
		`{"Tool":"history"}`, `{"tool":"history","tool":"stop"}`, `{"tool":"stop","args":{}}`,
		`{"tool":null}`, `{"tool":"stop"} {}`, `{"tool":"stop"}` + strings.Repeat(" ", 256),
	} {
		reads := 0
		read := func() toolObservation { reads++; return toolObservation{Status: "observed"} }
		tools := map[string]func() toolObservation{"requests": read, "history": read, "private-marker": read}
		query := func(context.Context, []chatMessage) (string, *cloudUsage, string) {
			if reads == 0 {
				return `{"tool":"requests"}`, nil, ""
			}
			return reply, &cloudUsage{1, 2, 3}, ""
		}
		run := investigateTools(context.Background(), "ollama-cloud", 3, tools, query)
		raw, _ := json.Marshal(run)
		if reads != 1 || run.Requests != 2 || run.Valid != 1 || run.Tokens != 3 || run.Stop != "invalid" || strings.Contains(string(raw), "private-marker") {
			t.Fatal(run)
		}
	}
	for _, v := range []toolObservation{{"private-marker", 0, 0, 0}, {"observed", -1, 0, 0}, {"observed", 1, 2, 0}, {"partial", 1, 0, -1}} {
		read := func() toolObservation { return v }
		tools := map[string]func() toolObservation{"requests": read}
		run := investigateTools(context.Background(), "rules", 0, tools, nil)
		if run.Stop != "invalid_observation" || len(run.Steps) != 0 {
			t.Fatal(run)
		}
		tools["signal"] = read
		run = investigateTools(context.Background(), "preview", 3, tools, nil)
		if run.Stop != "invalid_observation" || len(run.Preview) != 0 {
			t.Fatal(run)
		}
	}
}

func TestFleetAutoToolsFailures(t *testing.T) {
	tools := map[string]func() toolObservation{"history": func() toolObservation { t.Fatal("unexpected read"); return toolObservation{} }}
	ctx, cancel := context.WithCancel(context.Background())
	query := func(context.Context, []chatMessage) (string, *cloudUsage, string) {
		cancel()
		return `{"tool":"history"}`, &cloudUsage{Total: 8}, ""
	}
	if run := investigateTools(ctx, "ollama-cloud", 3, tools, query); run.Stop != "cancelled" || run.Requests != 1 || run.Tokens != 8 || run.Valid != 0 {
		t.Fatal(run)
	}
	if run := investigateTools(ctx, "ollama-cloud", 3, tools, query); run.Stop != "cancelled" || run.Requests != 0 {
		t.Fatal(run)
	}
	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	if run := investigateTools(expired, "rules", 0, tools, nil); run.Stop != "timeout" {
		t.Fatal(run)
	}
	for _, code := range []string{"private-marker", "timeout", "auth"} {
		q := func(context.Context, []chatMessage) (string, *cloudUsage, string) { return "private-marker", nil, code }
		t.Setenv(ollamaCloud.keyEnv, "")
		run := investigateTools(context.Background(), "ollama-cloud", 3, tools, q)
		raw, _ := json.Marshal(run)
		if strings.Contains(string(raw), "private-marker") || run.Valid != 0 || run.UnknownUsage != run.Requests || run.Stop == "" || run.Requests != 1 && code != "auth" || code == "auth" && run.Requests != 0 {
			t.Fatal(run)
		}
	}
	r := toolRun{Tokens: math.MaxInt64}
	r.charge(&cloudUsage{Total: 1})
	if r.Tokens != math.MaxInt64 || r.UnknownUsage != 1 {
		t.Fatal(r)
	}
}
