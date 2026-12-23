package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"
)

func TestReplayCLI(t *testing.T) {
	for _, tc := range []struct {
		name, prefix, next string
		allowed            []string
	}{
		{"slow", "api", "host", []string{"host", "logs", "db", "sql"}},
		{"slow", "api,logs", "host", []string{"host", "db", "sql"}},
		{"errors", "api,logs", "host", []string{"host", "network"}},
		{"errors", "api,logs,network", "host", []string{"host"}},
		{"quiet", "api", "finish", []string{}},
	} {
		var out bytes.Buffer
		if err := Run(context.Background(), []string{"-case", tc.name, "-after", tc.prefix}, &out); err != nil {
			t.Fatal(err)
		}
		var step replayStep
		if json.Unmarshal(out.Bytes(), &step) != nil || step.Source != "rules" || step.Next != tc.next || step.Allowed == nil || !slices.Equal(step.Allowed, tc.allowed) || len(step.Observations) != step.After || step.Observations.get(step.Next).Tool != "" {
			t.Fatal(out.String())
		}
	}
	for _, args := range [][]string{
		{"-after", ""}, {"-after", "logs"}, {"-after", "api,api"}, {"-after", "api,finish"},
		{"-case", "errors", "-after", "api,network"}, {"-case", "quiet", "-after", "api,logs"},
		{"-after", "api", "-tool", "db"}, {"-after", "api", "-list"}, {"-after", "api", "-tools"},
		{"-after", "api", "-serve"}, {"-after", "api", "-model", "demo:cloud"},
		{"-after", "api", "-model", "demo", "-file", exampleDir + "slow.json"},
	} {
		var out bytes.Buffer
		if err := Run(context.Background(), args, &out); err == nil || out.Len() != 0 {
			t.Fatal(args, out.String())
		}
	}
}

// 只改变一项原始指标。信号由工具重新生成，无需手写给模型的结论。
func TestReplayEvidence(t *testing.T) {
	ctx := context.Background()
	prefix := []string{"api", "logs"}
	for _, n := range []int{0, 86} {
		s := sample(t, "slow")
		s.Signals["logs"]["pool_timeouts"] = n
		// 未读组故意放入非法值，一旦提前执行就会报错。
		s.Signals["db"]["capacity"] = 0
		calls := 0
		p := newAlertPlanner(func(_ context.Context, h History, options []string) (modelChoice, error) {
			calls++
			if len(h) != 2 || h[0].Tool != "api" || h[1].Tool != "logs" || h[1].Values["pool_timeouts"] != n || !slices.Equal(options, []string{"host", "db", "sql"}) {
				t.Fatal(h, options)
			}
			// 可控的替身，验证观测确实会传给下一轮。
			if h.has("logs", "等待连接超时") {
				return modelChoice{Next: "db"}, nil
			}
			return modelChoice{Next: "host"}, nil
		})
		got, err := replayNext(ctx, s, prefix, p)
		want := "host"
		if n > 0 {
			want = "db"
		}
		if err != nil || calls != 1 || got.Next != want || got.Source != "model" {
			t.Fatal(got, err, calls)
		}
		t.Logf("模拟选择器，pool_timeouts=%d，候选 %v，建议 %s", n, got.Allowed, got.Next)
	}
	for _, n := range []int{0, 295} {
		s := sample(t, "errors")
		s.Signals["logs"]["upstream_errors"] = n
		got, err := replayNext(ctx, s, prefix, nil)
		want := []string{"host"}
		if n > 0 {
			want = append(want, "network")
		}
		if err != nil || !slices.Equal(got.Allowed, want) {
			t.Fatal(got, err)
		}
		t.Logf("Go 规则，upstream_errors=%d，候选 %v，建议 %s", n, got.Allowed, got.Next)
	}
}

func TestReplayBounds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	p := newAlertPlanner(func(context.Context, History, []string) (modelChoice, error) {
		calls++
		return modelChoice{Next: "restart"}, nil
	})
	for _, name := range []string{"quiet", "network"} {
		s := sample(t, name)
		if _, err := replayNext(ctx, s, []string{s.Entry}, p); err != nil || calls != 0 {
			t.Fatal(name, err, calls)
		}
	}
	s := sample(t, "missing")
	got, err := replayNext(ctx, s, []string{"api", "logs"}, p)
	if err != nil || !got.Observations[1].Missing || got.Next != "host" || got.Source != "rules" || got.Fallback != "invalid" || calls != 1 {
		t.Fatal(got, err)
	}
	cancel()
	if _, err := replayNext(ctx, s, []string{"api"}, p); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal(err, calls)
	}
}

// 两次都由人固定 api → logs，真实模型各选一次。选择是否相同由实际输出回答。
func TestReplayLive(t *testing.T) {
	model := os.Getenv("OPSAGENT_LIVE_MODEL")
	if model == "" {
		t.Skip("设置 OPSAGENT_LIVE_MODEL 后验证本机模型")
	}
	p, err := builtins.localPlanner(model)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 86} {
		s := sample(t, "slow")
		s.Signals["logs"]["pool_timeouts"] = n
		step, err := replayNext(context.Background(), s, []string{"api", "logs"}, p)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s，pool_timeouts=%d，信号 %v，候选 %v，建议 %s，来源 %s，回退 %q，输入 %d，输出 %d", model, n, step.Observations[1].Signals, step.Allowed, step.Next, step.Source, step.Fallback, step.PromptTokens, step.OutputTokens)
		if step.Source != "model" || !slices.Equal(step.Allowed, []string{"host", "db", "sql"}) || !slices.Contains(step.Allowed, step.Next) {
			t.Error("未得到候选集内的真实模型选择，请检查本地服务与预热状态")
		}
	}
}
