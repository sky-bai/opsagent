package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func file(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "private-marker.yaml")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func lookup(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := env[k]; return v, ok }
}

func TestPriority(t *testing.T) {
	path := file(t, "collection:\n  provider: memory\n  timeout: 2s\n  window_minutes: 15\n")
	env := map[string]string{"OPSAGENT_COLLECT_WINDOW_MINUTES": "5", "OPSAGENT_COLLECT_TIMEOUT": "3s"}
	cfg, err := Resolve(path, lookup(env), map[string]string{"timeout": "1s"})
	if err != nil || cfg.Provider != "memory" || cfg.Case != "slow" || cfg.WindowMinutes != 5 || cfg.Timeout != time.Second {
		t.Fatal(cfg, err)
	}
	for k, want := range map[string]string{"provider": "yaml", "case": "default", "window_minutes": "env", "timeout": "flag"} {
		if cfg.Sources[k] != want {
			t.Fatal(k, cfg.Sources)
		}
	}
	cfg, err = Resolve("", lookup(nil), nil)
	if err != nil || cfg.Provider != "http" || cfg.Sources["window_minutes"] != "case" || cfg.Timeout != time.Second {
		t.Fatal(cfg, err)
	}
	env["OPSAGENT_COLLECT_TIMEOUT"] = ""
	if _, err := Resolve(path, lookup(env), nil); err == nil {
		t.Fatal("empty override lost")
	}
	if _, err := Resolve(path, lookup(env), map[string]string{"timeout": "2s"}); err != nil {
		t.Fatal(err)
	}
}

func TestSchema(t *testing.T) {
	for name, body := range map[string]string{
		"empty": "", "emptyGroup": "collection: {}", "null": "collection: {timeout: null}",
		"unknown": "collection: {api_key: private-marker}", "extraRoot": "collection: {case: slow}\nmodel: private-marker",
		"duplicate":      "collection: {case: slow, case: private-marker}",
		"secondDocument": "collection: {case: slow}\n---\nprivate-marker",
		"malformed":      "collection: {case: private-marker", "list": "collection: {case: [slow]}",
		"tag": "collection: {case: !!str slow}", "alias": "collection: {case: &x slow, provider: *x}",
		"merge": "collection: {<<: {case: slow}}", "wrongType": "collection: {timeout: true}",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Resolve(file(t, body), lookup(nil), map[string]string{"case": "slow", "timeout": "1s"}); err == nil || strings.Contains(err.Error(), "private-marker") {
				t.Fatal("invalid input accepted or disclosed")
			}
		})
	}
	valid := "collection: {case: slow}\n#"
	atLimit := valid + strings.Repeat("x", maxBytes-len(valid))
	if _, err := Resolve(file(t, atLimit), lookup(nil), nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{file(t, atLimit+"x"), filepath.Join(t.TempDir(), "private-marker")} {
		if _, err := Resolve(p, lookup(nil), nil); err == nil || strings.Contains(err.Error(), "private-marker") {
			t.Fatal("file error missing or disclosed path")
		}
	}
}

func TestBounds(t *testing.T) {
	for k, values := range map[string][]string{
		"timeout":        {"", "0s", "1", "-1s", "999us", "61s", "private-marker"},
		"provider":       {"", "private-marker", "https://example.invalid"},
		"window_minutes": {"", "0", "-1", "1441", "0x10", "1.5", "015", "private-marker"},
		"case":           {""},
	} {
		for _, v := range values {
			if _, err := Resolve("", lookup(nil), map[string]string{k: v}); err == nil || strings.Contains(err.Error(), "private-marker") {
				t.Fatal(k, "invalid setting accepted or disclosed")
			}
		}
	}
	for _, m := range []map[string]string{{"window_minutes": "1", "timeout": "1ms"}, {"window_minutes": "1440", "timeout": "1m"}} {
		if _, err := Resolve("", lookup(nil), m); err != nil {
			t.Fatal(err)
		}
	}
}
