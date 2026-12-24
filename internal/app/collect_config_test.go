package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func clearCollectEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"PROVIDER", "CASE", "TIMEOUT", "WINDOW_MINUTES"} {
		name := "OPSAGENT_COLLECT_" + key
		if _, ok := os.LookupEnv(name); ok {
			t.Setenv(name, "")
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func collectRun(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := Run(context.Background(), append([]string{"collect"}, args...), &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestCollectConfig(t *testing.T) {
	clearCollectEnv(t)
	cfg := filepath.Join("..", "..", "configs", "collect.example.yaml")
	t.Setenv("OPSAGENT_COLLECT_CASE", "mq")
	t.Setenv("OPSAGENT_COLLECT_TIMEOUT", "3s")
	t.Setenv("OPSAGENT_COLLECT_WINDOW_MINUTES", "5")
	t.Setenv("OLLAMA_API_KEY", "private-marker")
	t.Setenv("DEEPSEEK_API_KEY", "private-marker")
	out := collectRun(t, "-config", cfg, "-timeout", "1s", "-check-config")
	var got map[string]any
	want := map[string]any{"provider": "memory", "case": "mq", "window_minutes": float64(5), "timeout": "1s", "sources": map[string]any{"provider": "yaml", "case": "env", "window_minutes": "env", "timeout": "flag"}}
	if json.Unmarshal([]byte(out), &got) != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("unexpected effective config")
	}
	var s Snapshot
	if json.Unmarshal([]byte(collectRun(t, "-config", cfg, "-case", "slow", "-at", "2026-01-08T14:17:00+08:00", "-snapshot")), &s) != nil || s.Minutes != 5 || s.Start.Format(time.RFC3339) != "2026-01-08T06:10:00Z" || s.Service != "orders-api" || s.Signals["api"]["previous_p95_ms"] != 120 {
		t.Fatal(s)
	}
	var b bytes.Buffer
	err := Run(context.Background(), []string{"collect", "-config", cfg, "-timeout", "10ms", "-fault", "timeout"}, &b)
	if !errors.Is(err, context.DeadlineExceeded) || b.Len() != 0 {
		t.Fatal(err, b.String())
	}
}

func TestCollectMemory(t *testing.T) {
	clearCollectEnv(t)
	for _, name := range cases() {
		t.Run(name, func(t *testing.T) {
			original, err := example(name)
			if err != nil {
				t.Fatal(err)
			}
			at := original.Start.Add(time.Duration(original.Minutes) * time.Minute)
			var s Snapshot
			out := collectRun(t, "-provider", "memory", "-case", name, "-at", at.Format(time.RFC3339), "-snapshot")
			if json.Unmarshal([]byte(out), &s) != nil || !s.Start.Equal(original.Start) || s.Service != original.Service || s.Entry != original.Entry || s.Minutes != original.Minutes || !reflect.DeepEqual(s.Signals, original.Signals) {
				t.Fatal(out)
			}
		})
	}
}

func TestCollectConfigErrors(t *testing.T) {
	clearCollectEnv(t)
	for _, args := range [][]string{
		{"-check-config", "-snapshot"}, {"-check-config", "-fault", "timeout"}, {"-config="},
		{"-config", "private-marker"}, {"-case", "private-marker"}, {"-timeout", "private-marker"},
		{"-snapshot=private-marker"}, {"-private-marker"}, {"-provider", "memory", "-fault", "skew"},
		{"-window-minutes", "0"}, {"-check-config", "-provider", "private-marker"},
	} {
		var out bytes.Buffer
		err := Run(context.Background(), append([]string{"collect"}, args...), &out)
		if err == nil || out.Len() != 0 || strings.Contains(err.Error(), "private-marker") {
			t.Fatal("missing failure or input disclosure")
		}
	}
}
