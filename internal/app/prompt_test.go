package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// 仅检查发给模型的请求。模拟响应不能证明模型会选对工具。
type promptCapture struct {
	messages []chatMessage
}

func (c *promptCapture) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	var req struct{ Messages []chatMessage }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return nil, err
	}
	c.messages = req.Messages
	body := `{"message":{"content":"{\"next\":\"host\"}"},"done":true}`
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestPromptPreview(t *testing.T) {
	ctx := context.Background()
	s := sample(t, "slow")
	var a []chatMessage
	for _, variant := range []string{"A", "B"} {
		var out bytes.Buffer
		if err := Run(ctx, []string{"-case", "slow", "-after", "api,logs", "-prompt", variant}, &out); err != nil {
			t.Fatal(err)
		}
		var preview struct{ Messages []chatMessage }
		if err := json.Unmarshal(out.Bytes(), &preview); err != nil || len(preview.Messages) != 2 {
			t.Fatal(err, out.String())
		}
		c := &promptCapture{}
		query := builtins.queryWithPrompt("demo", localChat, variant, c)
		step, err := replayNext(ctx, s, []string{"api", "logs"}, newAlertPlanner(query))
		m := preview.Messages
		if err != nil || step.Source != "model" || len(c.messages) != 2 || c.messages[0] != m[0] || c.messages[1] != m[1] {
			t.Fatal("预览和真实请求体中的消息不相同", err)
		}
		if variant == "A" {
			a = m
			if strings.Contains(a[0].Content, poolHint) || !strings.Contains(a[1].Content, `"pool_timeouts":86`) || strings.Contains(a[1].Content, "wait_ms") {
				t.Fatal(a)
			}
		} else if m[1] != a[1] || m[0].Content != strings.Replace(a[0].Content, "仅输出", poolHint+"仅输出", 1) {
			t.Fatal("候选版只能多一句指引")
		}
	}
}

func TestPromptScope(t *testing.T) {
	for _, args := range [][]string{
		{"-prompt", "B"}, {"-prompt", "X", "-after", "api"},
		{"-serve", "-prompt", "A"}, {"-file", exampleDir + "slow.json", "-after", "api", "-prompt", "B"},
	} {
		if err := Run(context.Background(), args, io.Discard); err == nil {
			t.Fatal(args)
		}
	}
	for _, name := range []string{"quiet", "network"} {
		var out bytes.Buffer
		if err := Run(context.Background(), []string{"-case", name, "-after", sample(t, name).Entry, "-prompt", "B"}, &out); err != nil || !strings.Contains(out.String(), `"messages": []`) {
			t.Fatal(err, out.String())
		}
	}
}
