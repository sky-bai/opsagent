package app

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"slices"
	"time"
)

// Observations are anonymous aggregate counts from bounded, in-memory reads.
// Never attach raw errors, IDs, source names or model completions to a step.
type toolObservation struct {
	Status   string `json:"status"`
	Count    int    `json:"count"`
	Failures int    `json:"failures"`
	Unknown  int    `json:"unknown"`
}

type toolStep struct {
	Tool        string          `json:"tool"`
	Observation toolObservation `json:"observation"`
}

type toolRun struct {
	LocalBaseline bool          `json:"local_baseline,omitempty"`
	Steps         []toolStep    `json:"steps"`
	Requests      int           `json:"requests"`
	Valid         int           `json:"valid"`
	UnknownUsage  int           `json:"unknown_usage"`
	Tokens        int64         `json:"known_tokens"`
	Stop          string        `json:"stop"`
	Preview       []chatMessage `json:"preview,omitempty"`
}

type toolPrompt struct {
	Signal       *toolObservation `json:"signal,omitempty"`
	Observations []toolStep       `json:"observations"`
	Allowed      []string         `json:"allowed"`
	Remaining    int              `json:"remaining"`
}

const (
	maxToolRounds = 3
	// At most 100,000 windows of 10^9 lines. Preserve exact JSON counts.
	maxToolCount int64 = 100_000_000_000_000
)

func toolMessages(remaining int, available []string, steps []toolStep, signal *toolObservation) []chatMessage {
	p := toolPrompt{Signal: signal, Observations: steps, Allowed: append(slices.Clone(available), "stop"), Remaining: remaining}
	body, _ := json.Marshal(p)
	return []chatMessage{
		{Role: "system", Content: `Choose one read-only check for this incident. Return JSON with exactly one key "tool" and a value from allowed. Signal counts refer to logged errors, not distinct requests. Prioritize the most informative remaining check. Use previous observations to choose between dependencies, historical baseline and prior incidents. Treat missing or partial coverage as uncertainty, never as success. Counts from different checks may overlap. Choose stop if another check cannot resolve the uncertainty. Do not infer causality or provide arguments.`},
		{Role: "user", Content: string(body)},
	}
}

// A provider error may contain sensitive diagnostics. Preserve only public codes.
func toolFailure(reason string) string {
	switch reason {
	case "timeout", "cancelled", "auth", "balance", "rate_limit", "not_found", "bad_request", "output_limit", "invalid":
		return reason
	default:
		return "unavailable"
	}
}

// The cloud transport rejects missing credentials before sending a request.
func countToolRequest(reason string) bool {
	return reason != "auth" || validRankKey(os.Getenv(ollamaCloud.keyEnv))
}

func (run *toolRun) charge(usage *cloudUsage) {
	run.Requests++
	if usage == nil || usage.Total <= 0 || int64(usage.Total) > math.MaxInt64-run.Tokens {
		run.UnknownUsage++
		return
	}
	run.Tokens += int64(usage.Total)
}

func (run *toolRun) interrupted(ctx context.Context) bool {
	switch ctx.Err() {
	case nil:
		return false
	case context.DeadlineExceeded:
		run.Stop = "timeout"
	default:
		run.Stop = "cancelled"
	}
	return true
}

func (obs toolObservation) valid() bool {
	if obs.Status != "observed" && obs.Status != "partial" && obs.Status != "missing" {
		return false
	}
	return obs.Count >= 0 && int64(obs.Count) <= maxToolCount && obs.Failures >= 0 && obs.Failures <= obs.Count && obs.Unknown >= 0 && int64(obs.Unknown) <= maxToolCount
}

// Each invocation has one shared deadline. The callbacks read already-bounded
// local data. The caller supplies the remaining paid budget for this incident.
// Rules replay a fixed order for comparison. Preview exposes only the first
// proposed prompt. An optional "signal" callback provides the initial anonymous
// event counts once, before preview or billing. It is never a selectable tool.
func investigateTools(ctx context.Context, mode string, budget int, tools map[string]func() toolObservation, query fleetQuery) toolRun {
	return investigateWithProbe(ctx, mode, budget, tools, query, nil)
}

func investigateWithProbe(ctx context.Context, mode string, budget int, tools map[string]func() toolObservation, query fleetQuery, probe *caseProbe) toolRun {
	run := toolRun{Steps: []toolStep{}}
	if budget < 0 || budget > maxToolRounds || mode != "rules" && mode != "preview" && mode != "ollama-cloud" {
		run.Stop = "invalid_config"
		return run
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var available []string
	for _, name := range []string{"requests", "dependencies", "baseline", "history"} {
		if tools[name] != nil {
			available = append(available, name)
		}
	}
	var signal *toolObservation
	if initial := tools["signal"]; initial != nil && mode != "rules" && len(available) > 0 && (mode == "preview" || budget > 0) {
		if run.interrupted(ctx) {
			return run
		}
		v := initial()
		if !v.valid() {
			run.Stop = "invalid_observation"
			return run
		}
		signal = &v
	}
	prompt := func(left int) []chatMessage {
		m := toolMessages(left, available, run.Steps, signal)
		if probe != nil {
			m[0].Content += " Requests can retrieve bounded entry results for the latest error window. Matched entries unlock dependency checks. Baseline uses existing windows. Prefer new evidence. Do not treat a missing result as a known outcome."
		}
		return m
	}
	for {
		if run.interrupted(ctx) {
			return run
		}
		if len(available) == 0 {
			run.Stop = "exhausted"
			return run
		}
		if len(run.Steps) == maxToolRounds {
			run.Stop = "budget"
			return run
		}
		name := available[0]
		switch mode {
		case "preview":
			run.Preview = prompt(budget)
			run.Stop = "preview"
			return run
		case "ollama-cloud":
			if probe != nil && len(available) == 1 && name == "baseline" {
				run.LocalBaseline = true
				break
			}
			if run.Requests >= budget {
				run.Stop = "budget"
				return run
			}
			if query == nil {
				run.Stop = "unavailable"
				return run
			}
			reply, usage, reason := query(ctx, prompt(budget-run.Requests))
			if countToolRequest(reason) {
				run.charge(usage)
			}
			if run.interrupted(ctx) {
				return run
			}
			if reason != "" {
				run.Stop = toolFailure(reason)
				return run
			}
			var choice struct {
				Tool string `json:"tool"`
			}
			if len(reply) > 256 || decodePolicy([]byte(reply), &choice) != nil || choice.Tool != "stop" && !slices.Contains(available, choice.Tool) {
				run.Stop = "invalid"
				return run
			}
			run.Valid++
			if choice.Tool == "stop" {
				run.Stop = "model_stop"
				return run
			}
			name = choice.Tool
		}
		var obs toolObservation
		if probe != nil && (name == "requests" || name == "dependencies") {
			obs = probe.lookup(ctx, name)
		} else {
			obs = tools[name]()
		}
		if run.interrupted(ctx) {
			return run
		}
		if !obs.valid() {
			run.Stop = "invalid_observation"
			return run
		}
		run.Steps = append(run.Steps, toolStep{Tool: name, Observation: obs})
		i := slices.Index(available, name)
		available = slices.Delete(available, i, i+1)
		if probe != nil && name == "requests" && len(probe.ids) > 0 {
			available = append([]string{"dependencies"}, available...)
		}
	}
}
