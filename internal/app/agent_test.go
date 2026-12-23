package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func sample(t *testing.T, name string) Snapshot {
	t.Helper()
	s, err := example(name)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestReplay(t *testing.T) {
	for _, tc := range []struct {
		name, route, missing string
		findings             int
	}{
		{"slow", "api host logs db sql", "", 1},
		{"errors", "api host logs network", "", 1},
		{"mq", "mq host logs", "", 2},
		{"network", "network host", "", 1},
		{"quiet", "api", "", 0},
		{"missing", "api host logs db sql", "logs db sql", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := Run(context.Background(), []string{"-case", tc.name, "-json"}, &out); err != nil {
				t.Fatal(err)
			}
			var r Report
			if err := json.Unmarshal(out.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, o := range r.Evidence {
				names = append(names, o.Tool)
			}
			if strings.Join(names, " ") != tc.route || strings.Join(r.Missing, " ") != tc.missing || len(r.Findings) != tc.findings {
				t.Fatal(r.String())
			}
			for _, f := range r.Findings {
				if len(f.Sources) == 0 || f.Verify == "" {
					t.Fatal(f)
				}
				for _, tool := range f.Sources {
					if len(r.Evidence.get(tool).Signals) == 0 {
						t.Fatalf("unsupported %s", tool)
					}
				}
			}
		})
	}
}

func TestChangedEvidenceChangesRoute(t *testing.T) {
	s := sample(t, "slow")
	s.Signals["logs"]["pool_timeouts"] = 0
	s.Signals["db"]["wait_ms"] = 0
	h, err := run(context.Background(), s.plan(), s.read, nil)
	if err != nil || !h.has("sql", "慢 SQL 增多") || len(report(s, h).Findings) != 1 || !slices.Equal(report(s, h).Findings[0].Sources, []string{"sql"}) {
		t.Fatal(h, err)
	}
	s.Signals["api"]["p95_ms"] = 130
	h, err = run(context.Background(), s.plan(), s.read, nil)
	if err != nil || len(h) != 1 || len(report(s, h).Findings) != 0 {
		t.Fatal(h, err)
	}
	delete(s.Signals, "api")
	h, err = run(context.Background(), s.plan(), s.read, nil)
	if err != nil || !slices.Equal(report(s, h).Missing, []string{"api"}) {
		t.Fatal(h, err)
	}
}

func TestLimits(t *testing.T) {
	s := sample(t, "slow")
	for _, name := range []string{"api", "finish", "restart", ""} {
		h, err := run(context.Background(), s.plan(), s.read, func(context.Context, History, []string) (string, error) { return name, nil })
		if err == nil || len(h) != 1 {
			t.Fatalf("accepted invalid next %q", name)
		}
	}
	all := func(_ context.Context, _ History, x []string) (string, error) { return x[len(x)-1], nil }
	h, err := run(context.Background(), s.plan(), s.read, all)
	if err != nil || len(h) != 7 || h.get("redis").Tool != "" || h.get("mysql").Tool != "" {
		t.Fatal(h, err)
	}
	withRedis := sample(t, "redis")
	h, err = run(context.Background(), withRedis.plan(), withRedis.read, all)
	if err != nil || len(h) != 8 || h.get("redis").Missing || h.get("mysql").Tool != "" {
		t.Fatal(h, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h, err = run(ctx, s.plan(), s.read, all)
	if len(h) > 0 || !errors.Is(err, context.Canceled) {
		t.Fatal(h, err)
	}
	if _, err = s.read("restart"); err == nil {
		t.Fatal("unexpected write tool")
	}
}

func TestSnapshot(t *testing.T) {
	b, err := snapshots.ReadFile("slow.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{"98", "null"}, {"98", "101"}, {"98", "-1"}, {"98", "98, \"in_use\": 1"}, {"98", "98, \"unknown\": 1"},
		{"\"cpu_pct\": 32,", ""}, {"\"db\":", "\"other\":"}, {"\"orders-api\"", "\"../foo\""}, {"10000", "1"},
	} {
		input := strings.Replace(string(b), pair[0], pair[1], 1)
		if _, err := load(strings.NewReader(input)); err == nil {
			t.Fatalf("accepted %v", pair)
		}
	}
	if _, err := load(strings.NewReader(string(b) + "{}")); err == nil {
		t.Fatal("trailing object")
	}
	if _, err := load(strings.NewReader(strings.Repeat(" ", 65537))); err == nil {
		t.Fatal("oversized input")
	}
}

func TestLocalOnly(t *testing.T) {
	for _, args := range [][]string{
		{"-file", exampleDir + "slow.json", "-model", "demo"},
		{"-file", exampleDir + "slow.json", "-case", "slow"},
		{"-tool", "api", "-model", "demo"},
		{"-case", "../real"},
	} {
		if Run(context.Background(), args, &bytes.Buffer{}) == nil {
			t.Fatal(args)
		}
	}
	var out bytes.Buffer
	if err := Run(context.Background(), []string{"-file", exampleDir + "slow.json", "-tool", "db", "-json"}, &out); err != nil {
		t.Fatal(err)
	}
	var r Report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || len(r.Evidence) != 1 || r.Evidence[0].Values["in_use"] != 98 || len(r.Findings) != 0 {
		t.Fatal(out.String())
	}
}

// 本机假服务检查请求体与轮次，不依赖真实模型或外网。
func TestModelLoop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string
			Stream   bool
			Messages []struct{ Content string }
			Format   struct {
				Properties struct{ Next struct{ Enum []string } }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != "demo" || body.Stream || len(body.Messages) != 2 {
			t.Error("invalid request")
			w.WriteHeader(400)
			return
		}
		var input struct {
			Observations History
			Allowed      []string
		}
		if err := json.Unmarshal([]byte(body.Messages[1].Content), &input); err != nil || !slices.Equal(input.Allowed, body.Format.Properties.Next.Enum) {
			t.Error("bad options")
			w.WriteHeader(400)
			return
		}
		next := "finish"
		if !slices.Contains(input.Allowed, "finish") {
			next = input.Allowed[len(input.Allowed)-1]
		}
		if len(input.Observations) == 1 && input.Observations.get("db").Tool != "" {
			t.Error("future result leaked")
		}
		fmt.Fprintf(w, `{"message":{"content":"{\"next\":\"%s\"}"}}`, next)
	}))
	defer srv.Close()
	s := sample(t, "slow")
	h, err := run(context.Background(), s.plan(), s.read, ollama("demo", srv.URL))
	if err != nil || len(h) != 5 || h[1].Tool != "sql" || len(report(s, h).Findings) != 1 {
		t.Fatal(h, err)
	}
}

func TestModelRefusesMalformedActions(t *testing.T) {
	for _, text := range []string{`{"next":"db","args":"other"}`, `{"next":"db","next":"logs"}`, "bad"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": text}})
		}))
		_, err := ollama("demo", srv.URL)(context.Background(), nil, []string{"db", "logs"})
		srv.Close()
		if err == nil {
			t.Fatal(text)
		}
	}
}

// Go 在被测试的包目录中运行测试。仅磁盘读取场景使用这个路径。
const exampleDir = "../../examples/"
