package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestWalk(t *testing.T) {
	for _, tc := range []struct {
		scenario, summary string
		protocol, tool    bool
	}{
		{"ok", "wait_ms=1450", false, false},
		{"unknown", "-32602", true, false},
		{"invalid", "指标不在允许范围", false, true},
		{"missing", "缺少连接池证据", false, true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			messages, summary, err := run(context.Background(), tc.scenario)
			if err != nil || len(messages) != 6 || !strings.Contains(summary, tc.summary) {
				t.Fatal(len(messages), summary, err)
			}
			for i, method := range []string{"server/discover", "tools/list", "tools/call"} {
				var q request
				var r reply
				if json.Unmarshal(messages[i*2], &q) != nil || json.Unmarshal(messages[i*2+1], &r) != nil ||
					q.Method != method || q.ID != i+1 || q.ID != r.ID || q.JSONRPC != "2.0" || r.JSONRPC != "2.0" {
					t.Fatal(i, q, r)
				}
				meta, ok := q.Params["_meta"].(object)
				if !ok || meta["io.modelcontextprotocol/protocolVersion"] != "2026-07-28" ||
					meta["io.modelcontextprotocol/clientInfo"] == nil || meta["io.modelcontextprotocol/clientCapabilities"] == nil {
					t.Fatal(meta)
				}
				if method != "tools/call" {
					var cache struct {
						TTL        *int `json:"ttlMs"`
						CacheScope string
					}
					if json.Unmarshal(r.Result, &cache) != nil || cache.TTL == nil || *cache.TTL != 0 || cache.CacheScope != "private" {
						t.Fatal(string(r.Result))
					}
					continue
				}
				if tc.protocol {
					if r.Error == nil || r.Error.Code != -32602 || r.Result != nil {
						t.Fatal(r)
					}
					continue
				}
				var result toolResult
				if r.Error != nil || json.Unmarshal(r.Result, &result) != nil || result.IsError != tc.tool {
					t.Fatal(r)
				}
				if tc.tool && bytes.Contains(r.Result, []byte("wait_ms=")) {
					t.Fatal("failure became evidence")
				}
			}
		})
	}
}

func TestStopBeforeCall(t *testing.T) {
	for _, tc := range []struct {
		badStep  int
		from, to string
	}{
		{1, version, "2099-01-01"},
		{1, `"tools":{}`, `"resources":{}`},
		{2, poolTool, "other"},
		{2, `"wait_ms"`, `"unavailable"`},
		{2, `"id":2`, `"id":9`},
		{2, `"complete"`, `"input_required"`},
	} {
		calls := 0
		c := client{send: func(ctx context.Context, q []byte) ([]byte, error) {
			calls++
			a, err := (lab{}).exchange(ctx, q)
			if calls == tc.badStep {
				a = bytes.ReplaceAll(a, []byte(tc.from), []byte(tc.to))
			}
			return a, err
		}}
		if _, err := c.walk(context.Background(), "ok"); err == nil || calls != tc.badStep {
			t.Fatalf("%+v: calls=%d err=%v", tc, calls, err)
		}
	}
}

func TestBoundScope(t *testing.T) {
	for _, args := range []object{{"metric": "wait_ms", "service": "other"}, {"metric": "wait_ms", "path": "/example"}, {"metric": 42}, {}} {
		c := client{send: (lab{}).exchange}
		var r toolResult
		if err := c.rpc(context.Background(), "tools/call", object{"name": poolTool, "arguments": args}, &r); err != nil || !r.IsError {
			t.Fatal(err, r)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if m, _, err := run(ctx, "ok"); !errors.Is(err, context.Canceled) || len(m) != 0 {
		t.Fatal(err)
	}
	if _, _, err := run(context.Background(), "bogus"); err == nil {
		t.Fatal("unknown case accepted")
	}
}
