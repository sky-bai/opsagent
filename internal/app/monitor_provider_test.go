package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const rankFixture = `{"primary":"c2","evidence":"redis","alternative":"c1","incident_id":"","counter":""}`

func responsesFixture(choice string) string {
	return fmt.Sprintf(`{"status":"completed","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":%q}]}],"usage":{"input_tokens":55,"output_tokens":22,"total_tokens":77}}`, choice)
}

func TestMonitorProviderFlags(t *testing.T) {
	for _, key := range []string{"OPENAI_API_KEY", "DEEPSEEK_API_KEY", "OLLAMA_API_KEY"} {
		t.Setenv(key, "")
	}
	parse := func(flags string) (monitorConfig, error) {
		return parseMonitor(context.Background(), strings.Fields(" --live --once --service orders-api --cri-file synthetic "+flags), io.Discard)
	}
	t.Setenv("OPENAI_API_KEY", lessonFakeKey)
	for _, bad := range []string{"--ai-provider openai", "--ai-budget 1", "--ai-max-output-tokens 128", "--ai", "--ai --ai-provider deepseek", "--ai --ai-provider wrong", "--ai --ai-provider openai --ai-provider deepseek", "--ai --ai-provider openai --ai-max-output-tokens 63", "--ai --ai-provider openai --ai-max-output-tokens 1025", "--ai --ai-provider openai --ai-budget 101", "--ai --ai-provider openai --ai-budget 0"} {
		if _, err := parse(bad); err == nil || strings.Contains(err.Error(), lessonFakeKey) {
			t.Fatal(bad, err)
		}
	}
	if c, err := parse(""); err != nil || c.ai {
		t.Fatal(c.ai, err)
	}
	if c, err := parse("--ai --ai-provider openai"); err != nil || c.budget != 3 || c.maxOutput != 256 {
		t.Fatal(c, err)
	}
	t.Setenv("DEEPSEEK_API_KEY", lessonFakeKey)
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	for _, flag := range []string{"--ai", "--ai --ai-provider ollama-cloud", "--ai --ai-provider deepseek --ai-max-output-tokens 64", "--ai --ai-provider openai --ai-budget 100 --ai-max-output-tokens 1024"} {
		if _, err := parse(flag); err != nil {
			t.Fatal(flag, err)
		}
	}
}

func TestMonitorProviderWireAndUsage(t *testing.T) {
	pinned := ollamaCloud
	pinned.model = ollamaPinnedModel
	for _, p := range []cloudProvider{openAIRank, deepSeek, pinned} {
		t.Run(p.command, func(t *testing.T) {
			m := newTestMonitor(t)
			m.cfg.ai, m.cfg.aiProvider, m.cfg.maxOutput = true, p.command, 128
			for _, key := range []string{"OPENAI_API_KEY", "DEEPSEEK_API_KEY", "OLLAMA_API_KEY"} {
				t.Setenv(key, "must-not-use")
			}
			t.Setenv(p.keyEnv, lessonFakeKey)
			calls := 0
			m.transport = cloudTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				raw, _ := io.ReadAll(req.Body)
				if req.Method != "POST" || req.URL.String() != p.endpoint || req.Header.Get("Authorization") != "Bearer "+lessonFakeKey || req.Header.Get("Content-Type") != "application/json" {
					t.Fatal("incorrect request routing")
				}
				for _, private := range []string{lessonFakeKey, "must-not-use", m.cfg.service, "orders-api", "private-variable", "verify", "request_id"} {
					if bytes.Contains(raw, []byte(private)) {
						t.Fatal("unexpected private field")
					}
				}
				var body map[string]any
				if json.Unmarshal(raw, &body) != nil || body["model"] != p.model || !bytes.Contains(raw, []byte("lock_waiters")) {
					t.Fatal("invalid body")
				}
				switch p.command {
				case "openai":
					format := body["text"].(map[string]any)["format"].(map[string]any)
					schema := format["schema"].(map[string]any)
					if body["store"] != false || body["max_output_tokens"] != float64(128) || format["type"] != "json_schema" || format["strict"] != true || schema["additionalProperties"] != false || len(schema["required"].([]any)) != 5 || body["instructions"] != rcaPrompt || body["input"] == nil {
						t.Fatal("invalid Responses request")
					}
					return cloudResponse(200, responsesFixture(rankFixture)), nil
				case "deepseek":
					if body["max_tokens"] != float64(128) || body["thinking"].(map[string]any)["type"] != "disabled" || body["response_format"].(map[string]any)["type"] != "json_object" {
						t.Fatal("invalid DeepSeek request")
					}
					return cloudResponse(200, deepSeekFixture(rankFixture)), nil
				default:
					if body["options"].(map[string]any)["num_predict"] != float64(128) {
						t.Fatal("output cap")
					}
					return cloudResponse(200, fmt.Sprintf(`{"message":{"role":"assistant","content":%q},"done":true,"done_reason":"stop","prompt_eval_count":55,"eval_count":22}`, rankFixture)), nil
				}
			})
			at := time.Now().UTC()
			samples, missing := demoSamples(at, 0)
			e, err := m.evaluate(context.Background(), at, samples, missing)
			if err != nil || e.AIStatus != "selected" || e.AIProvider != p.command || e.AIModel != p.model || e.AI == nil || e.AI.Sources[0] != "redis" || e.Alternative == nil || e.Usage == nil || e.AIBudget == nil || e.AIBudget.KnownRequests != 1 || e.AIBudget.TotalTokens != e.Usage.Total || e.AIBudget.Remaining != 0 {
				t.Fatal(e, err)
			}
			dup := stepMonitor(t, m, at.Add(2*time.Minute), 0)
			if dup.AIStatus != "skipped" || dup.Usage != nil || dup.AIBudget.Attempts != 1 || calls != 1 {
				t.Fatal(dup)
			}
		})
	}
}

func TestMonitorOpenAIFallback(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", lessonFakeKey)
	valid := responsesFixture(rankFixture)
	for _, tc := range []struct {
		name          string
		code          int
		reply, reason string
		known         bool
	}{
		{"unauthorized", 401, "private-message", "auth", false},
		{"forbidden", 403, "private-message", "auth", false},
		{"rate", 429, "private-message", "rate_limit", false},
		{"redirect", 307, "private-message", "unavailable", false},
		{"network", 0, "", "unavailable", false},
		{"timeout", -1, "", "timeout", false},
		{"malformed", 200, "private-message", "invalid", false},
		{"large", 200, strings.Repeat("x", 65537), "invalid", false},
		{"incomplete", 200, strings.Replace(valid, "completed", "incomplete", 1), "invalid", true},
		{"refusal", 200, strings.Replace(valid, "output_text", "refusal", 1), "invalid", true},
		{"tool", 200, strings.Replace(valid, `"message"`, `"function_call"`, 1), "invalid", true},
		{"other", 200, strings.Replace(valid, "redis", "mysql", 1), "invalid", true},
		{"foreign", 200, strings.Replace(valid, "c2", "private-message", 1), "invalid", true},
		{"repeat", 200, strings.Replace(valid, "c2", "c1", 1), "invalid", true},
		{"injection", 200, responsesFixture(`{"primary":"c2","evidence":"redis","alternative":"c1","counter":"","incident_id":"","command":"private-message"}`), "invalid", true},
		{"duplicate-key", 200, responsesFixture(`{"primary":"c2","primary":"c2","evidence":"redis","alternative":"c1","counter":"","incident_id":""}`), "invalid", true},
		{"over-limit", 200, strings.NewReplacer(":22", ":222", ":77", ":277").Replace(valid), "invalid", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMonitor(t)
			m.cfg.ai, m.cfg.aiProvider, m.cfg.maxOutput = true, "openai", 128
			calls := 0
			m.transport = cloudTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.Host != "api.openai.com" {
					t.Fatal("redirected request")
				}
				if tc.code == 0 {
					return nil, errors.New("private-message")
				}
				if tc.code < 0 {
					return nil, context.DeadlineExceeded
				}
				res := cloudResponse(tc.code, tc.reply)
				res.Header.Set("Location", "https://invalid.example/")
				return res, nil
			})
			now := time.Now().UTC()
			e := stepMonitor(t, m, now, 0)
			raw, _ := json.Marshal(e)
			if e.AIStatus != "fallback" || e.AIReason != tc.reason || e.AI != nil || len(e.Findings) == 0 || e.AIBudget.Attempts != 1 || (e.AIBudget.KnownRequests == 1) != tc.known || e.AIBudget.UnknownRequests+e.AIBudget.KnownRequests != 1 || bytes.Contains(raw, []byte("private-message")) || bytes.Contains(raw, []byte(lessonFakeKey)) {
				t.Fatal(e)
			}
			stepMonitor(t, m, now.Add(2*time.Minute), 3)
			next := stepMonitor(t, m, now.Add(4*time.Minute), 0)
			if calls != 1 || next.AIStatus != "budget" || len(next.Findings) == 0 {
				t.Fatal(calls, next)
			}
		})
	}
}

func TestMonitorMissingUsageAndConcurrentDuplicates(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", lessonFakeKey)
	m := newTestMonitor(t)
	m.cfg.ai, m.cfg.aiProvider, m.cfg.budget = true, "deepseek", 10
	var calls atomic.Int32
	m.transport = cloudTransport(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return cloudResponse(200, strings.Replace(deepSeekFixture(rankFixture), "usage", "omitted", 1)), nil
	})
	var wg sync.WaitGroup
	now := time.Now().UTC()
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			samples, missing := demoSamples(now, 0)
			e, err := m.evaluate(context.Background(), now, samples, missing)
			if err != nil || e.Usage != nil || e.AIBudget.UnknownRequests != 1 || e.AIBudget.Attempts != 1 || e.Changed != (e.AIStatus == "selected") {
				t.Errorf("duplicate or unknown usage, err=%v", err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
}

func TestMonitorProviderCancellation(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", lessonFakeKey)
	for _, before := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		m := newTestMonitor(t)
		m.cfg.ai, m.cfg.aiProvider = true, "openai"
		if before {
			cancel()
		}
		m.transport = cloudTransport(func(req *http.Request) (*http.Response, error) { cancel(); return nil, req.Context().Err() })
		now := time.Now().UTC()
		samples, missing := demoSamples(now, 0)
		_, err := m.evaluate(ctx, now, samples, missing)
		cancel()
		usage := m.budget.snapshot(1, 256)
		if !errors.Is(err, context.Canceled) || usage.InFlight != 0 || (usage.Attempts == 0) != before || usage.Attempts != usage.UnknownRequests || len(m.journal.snapshot().Incidents) != 0 {
			t.Fatal(err, usage)
		}
	}
}

func TestMonitorDeepSeekSingleCandidate(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", lessonFakeKey)
	const valid = `{"primary":"c1","evidence":"logs","alternative":"","counter":"","incident_id":""}`
	for _, tc := range []struct {
		name, raw, status string
		known             bool
	}{
		{"single", deepSeekFixture(valid), "selected", true},
		{"bad total", strings.Replace(deepSeekFixture(valid), "186", "185", 1), "selected", false},
		{"tool", strings.Replace(deepSeekFixture(valid), `"role"`, `"tool_calls":[{}],"role"`, 1), "fallback", true},
		{"truncated", strings.Replace(deepSeekFixture(valid), "stop", "length", 1), "fallback", true},
		{"unknown evidence", deepSeekFixture(strings.Replace(valid, "logs", "private", 1)), "fallback", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMonitor(t)
			m.cfg.ai, m.cfg.aiProvider = true, "deepseek"
			m.transport = cloudTransport(func(*http.Request) (*http.Response, error) { return cloudResponse(200, tc.raw), nil })
			now := time.Now().UTC()
			sample := sourceSample{Source: "logs", Start: now.Add(-time.Minute), End: now, Metrics: map[string]int{"pool_timeouts": 3, "upstream_errors": 0, "consumer_errors": 0}}
			e, err := m.evaluate(context.Background(), now, []sourceSample{sample}, nil)
			if err != nil || e.AIStatus != tc.status || e.Alternative != nil || (e.Usage != nil) != tc.known || e.AIBudget.Attempts != 1 {
				t.Fatal(e, err)
			}
		})
	}
}

func TestMonitorPinnedThinking(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	t.Setenv("OPENAI_API_KEY", lessonFakeKey)
	parse := func(s string) (monitorConfig, error) {
		return parseMonitor(context.Background(), strings.Fields("--live --once --service lab --app-log demo --ai "+s), io.Discard)
	}
	for _, flags := range []string{"--ai-thinking max", "--ai-provider openai --ai-thinking max", "--ai-provider ollama-cloud --ai-thinking unknown", "--ai-provider ollama-cloud --ai-max-output-tokens 4097", "--ai-provider ollama-cloud --ai-max-output-tokens 0", "--ai-provider ollama-cloud --ai-thinking off --ai-max-output-tokens 4096"} {
		if _, err := parse(flags); err == nil {
			t.Fatal(flags)
		}
	}
	for _, tc := range []struct {
		args, model string
		think       any
		limit       int
	}{
		{"", ollamaCloud.model, false, 256},
		{"--ai-provider ollama-cloud", ollamaPinnedModel, "max", 4096},
		{"--ai-provider ollama-cloud --ai-thinking high", ollamaPinnedModel, "high", 4096},
		{"--ai-provider ollama-cloud --ai-thinking max --ai-max-output-tokens 2048", ollamaPinnedModel, "max", 2048},
		{"--ai-provider ollama-cloud --ai-thinking low", ollamaPinnedModel, "low", 4096},
		{"--ai-provider ollama-cloud --ai-thinking off", ollamaPinnedModel, false, 256},
	} {
		c, err := parse(tc.args)
		if err != nil {
			t.Fatal(tc.args, err)
		}
		m := newTestMonitor(t)
		m.cfg = c
		m.transport = cloudTransport(func(req *http.Request) (*http.Response, error) {
			var body struct {
				Model   string
				Think   any
				Options map[string]int
			}
			if json.NewDecoder(req.Body).Decode(&body) != nil || body.Model != tc.model || body.Think != tc.think || body.Options["num_predict"] != tc.limit {
				t.Fatal(tc.args, body)
			}
			return cloudResponse(200, fmt.Sprintf(`{"message":{"role":"assistant","thinking":"private-test","content":%q},"done":true,"done_reason":"stop","prompt_eval_count":55,"eval_count":22}`, rankFixture)), nil
		})
		e := stepMonitor(t, m, time.Now().UTC(), 0)
		raw, _ := json.Marshal(e)
		if e.AIStatus != "selected" || e.AIModel != tc.model || e.AIThinking != c.thinking || e.AIBudget.MaxOutputTokens != tc.limit || bytes.Contains(raw, []byte("private-test")) {
			t.Fatal(e)
		}
	}
}
