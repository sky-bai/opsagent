package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sky-bai/opsagent/pkg/notify"
)

func newTestMonitor(t *testing.T) *monitor {
	t.Helper()
	j, err := openJournal("", "demo", true, false)
	if err != nil {
		t.Fatal(err)
	}
	return &monitor{reg: builtins, journal: j, cfg: monitorConfig{demo: true, service: "private-service", sources: []string{"api", "mysql", "redis"}, cooldown: time.Minute, budget: 1}}
}

func stepMonitor(t *testing.T, m *monitor, now time.Time, round int) incident {
	t.Helper()
	samples, missing := demoSamples(now, round)
	for i := range samples {
		samples[i].Service = m.cfg.service
	}
	e, err := m.evaluate(context.Background(), now, samples, missing)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestMonitorTransitionsAndPrivacy(t *testing.T) {
	m := newTestMonitor(t)
	m.cfg.ai = true
	m.cfg.notify.Channel = "feishu"
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	calls, sent := 0, 0
	m.send = func(_ context.Context, _ notify.Config, msg string) error {
		sent++
		if !strings.Contains(msg, m.cfg.service) || strings.Contains(msg, lessonFakeKey) {
			t.Fatal("wrong notification")
		}
		return nil
	}
	m.transport = cloudTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		b, _ := io.ReadAll(r.Body)
		if bytes.Contains(b, []byte(m.cfg.service)) || bytes.Contains(b, []byte(lessonFakeKey)) || !bytes.Contains(b, []byte("lock_waiters")) || !bytes.Contains(b, []byte("hit_rate_pct")) || r.URL.String() != ollamaCloud.endpoint {
			t.Fatal("unexpected analysis request")
		}
		choice := `{"primary":"c2","evidence":"redis","alternative":"c1","incident_id":"","counter":""}`
		return cloudResponse(200, fmt.Sprintf(`{"message":{"role":"assistant","content":%q},"done":true,"done_reason":"stop","prompt_eval_count":55,"eval_count":22}`, choice)), nil
	})
	at := time.Now().UTC()
	if e := stepMonitor(t, m, at, 3); e.Changed || e.Status != "ok" || calls != 0 || sent != 0 {
		t.Fatal("quiet side effects")
	}
	e := stepMonitor(t, m, at, 0)
	if e.Status != "alert" || e.AIStatus != "selected" || e.AI == nil || e.AI.Sources[0] != "redis" || e.Alternative.Sources[0] != "mysql" || e.Usage.Total != 77 || sent != 1 {
		t.Fatalf("%+v", e)
	}
	if e = stepMonitor(t, m, at, 1); e.Changed || sent != 1 || calls != 1 {
		t.Fatal("duplicate")
	}
	if e = stepMonitor(t, m, at.Add(time.Second), 2); e.Status != "incomplete" || !e.Pending || sent != 1 {
		t.Fatal("data gap cleared the incident")
	}
	if e = stepMonitor(t, m, at.Add(2*time.Second), 3); e.Status != "recovered" || sent != 2 {
		t.Fatal("recovery missing")
	}
	if e = stepMonitor(t, m, at.Add(3*time.Second), 3); e.Changed || sent != 2 {
		t.Fatal("duplicate recovery")
	}
	if e = stepMonitor(t, m, at.Add(4*time.Second), 0); !e.Pending || sent != 2 {
		t.Fatal("cooldown")
	}
	if e = stepMonitor(t, m, at.Add(2*time.Minute), 0); e.Pending || e.AIStatus != "budget" || sent != 3 || calls != 1 {
		t.Fatal("pending alert/budget")
	}
	if e = stepMonitor(t, m, at.Add(4*time.Minute), 0); e.Changed || sent != 3 {
		t.Fatal("identical signal repeated after cooldown")
	}
}

func TestMonitorFailuresRetainRules(t *testing.T) {
	t.Setenv("OLLAMA_API_KEY", lessonFakeKey)
	for _, reply := range []string{"bad", `{"message":{"role":"assistant","content":"run arbitrary commands"},"done":true,"done_reason":"stop"}`} {
		m := newTestMonitor(t)
		m.cfg.ai = true
		m.cfg.notify.Channel = "wecom"
		m.send = func(context.Context, notify.Config, string) error { return errors.New("private-webhook") }
		m.transport = cloudTransport(func(*http.Request) (*http.Response, error) { return cloudResponse(200, reply), nil })
		e := stepMonitor(t, m, time.Now(), 0)
		raw, _ := json.Marshal(e)
		if e.AI != nil || len(e.Findings) != 3 || e.AIStatus != "fallback" || e.NotifyStatus != "failed" || bytes.Contains(raw, []byte("private-webhook")) || bytes.Contains(raw, []byte("arbitrary")) {
			t.Fatal("unsafe fallback")
		}
	}
}

func TestMonitorCLI(t *testing.T) {
	ctx := context.Background()
	t.Setenv("OLLAMA_API_KEY", "")
	t.Setenv("OPSAGENT_NOTIFY_WEBHOOK", "")
	t.Setenv("OPSAGENT_REDIS_ADDR", "")
	t.Setenv("OPSAGENT_ALIYUN_ACCESS_KEY_ID", "")
	for _, arg := range []string{"", "--demo --live", "--demo --ai", "--demo --notify wecom", "--demo --once --dashboard 8787", "--demo --every 1s", "--demo --history=",
		"--live --service lab --sources mysql,mysql", "--live --service lab --sources aliyun --plain-loopback", "--live --service lab --sources redis --ai", "--live --service lab --sources mysql --notify feishu", "--live --service lab --sources wrong", "--live --service lab --sources mysql --memory-limit-bytes 10", "--live --service lab --app-log file --window 1s", "--live --service wrong@ --sources redis"} {
		_, err := parseMonitor(ctx, strings.Fields(arg), io.Discard)
		if err == nil {
			t.Errorf("accepted %s", arg)
		}
	}
	var out bytes.Buffer
	err := Run(ctx, strings.Fields("monitor --live --service lab --once --sources redis,aliyun"), &out)
	var e incident
	if err == nil || json.Unmarshal(out.Bytes(), &e) != nil || e.Status != "incomplete" || len(e.Missing) != 2 {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	if err := Run(ctx, strings.Fields("monitor --demo --once"), &out); err != nil || !strings.Contains(out.String(), `"status":"alert"`) {
		t.Fatal(err)
	}
}

func TestMonitorLogsAndCloudEvidence(t *testing.T) {
	m := newTestMonitor(t)
	m.cfg = monitorConfig{service: "orders-api", route: "/orders/:id", nginx: "../../examples/nginx/timed.jsonl", app: "../../examples/incident/app.jsonl", window: 30 * time.Minute}
	end := time.Date(2026, 1, 8, 2, 0, 0, 0, time.UTC)
	samples := []sourceSample{{Service: "orders-api", Source: "aliyun", Start: end, End: end, Metrics: map[string]int{"cpu_pct": 90}}}
	for _, source := range []string{"api", "logs"} {
		s, err := m.readSource(context.Background(), source, end)
		if err != nil || !s.End.Equal(end) {
			t.Fatal(err)
		}
		if _, err := m.readSource(context.Background(), source, end.Add(time.Hour)); err == nil {
			t.Fatal("stale data")
		}
		samples = append(samples, s)
	}
	e, err := m.summarize(end, samples, nil)
	if err != nil || e.Status != "alert" || len(e.Findings) < 3 || samples[1].Metrics["p95_ms"] != 3200 {
		t.Fatal(err, e)
	}
}

func TestIncidentJournalAndDashboard(t *testing.T) {
	m := newTestMonitor(t)
	path := filepath.Join(t.TempDir(), "history.db")
	j, err := openJournal(path, "demo", true, false)
	if err != nil {
		t.Fatal(err)
	}
	m.journal = j
	now := time.Now().UTC()
	for i := 0; i < 110; i++ {
		stepMonitor(t, m, now.Add(time.Duration(i)*time.Second), 3*(i%2))
	}
	j.close()
	if _, err := openJournal(path, "other", false, false); err == nil {
		t.Fatal("scope")
	}
	j, err = openJournal(path, "demo", true, false)
	if err != nil {
		t.Fatal(err)
	}
	m.journal = j
	if stepMonitor(t, m, now.Add(120*time.Second), 3).Changed {
		t.Fatal("duplicate recovery after restart")
	}
	j.close()
	j, err = openJournal(path, "", false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer j.close()
	host := "127.0.0.1:8787"
	api := j.handler(host)
	for _, tc := range []struct {
		host, method, origin string
		code                 int
	}{{host, "GET", "", 200}, {"example.org", "GET", "", 403}, {host, "GET", "https://example.org", 403}, {host, "POST", "", 405}} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(tc.method, "http://"+tc.host+"/api/incidents", nil)
		r.Header.Set("Origin", tc.origin)
		api.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatal(w.Code)
		}
		if tc.code == 200 {
			var v incidentView
			if json.Unmarshal(w.Body.Bytes(), &v) != nil || len(v.Incidents) != 100 || !v.Demo || v.Incidents[0].Status != "recovered" || !v.Incidents[99].At.Equal(now.Add(10*time.Second)) {
				t.Fatal("journal order or retention")
			}
		}
	}
	link := path + ".link"
	if os.Symlink(path, link) == nil {
		if _, err := openJournal(link, "", false, true); err == nil {
			t.Fatal("link")
		}
	}
}

func TestMonitorNoOrphanRecovery(t *testing.T) {
	m := newTestMonitor(t)
	m.cfg.notify.Channel = "wecom"
	calls := 0
	m.send = func(context.Context, notify.Config, string) error { calls++; return nil }
	at := time.Now()
	for i, phase := range []int{0, 3, 0, 3, 0, 3} {
		stepMonitor(t, m, at.Add(time.Duration(i)*time.Second), phase)
	}
	if calls != 2 {
		t.Fatalf("expected one alert and one recovery, got %d messages", calls)
	}
}
