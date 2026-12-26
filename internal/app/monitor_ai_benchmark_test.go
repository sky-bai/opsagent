package app

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// BenchmarkMonitorRank measures elapsed time and allocations for one local
// ranking pass. The transport serves a prebuilt reply without a network call.
// Each iteration gets a fresh budget so it cannot take a deduplication shortcut.
func BenchmarkMonitorRank(b *testing.B) {
	for _, name := range []string{"DEEPSEEK_API_KEY", "OPENAI_API_KEY", "OLLAMA_API_KEY"} {
		b.Setenv(name, lessonFakeKey)
	}
	ctx := context.Background()
	at := time.Unix(1700000000, 0).UTC()
	samples, missing := demoSamples(at, 0)
	source := monitor{reg: builtins, cfg: monitorConfig{service: "orders-api", sources: []string{"api", "mysql", "redis"}}}
	event, err := source.summarize(at, samples, missing)
	if err != nil {
		b.Fatal(err)
	}
	event.ID = "benchmark-alert"
	const choice = `{"primary":"c2","evidence":"redis","alternative":"c1","incident_id":"","counter":""}`
	for _, tc := range []struct{ name, reply string }{
		{"deepseek", fmt.Sprintf(`{"choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":55,"completion_tokens":22,"total_tokens":77}}`, choice)},
		{"openai", fmt.Sprintf(`{"object":"response","status":"completed","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":%q}]}],"usage":{"input_tokens":55,"output_tokens":22,"total_tokens":77}}`, choice)},
		{"ollama-cloud", fmt.Sprintf(`{"message":{"role":"assistant","content":%q},"done":true,"done_reason":"stop","prompt_eval_count":55,"eval_count":22}`, choice)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			cfg := monitorConfig{ai: true, aiProvider: tc.name, budget: 1, maxOutput: 256}
			transport := cloudTransport(func(*http.Request) (*http.Response, error) {
				return cloudResponse(http.StatusOK, tc.reply), nil
			})
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				m := monitor{cfg: cfg, reg: builtins, transport: transport}
				e := event
				m.rank(ctx, &e)
				if e.AIStatus != "selected" || e.AI == nil || e.Alternative == nil || e.Usage == nil || e.Usage.Total != 77 {
					b.Fatalf("unexpected ranking result for %s: %s", tc.name, e.AIStatus)
				}
			}
		})
	}
}
