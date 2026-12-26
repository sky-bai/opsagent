package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("../../" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestHandoff(t *testing.T) {
	for _, tc := range []struct {
		name string
		want []string
	}{
		{"slow", []string{"`orders-api`", "2026-01-08T14:00:00+08:00", "状态：",
			"1. `api`", "2. `host`", "3. `logs`", "4. `db`", "5. `sql`",
			"## 待验证的假设", "### 连接池", "依据：`db`、`sql`", "复核：对照慢请求"}},
		{"missing", []string{"1. `api`", "2. `host`", "3. `logs`：缺失", "4. `db`：缺失", "5. `sql`：缺失", "当前证据未形成假设"}},
		{"quiet", []string{"1. `api`：已读取\n\n## 待验证的假设", "未读取或缺失的环节仍需核实"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			if code := run(strings.NewReader(fixture(t, tc.name)), &out, &stderr); code != 0 || stderr.Len() != 0 {
				t.Fatalf("exit %d: %s", code, stderr.String())
			}
			rest := out.String()
			for _, part := range tc.want {
				var found bool
				_, rest, found = strings.Cut(rest, part)
				if !found {
					t.Fatalf("expected %q in order:\n%s", part, out.String())
				}
			}
			if strings.Contains(out.String(), "previous_p95_ms") || (tc.name != "slow" && strings.Contains(out.String(), "### ")) {
				t.Fatal(out.String())
			}
		})
	}
}

func TestSnapshotInput(t *testing.T) {
	raw := fixture(t, "quiet")
	full := raw + strings.Repeat(" ", maxBytes-len(raw))
	var out, stderr bytes.Buffer
	if code := run(strings.NewReader(full), &out, &stderr); code != 0 || out.Len() == 0 || stderr.Len() != 0 {
		t.Fatalf("64 KiB: exit %d: %s", code, stderr.String())
	}
	for name, input := range map[string]string{
		"invalid":   "{",
		"duplicate": strings.Replace(raw, `"minutes":`, `"minutes":10,"minutes":`, 1),
		"multiple":  raw + raw,
		"oversize":  full + " ",
	} {
		t.Run(name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			if code := run(strings.NewReader(input), &out, &stderr); code == 0 || out.Len() != 0 || stderr.Len() == 0 {
				t.Fatalf("exit %d, stdout %d bytes, stderr %d bytes", code, out.Len(), stderr.Len())
			}
		})
	}
}
