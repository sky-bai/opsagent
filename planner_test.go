package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPlannerAlert(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var req struct {
			Messages []struct{ Content string }
			Model    string
		}
		body, _ := io.ReadAll(r.Body)
		if json.Unmarshal(body, &req) != nil || len(req.Messages) != 2 || req.Model != "demo" {
			t.Error("请求结构错误")
			w.WriteHeader(400)
			return
		}
		for _, bad := range []string{"orders-api", "external-event", "2026-01-08", "2750", "pool_timeouts", "Authorization"} {
			if strings.Contains(string(body), bad) {
				t.Errorf("透传未授权信息 %s", bad)
			}
		}
		var in struct {
			Observations History
			Allowed      []string
		}
		if json.Unmarshal([]byte(req.Messages[1].Content), &in) != nil {
			t.Error("无法解析模型输入")
		}
		if n == 1 {
			if len(in.Observations) != 1 || in.Observations[0].Tool != "api" || !slices.Equal(in.Allowed, []string{"host", "logs", "db", "sql"}) {
				t.Error(in)
			}
		} else if n == 2 {
			if len(in.Observations) != 2 || !in.Observations.has("db", "连接池等待") || slices.Contains(in.Allowed, "db") {
				t.Error(in)
			}
		} else {
			t.Error("超出决策次数")
		}
		action := "db"
		if n == 2 {
			action = "sql"
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": `{"next":"` + action + `"}`}, "prompt_eval_count": 100, "eval_count": 6, "done": true})
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "demo.db")
	p := newAlertPlanner(builtins.ollamaQuery("demo", srv.URL))
	h, err := builtins.alertService(path, time.Now, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopLab(t, h) })
	raw := slowBody(t)
	response := httptest.NewRecorder()
	h.ServeHTTP(response, alertRequest(raw, "external-event"))
	var got alertResult
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &got) != nil || got.Report.Planner != "本机模型与规则" || got.State != succeeded {
		t.Fatal(response.Code, response.Body)
	}
	if calls.Load() != 2 || routeOf(got.Report) != "api → db → sql → host → logs" || len(got.Report.Decisions) != 2 || got.Report.Decisions[1].PromptTokens != 100 || got.Report.Decisions[1].OutputTokens != 6 {
		t.Fatal(got)
	}
	for i, d := range got.Report.Decisions {
		if d.Source != "model" || d.Next != got.Report.Evidence[i+1].Tool || !slices.Contains(d.Allowed, d.Next) {
			t.Fatal(d)
		}
	}
	if dup := receipt(t, asyncAlert(h, raw, "duplicate"), 200, true); dup.TaskID != got.TaskID {
		t.Fatal(dup)
	}
	var trace []taskEvent
	observeGET(t, h, "/v1/tasks/"+got.TaskID+"/trace", 200, &trace)
	if len(trace) < 5 || trace[3].Event != "decision" || trace[3].Tool != "db" || trace[3].Result != "model" || trace[4].Event != "tool" {
		t.Fatal(trace)
	}
	expectMetrics(t, observeGET(t, h, "/metrics", 200, nil), `opsagent_planner_decisions_total{result="model"} 2`, `opsagent_tool_reads_total{tool="db",result="ok"} 1`)
	w := httptest.NewRecorder()
	req := alertRequest(raw, "manual")
	req.URL.Path = "/v1/diagnose"
	h.ServeHTTP(w, req)
	if w.Code != 200 || strings.Contains(w.Body.String(), "decisions") || calls.Load() != 2 {
		t.Fatal(w.Code, calls.Load())
	}
	stopLab(t, h)
	again := openLab(t, builtins, path, time.Now)
	after := taskStatus(t, again, got.TaskID, succeeded)
	if !reflect.DeepEqual(after.Report, &got.Report) {
		t.Fatal(after)
	}
	t.Log("模拟模型按已读证据选 db → sql，决策与工具事件分开计数。重复投递和手动诊断未再次调用，重启后仍能查到决策")
}

func TestPlannerFallback(t *testing.T) {
	s := sample(t, "slow")
	for _, tc := range []struct{ name, reply, reason string }{
		{"out_of_scope", `{"next":"restart-private"}`, "invalid"},
		{"early_finish", `{"next":"finish"}`, "invalid"},
		{"bad_fields", `{"next":"db","args":"private"}`, "invalid"},
		{"malformed", `garbage`, "invalid"},
		{"unavailable", "", "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.reply == "" {
					w.WriteHeader(503)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": tc.reply}, "prompt_eval_count": 90, "eval_count": 8})
			}))
			defer srv.Close()
			p := newAlertPlanner(builtins.ollamaQuery("demo", srv.URL))
			got, err := diagnosePlannedAlert(context.Background(), s, 1, s.read, p)
			if err != nil || calls.Load() != 1 || len(got.Decisions) != 1 || got.Decisions[0].Fallback != tc.reason || got.Decisions[0].Source != "rules" || routeOf(got) != "api → host → logs → db → sql" || len(got.Unavailable) != 0 {
				t.Fatal(got, err)
			}
			if tc.reply != "" && (got.Decisions[0].PromptTokens != 90 || got.Decisions[0].OutputTokens != 8) {
				t.Fatal("解析失败也要保留模型服务已报告的用量")
			}
			b, _ := json.Marshal(got)
			if strings.Contains(string(b), "private") {
				t.Fatal("泄露模型原文")
			}
		})
	}
}

func TestPlannerLimits(t *testing.T) {
	s := sample(t, "slow")
	var calls atomic.Int32
	p := newAlertPlanner(func(ctx context.Context, h History, options []string) (modelChoice, error) {
		calls.Add(1)
		<-ctx.Done()
		return modelChoice{}, ctx.Err()
	})
	p.timeout = 10 * time.Millisecond
	r, err := diagnosePlannedAlert(context.Background(), s, 1, s.read, p)
	if err != nil || len(r.Decisions) != 1 || r.Decisions[0].Fallback != "timeout" {
		t.Fatal(err, r)
	}
	short, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	r, err = diagnosePlannedAlert(short, s, 1, s.read, p)
	if err != nil || len(r.Decisions) != 1 || r.Decisions[0].Fallback != "budget" {
		t.Fatal(err, r)
	}
	cancel()
	if _, err := diagnosePlannedAlert(short, s, 1, s.read, p); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, n := range []int{2, 3} {
		r, err := diagnosePlannedAlert(context.Background(), s, n, s.read, p)
		if err != nil || len(r.Decisions) != 0 || r.Planner != "离线规则" {
			t.Fatal(r, err)
		}
	}
	quiet := sample(t, "quiet")
	r, err = diagnosePlannedAlert(context.Background(), quiet, 1, quiet.read, p)
	if err != nil || len(r.Decisions) != 0 || calls.Load() != 1 {
		t.Fatal(err, r, calls.Load())
	}
}

func TestPlannerBusy(t *testing.T) {
	s := sample(t, "slow")
	entered := make(chan struct{}, 1)
	gate := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	p := newAlertPlanner(func(ctx context.Context, h History, options []string) (modelChoice, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-gate:
			return modelChoice{Next: options[0]}, nil
		case <-ctx.Done():
			return modelChoice{}, ctx.Err()
		}
	})
	done := make(chan error, 1)
	go func() { _, err := diagnosePlannedAlert(ctx, s, 1, s.read, p); done <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	r, err := diagnosePlannedAlert(ctx, s, 1, s.read, p)
	close(gate)
	if err != nil || len(r.Decisions) != 1 || r.Decisions[0].Fallback != "busy" {
		t.Fatal(err, r)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestPlannerFlags(t *testing.T) {
	for _, args := range [][]string{{"-alert-model", "demo"}, {"-serve", "-alert-model", " "}, {"-serve", "-alert-model", "demo:cloud"}, {"-serve", "-model", "demo"}} {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := cli(ctx, args, io.Discard); err == nil {
			t.Fatal(args)
		}
	}
}
