package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFleetCloudContract(t *testing.T) {
	messages := []chatMessage{{"system", "Respond in JSON"}, {"user", `{"counts":[1,0]}`}}
	const answer = `{"candidate":"s1"}`
	calls := 0
	rt := cloudTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodPost || r.URL.String() != "https://ollama.com/api/chat" ||
			r.Header.Get("Authorization") != "Bearer "+lessonFakeKey || r.Header.Get("Content-Type") != "application/json" {
			t.Fatal("unexpected cloud endpoint or headers")
		}
		if dl, ok := r.Context().Deadline(); !ok || time.Until(dl) <= 0 || time.Until(dl) > 60*time.Second {
			t.Fatal("missing or unbounded request deadline")
		}
		var sent struct {
			Model    string
			Messages []chatMessage
			Stream   *bool
			Think    string
			Options  map[string]int
		}
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if dec.Decode(&sent) != nil || dec.Decode(new(any)) != io.EOF || sent.Model != "deepseek-v4.1-flash:1214" ||
			sent.Stream == nil || *sent.Stream || sent.Think != "max" || !slices.Equal(messages, sent.Messages) ||
			len(sent.Options) != 2 || sent.Options["temperature"] != 0 || sent.Options["num_predict"] != 8192 {
			t.Fatal("unexpected request body")
		}
		return cloudResponse(200, ollamaFixture(answer)), nil
	})
	got, usage, code := requestFleetCloud(context.Background(), messages, lessonFakeKey, rt)
	if calls != 1 || code != "" || got != answer || usage == nil || *usage != (cloudUsage{Prompt: 182, Completion: 7, Total: 189}) {
		t.Fatal("wrong model result or usage")
	}
}

func TestFleetCloudNoRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	for _, tc := range []struct {
		ctx       context.Context
		key, want string
	}{
		{ctx, lessonFakeKey, "cancelled"},
		{expired, lessonFakeKey, "timeout"},
		{context.Background(), "", "auth"},
		{context.Background(), "invalid\nkey", "auth"},
	} {
		got, usage, code := requestFleetCloud(tc.ctx, []chatMessage{{"user", "{}"}}, tc.key, cloudTransport(func(*http.Request) (*http.Response, error) {
			t.Fatal("unexpected request")
			return nil, nil
		}))
		if got != "" || usage != nil || code != tc.want {
			t.Fatalf("unexpected result for %s", tc.want)
		}
	}
}

func TestFleetCloudBoundedFailures(t *testing.T) {
	valid := ollamaFixture(`{"candidate":"s1"}`)
	for _, tc := range []struct {
		status     int
		body, want string
		total      int
	}{
		{0, "", "timeout", 0},
		{-1, "", "unavailable", 0},
		{307, lessonFakeKey, "unavailable", 0},
		{401, lessonFakeKey, "auth", 0},
		{429, lessonFakeKey, "rate_limit", 0},
		{200, strings.Repeat(" ", 65536) + valid, "response_size", 0},
		{200, lessonFakeKey, "envelope", 0},
		{200, ollamaFixture(lessonFakeKey), "invalid", 189},
		{200, strings.Replace(valid, "stop", "length", 1), "truncated", 189},
		{200, strings.Replace(valid, `"role"`, `"tool_calls":[{}],"role"`, 1), "tool_call", 189},
		{200, strings.Replace(valid, `"eval_count":7`, `"eval_count":8193`, 1), "output_limit", 8375},
		{200, strings.Replace(valid, `,"eval_count":7`, "", 1), "", 0},
	} {
		calls := 0
		rt := cloudTransport(func(*http.Request) (*http.Response, error) {
			calls++
			switch tc.status {
			case 0:
				return nil, context.DeadlineExceeded
			case -1:
				return nil, errors.New(lessonFakeKey)
			}
			res := cloudResponse(tc.status, tc.body)
			res.Header.Set("Location", "https://example.invalid/")
			return res, nil
		})
		got, usage, code := requestFleetCloud(context.Background(), []chatMessage{{"user", "{}"}}, lessonFakeKey, rt)
		if calls != 1 || code != tc.want || code != "" && got != "" || code == "" && got != `{"candidate":"s1"}` ||
			(usage == nil) != (tc.total == 0) || usage != nil && usage.Total != tc.total {
			t.Fatalf("bad fallback, retry, or usage for %s", tc.want)
		}
	}
}
