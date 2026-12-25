package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func traceOffline(t *testing.T, args ...string) traceResult {
	t.Helper()
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	var out bytes.Buffer
	deny := cloudTransport(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network request"); return nil, nil })
	if err := traceLoopCLI(context.Background(), args, &out, deny); err != nil {
		t.Fatal(err)
	}
	var r traceResult
	if json.Unmarshal(out.Bytes(), &r) != nil || r.Requests != 0 || r.Tokens != 0 || strings.Contains(out.String(), "order-demo") || strings.Contains(out.String(), strings.Repeat("c", 32)) {
		t.Fatal(out.String())
	}
	return r
}

func TestTraceEvidence(t *testing.T) {
	var first traceRound
	for _, tc := range []struct {
		name, reason, next string
		pool, stmt         int
	}{
		{"parallel", "checked", "连接池占用", 3000, 800},
		{"sql", "checked", "锁等待", 100, 3700},
		{"missing", "insufficient_evidence", "补采", 0, 0},
	} {
		r := traceOffline(t, "-case", tc.name)
		if r.Mode != "offline_demo" || len(r.Candidates) != 2 || len(r.Rounds) != 2 || r.Stop != tc.reason || !strings.Contains(r.Next, tc.next) {
			t.Fatal(r)
		}
		a, b := r.Rounds[0], r.Rounds[1]
		if *a.Call != (traceAction{"inspect_trace", "r1"}) || a.Nodes[2].Service != "mysql" || a.Nodes[2].Duration != 4000 || *b.Call != (traceAction{"db_timing", "n3"}) {
			t.Fatal(r)
		}
		if first.Call == nil {
			first = a
		} else if !reflect.DeepEqual(first, a) {
			t.Fatal("unread detail influenced first round")
		}
		if tc.name == "missing" {
			if b.Detail != nil {
				t.Fatal("fabricated timing", b)
			}
			continue
		}
		d := b.Detail.(map[string]any)
		if d["pool_wait_ms"] != float64(tc.pool) || d["statement_ms"] != float64(tc.stmt) || d["other_ms"] != float64(200) {
			t.Fatal(b)
		}
	}
	r := traceOffline(t, "-case", "retry")
	if r.Stop != "checked" || r.Rounds[0].Nodes[1].Status != 503 || r.Rounds[0].Nodes[2].Status != 200 ||
		*r.Rounds[1].Call != (traceAction{"attempt_error", "n2"}) || r.Rounds[1].Detail.(map[string]any)["error_class"] != "upstream_timeout" {
		t.Fatal(r)
	}
}

func TestTraceBounds(t *testing.T) {
	if r := traceOffline(t, "-max-rounds", "1"); r.Stop != "round_limit" || len(r.Rounds) != 1 || r.Rounds[0].Detail != nil {
		t.Fatal(r)
	}
	if r := traceOffline(t, "-case", "quiet", "-live"); r.Stop != "no_candidates" || len(r.Rounds) != 0 {
		t.Fatal(r)
	}
	t.Setenv("OLLAMA_API_KEY", "")
	for _, args := range [][]string{{"-live"}, {"-case", "other"}, {"-max-rounds", "3"}, {"-token-limit", "0"}, {"-file", "x"}, {"r1"}} {
		if Run(context.Background(), append([]string{"trace-loop"}, args...), io.Discard) == nil {
			t.Fatal(args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if Run(ctx, []string{"trace-loop"}, io.Discard) != context.Canceled {
		t.Fatal("expected cancellation")
	}
}

func TestTraceRebuildMenu(t *testing.T) {
	for _, tc := range []struct{ name, second, reason string }{
		{"valid", `{"function":{"name":"attempt_error","arguments":{"target":"n2"}}}`, "checked"},
		{"other_trace", `{"function":{"name":"db_timing","arguments":{"target":"n3"}}}`, "invalid_call"},
		{"wrong_node", `{"function":{"name":"attempt_error","arguments":{"target":"n3"}}}`, "invalid_call"},
		{"repeat", inspectTraceCall, "invalid_call"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
			var out bytes.Buffer
			i := 0
			rt := cloudTransport(func(req *http.Request) (*http.Response, error) {
				i++
				if i == 1 {
					return cloudResponse(200, functionFixture(strings.Replace(inspectTraceCall, "r1", "r2", 1))), nil
				}
				body, _ := io.ReadAll(req.Body)
				if !bytes.Contains(body, []byte("attempt_error")) || bytes.Contains(body, []byte("db_timing")) {
					t.Fatal("stale tool list")
				}
				return cloudResponse(200, functionFixture(tc.second)), nil
			})
			if err := traceLoopCLI(context.Background(), []string{"-live"}, &out, rt); err != nil {
				t.Fatal(err)
			}
			var r traceResult
			if json.Unmarshal(out.Bytes(), &r) != nil || i != 2 || r.Stop != tc.reason || (r.Rounds[1].Detail == nil) != (tc.reason == "invalid_call") {
				t.Fatal(out.String())
			}
		})
	}
}

func TestTraceTokenLimit(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	var out bytes.Buffer
	rt := cloudTransport(func(*http.Request) (*http.Response, error) {
		return cloudResponse(200, functionFixture(inspectTraceCall)), nil
	})
	if err := traceLoopCLI(context.Background(), []string{"-live", "-token-limit", "267"}, &out, rt); err != nil {
		t.Fatal(err)
	}
	var r traceResult
	if json.Unmarshal(out.Bytes(), &r) != nil || r.Stop != "token_limit" || r.Requests != 1 || r.Tokens != 267 || len(r.Rounds) != 1 {
		t.Fatal(out.String())
	}
}
