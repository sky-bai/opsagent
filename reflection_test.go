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

func reflectOutput(t *testing.T, rt http.RoundTripper, args ...string) reflection {
	t.Helper()
	var out bytes.Buffer
	if err := builtins.reflectCLI(context.Background(), args, &out, rt); err != nil {
		t.Fatal(err)
	}
	var r reflection
	if json.Unmarshal(out.Bytes(), &r) != nil || strings.Contains(out.String(), lessonFakeKey) {
		t.Fatal("输出或脱敏错误")
	}
	return r
}

func TestReflectionEvidence(t *testing.T) {
	base := rcaOutput(t, nil)
	for _, tc := range []struct{ probe, verdict, primary string }{
		{"none", "need_evidence", "hold"}, {"burst", "revise", "burst"}, {"hold", "keep", "hold"}, {"mixed", "need_evidence", "hold"},
	} {
		r := reflectOutput(t, nil, "-probe", tc.probe)
		if !reflect.DeepEqual(base, r.Draft) || r.Critique.Verdict != tc.verdict || r.Final.Primary != tc.primary || r.Requests != 0 || r.Conclusion != "尚未确认根因" {
			t.Fatal(tc, r)
		}
		if tc.primary == "burst" && (r.Final.Incident != "" || r.Final.Counter != "" || r.Final.Alternative != "hold" || !strings.Contains(r.Next, "在途请求")) {
			t.Fatal(r.Final)
		}
		if tc.primary == "hold" && r.Final.Incident != "incident-007" {
			t.Fatal(r.Final)
		}
		t.Log(tc.probe, r.Draft.Priority.Primary, r.Critique.Verdict, r.Final.Primary)
	}
	var out bytes.Buffer
	if err := cli(context.Background(), []string{"reflect"}, &out); err != nil || !strings.Contains(out.String(), "need_evidence") {
		t.Fatal(err)
	}
}

const revision = `{"verdict":"revise","primary":"burst","challenge":"history"}`

func TestReflectionSecondPass(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	calls := 0
	r := reflectOutput(t, cloudTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		raw, err := io.ReadAll(req.Body)
		if err != nil || req.URL.String() != ollamaCloud.endpoint || req.Header.Get("Authorization") != "Bearer "+lessonFakeKey || bytes.Contains(raw, []byte(lessonFakeKey)) || bytes.Contains(raw, []byte("incident-008")) {
			t.Fatal("请求范围或凭据错误")
		}
		switch calls {
		case 1:
			if bytes.Contains(raw, []byte("synthetic_probe")) || bytes.Contains(raw, []byte("hold_p95_ms")) {
				t.Fatal("提前向初稿泄露了补充观测")
			}
			return cloudResponse(200, ollamaFixture(holdReply)), nil
		case 2:
			var body struct{ Messages []chatMessage }
			var data struct {
				Draft      rcaChoice         `json:"draft"`
				Probe      *poolProbe        `json:"synthetic_probe"`
				Challenges map[string]string `json:"challenges"`
			}
			if json.Unmarshal(raw, &body) != nil || len(body.Messages) != 2 || json.Unmarshal([]byte(body.Messages[1].Content), &data) != nil ||
				data.Draft.Primary != "hold" || data.Probe == nil || data.Probe.Current.Peak != 800 || data.Challenges["history"] == "" {
				t.Fatal("复核输入不完整")
			}
			return cloudResponse(200, ollamaFixture(revision)), nil
		default:
			t.Fatal("多余请求")
		}
		return nil, nil
	}), "-live", "-probe", "burst")
	if calls != 2 || r.Requests != 2 || r.Tokens != 378 || r.Reviewer != "model" || r.Draft.Source != "model" || r.Draft.Priority.Primary != "hold" || r.Final.Primary != "burst" || r.Final.Incident != "" || r.Fallback != "" || r.Usage == nil || r.Incomplete {
		t.Fatal(r)
	}
}

func TestReflectionGuard(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	for _, raw := range []string{
		revision,
		`{"verdict":"keep","primary":"hold","challenge":"history"}`,
		`{"verdict":"need_evidence","primary":"hold","challenge":"fake"}`,
		`{"verdict":"need_evidence","primary":"hold","challenge":"shared","confirmed":"yes"}`,
		`{"verdict":"need_evidence","primary":"hold","challenge":"shared","challenge":"counter"}`,
		lessonFakeKey,
	} {
		calls := 0
		r := reflectOutput(t, cloudTransport(func(*http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return cloudResponse(200, ollamaFixture(holdReply)), nil
			}
			return cloudResponse(200, ollamaFixture(raw)), nil
		}), "-live")
		if calls != 2 || r.Critique.Verdict != "need_evidence" || r.Fallback != "invalid" || r.Final.Primary != "hold" || r.Reviewer != "rules" || r.Tokens != 378 {
			t.Fatal(r)
		}
	}
}
func TestReflectionBudget(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	ok := ollamaFixture(holdReply)
	for _, tc := range []struct {
		body, reason string
		total        uint64
		unknown      bool
	}{
		{strings.Replace(ok, `,"eval_count":7`, "", 1), "usage_unknown", 0, true},
		{strings.Replace(ok, `"prompt_eval_count":182`, `"prompt_eval_count":1193`, 1), "token_limit", 1200, false},
		{ollamaFixture("bad"), "draft_failed", 189, false},
	} {
		calls := 0
		r := reflectOutput(t, cloudTransport(func(*http.Request) (*http.Response, error) { calls++; return cloudResponse(200, tc.body), nil }), "-live")
		if calls != 1 || r.Requests != 1 || r.Fallback != tc.reason || r.Incomplete != tc.unknown || r.Tokens != tc.total || r.Reviewer != "rules" {
			t.Fatal(tc, r)
		}
	}
	calls := 0
	r := reflectOutput(t, cloudTransport(func(*http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return cloudResponse(200, ollamaFixture(burstReply)), nil
		}
		return nil, context.DeadlineExceeded
	}), "-live", "-probe", "hold")
	if calls != 2 || r.Fallback != "timeout" || !r.Incomplete || r.Tokens != 189 || r.Draft.Priority.Primary != "burst" || r.Final.Primary != "hold" || r.Final.Incident != "incident-007" || r.Reviewer != "rules" {
		t.Fatal(r)
	}
}
func TestReflectionScope(t *testing.T) {
	deny := cloudTransport(func(*http.Request) (*http.Response, error) { t.Fatal("意外联网"); return nil, nil })
	for _, name := range []string{"missing", "quiet"} {
		r := reflectOutput(t, deny, "-case", name, "-live")
		if r.Final != nil || r.Critique.Verdict != "skip" || r.Requests != 0 {
			t.Fatal(r)
		}
	}
	if r := reflectOutput(t, deny, "-case", "network"); r.Critique.Verdict != "skip" || r.Final.Primary != "network" {
		t.Fatal(r)
	}
	if r := reflectOutput(t, deny, "-case", "mq"); r.Critique.Verdict != "need_evidence" || r.Final.Primary != "retry" {
		t.Fatal(r)
	}
	for _, args := range [][]string{{"-file", "private"}, {"-case", "mq", "-probe", "burst"}, {"-probe", "unknown"}, {"extra"}} {
		if builtins.reflectCLI(context.Background(), args, io.Discard, deny) == nil {
			t.Fatal(args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(builtins.reflectCLI(ctx, []string{"-live"}, io.Discard, deny), context.Canceled) {
		t.Fatal("取消未传播")
	}
}
