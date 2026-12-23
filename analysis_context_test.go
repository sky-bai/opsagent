package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func contextOutput(t *testing.T, args ...string) contextComparison {
	t.Helper()
	var out bytes.Buffer
	if err := cli(context.Background(), append([]string{"context"}, args...), &out); err != nil {
		t.Fatal(err)
	}
	var c contextComparison
	if err := json.Unmarshal(out.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// 独立解析两份消息。只允许删除候选的 verify，任何其他字段或值的变化都要被发现。
func TestAnalysisContextProjection(t *testing.T) {
	report := contextOutput(t, "-messages")
	brief := contextOutput(t)
	if report.Cases != 8 || report.Skipped != 2 || len(report.Rows) != 11 {
		t.Fatal(report.Cases, report.Skipped, len(report.Rows))
	}
	var full, short, drafts, reviews int
	for i, row := range report.Rows {
		if len(row.Full) != 2 || len(row.Compact) != 2 || row.Full[0] != row.Compact[0] || row.Full[0].Role != "system" || row.Full[1].Role != "user" || row.Compact[1].Role != "user" {
			t.Fatal(i)
		}
		var a, b map[string]any
		if json.Unmarshal([]byte(row.Full[1].Content), &a) != nil || json.Unmarshal([]byte(row.Compact[1].Content), &b) != nil {
			t.Fatal(i)
		}
		input := a
		switch row.Stage {
		case "draft":
			drafts++
			if _, ok := a["synthetic_probe"]; ok {
				t.Fatal("初稿不应看到模拟观测")
			}
		case "review":
			reviews++
			input = a["analysis"].(map[string]any)
		default:
			t.Fatal(row.Stage)
		}
		for _, raw := range input["candidates"].([]any) {
			c := raw.(map[string]any)
			if step, ok := c["verify"].(string); !ok || step == "" {
				t.Fatal(i, "缺少原始验证步骤")
			}
			delete(c, "verify")
		}
		if !reflect.DeepEqual(a, b) {
			t.Fatal(i, "出现非预期差异")
		}
		f := len(row.Full[0].Content) + len(row.Full[1].Content)
		s := len(row.Compact[0].Content) + len(row.Compact[1].Content)
		if f <= s || f != row.FullBytes || s != row.CompactBytes {
			t.Fatal(i, f, s)
		}
		full += f
		short += s
		report.Rows[i].Full, report.Rows[i].Compact = nil, nil
	}
	if drafts != 6 || reviews != 5 || full != report.FullBytes || short != report.CompactBytes || full-short != report.Saved || !reflect.DeepEqual(report, brief) {
		t.Fatal(report)
	}
	t.Log(full, short, report.Saved)
}

func TestAnalysisContextCloudFixture(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	preview := contextOutput(t, "-messages")
	for _, compact := range []bool{false, true} {
		calls := 0
		rt := cloudTransport(func(req *http.Request) (*http.Response, error) {
			if calls >= 2 {
				t.Fatal("多余请求")
			}
			var body struct{ Messages []chatMessage }
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			row := preview.Rows[calls]
			expected := row.Full
			if compact {
				expected = row.Compact
			}
			if !reflect.DeepEqual(body.Messages, expected) {
				t.Fatal("实际消息与离线预览不一致", calls)
			}
			calls++
			if calls == 1 {
				return cloudResponse(200, ollamaFixture(holdReply)), nil
			}
			return cloudResponse(200, ollamaFixture(revision)), nil
		})
		args := []string{"-probe", "burst", "-live"}
		if compact {
			args = append(args, "-compact")
		}
		r := reflectOutput(t, rt, args...)
		if calls != 2 || r.Reviewer != "model" || r.Final.Primary != "burst" || r.Final.Incident != "" || !strings.Contains(r.Next, "在途请求") || r.Draft.Input.Candidates[0].Verify == "" || r.Draft.Next == "" {
			t.Fatal(r)
		}
		calls = 0
		d := rcaOutput(t, rt, args[2:]...)
		if calls != 1 || d.Source != "model" || d.Next == "" {
			t.Fatal(d)
		}
	}
}

func TestAnalysisContextFlags(t *testing.T) {
	for _, args := range [][]string{{"context", "-live"}, {"context", "-file", "private"}, {"context", "extra"}, {"rca", "-compact"}, {"reflect", "-compact"}} {
		if cli(context.Background(), args, io.Discard) == nil {
			t.Fatal(args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(cli(ctx, []string{"context"}, io.Discard), context.Canceled) {
		t.Fatal("未响应取消")
	}
}
