package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// 只有显式提供本机模型名才执行。通过真实服务入口投递内置虚构样例。
func TestPlannerLive(t *testing.T) {
	model := os.Getenv("OPSAGENT_LIVE_MODEL")
	if model == "" {
		t.Skip("设置 OPSAGENT_LIVE_MODEL 后验证本机模型")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	r, w := io.Pipe()
	exited := make(chan error, 1)
	go func() {
		err := cli(ctx, []string{"-serve", "-port", "0", "-alert-model", model}, w)
		w.Close()
		exited <- err
	}()
	defer func() {
		cancel()
		r.Close()
		if err := <-exited; err != nil {
			t.Error(err)
		}
	}()
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	endpoint := strings.TrimSpace(strings.TrimPrefix(line, "OpsAgent "))
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") {
		t.Fatal(endpoint)
	}
	client := &http.Client{Timeout: 6 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	for _, name := range []string{"slow", "errors", "mysql-lock", "mq", "quiet"} {
		s := sample(t, name)
		base, err := diagnose(ctx, s, nil)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/v1/alerts", bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Environment", "lab")
		req.Header.Set("X-Alert-Rule", "demo")
		req.Header.Set("X-Event-ID", name)
		req.Header.Set("Content-Type", "application/json")
		started := time.Now()
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var got alertResult
		err = json.NewDecoder(res.Body).Decode(&got)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || got.State != succeeded {
			t.Fatalf("%s %d %v %s", name, res.StatusCode, err, got.State)
		}
		decisions, _ := json.Marshal(got.Report.Decisions)
		t.Logf("%s 规则 %s，本次 %s，耗时 %v，决策 %s", name, routeOf(base), routeOf(got.Report), time.Since(started).Round(time.Millisecond), decisions)
		// 后续候选取决于实际读取顺序，例如 logs 可能解锁 network。
		want := 0
		for i := range got.Report.Evidence {
			if len(History(got.Report.Evidence[:i]).candidates(s.plan())) > 1 && want < maxModelCalls {
				want++
			}
		}
		if len(got.Report.Decisions) != want {
			t.Errorf("%s 预期 %d 次决策", name, want)
		}
		for _, d := range got.Report.Decisions {
			if d.Source != "model" || d.After >= len(got.Report.Evidence) || got.Report.Evidence[d.After].Tool != d.Next {
				t.Errorf("%s 未按模型选择执行，请检查本机模型和预热状态", name)
			}
		}
	}
}

func routeOf(report Report) string {
	var names []string
	for _, o := range report.Evidence {
		names = append(names, o.Tool)
	}
	return strings.Join(names, " → ")
}
