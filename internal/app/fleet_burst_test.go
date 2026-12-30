package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFleetBurstReplay(t *testing.T) {
	dir := "../../examples/fleet/burst/"
	var out bytes.Buffer
	err := fleetCLI(context.Background(), []string{"--file", dir + "window.json", "--auto-review", "--incident-review", "rules", "--burst-config", dir + "config.json", "--burst-file", dir + "replay.json", "--notify", "preview"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	var r fleetReport
	if err = json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Burst == nil || r.Burst.Status != "complete" || r.Burst.Peak == nil || r.Burst.Peak.Slow != 165 || r.Burst.Peak.Start.Format("15:04:05") != "00:07:10" || r.Burst.Links == nil || r.Burst.Links.TimedOut != 45 || r.Burst.Links.Database != 26 || r.Incident.Grades[0].Reason != "latency_burst" || r.RootCause != "unknown" {
		t.Fatal(out.String())
	}
	if v := r.Burst.DatabasePlan; v == nil || !strings.Contains(v.Coverage, "1 个同时") || !strings.Contains(v.Change, "暂不调整") || v.Verify == "" {
		t.Fatal(v)
	}
	if v := r.Notification.Preview; !strings.Contains(v, "3 个活跃接口中，2 个明显变慢") || strings.Contains(v, "线索") || strings.Contains(v, "追踪") || !strings.Contains(v, "数据库") || strings.Contains(v, "重复打印") || !strings.Contains(v, "/orders") || strings.Contains(v, "建议 · ") || !strings.Contains(v, "同期核查 · ") || strings.Contains(v, `\n`) {
		t.Fatal(v)
	}
	// Simulate the preceding ordinary attempts. A sixth ordinary notice
	// cannot spend the final slot, but this confirmed burst may use it.
	now := r.End
	path := filepath.Join(t.TempDir(), "state")
	prev := fleetNoticeState{Schema: 1, Minutes: 5, Used: 5, Active: map[string]fleetNoticeActive{}, Last: now.Add(-time.Hour), End: now.Add(-5 * time.Minute)}
	if err := writeNoticeState(path, prev); err != nil {
		t.Fatal(err)
	}
	sent := 0
	fake := func(_ context.Context, text string) error { sent++; return nil }
	n, err := r.deliverNoticeAt(context.Background(), path, fake, now)
	if err != nil || n.Status != "sent" || sent != 1 {
		t.Fatal(n, err, sent)
	}
}

func TestFleetBurstReplayBinding(t *testing.T) {
	dir := "../../examples/fleet/burst/"
	data, err := os.ReadFile(dir + "replay.json")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "replay")
	for _, v := range []string{"another-source", "stale", "extra", "untrusted", "overflow", "incomplete"} {
		var items []burstResponse
		if json.Unmarshal(data, &items) != nil {
			t.Fatal("fixture")
		}
		switch v {
		case "another-source":
			items[0].Source = "other"
		case "stale":
			items[1].Start = items[1].Start.Add(-5 * time.Second)
		case "untrusted":
			items[2].Body = "{\"_msg\":\"forbidden\"}\n"
		case "overflow":
			items[2].Body = strings.Replace(items[2].Body, "165", "166", 1)
		case "incomplete":
			items[2].Complete = false
		case "extra":
			items = append(items, items[2])
		}
		raw, _ := json.Marshal(items)
		if os.WriteFile(file, raw, 0600) != nil {
			t.Fatal("write")
		}
		var out bytes.Buffer
		err = fleetCLI(context.Background(), []string{"--file", dir + "window.json", "--burst-config", dir + "config.json", "--burst-file", file, "--notify", "preview"}, &out)
		if err == nil || out.Len() != 0 {
			t.Errorf("%s accepted", v)
		}
	}
}

func TestFleetBurstReadFailure(t *testing.T) {
	raw, err := os.ReadFile("../../examples/fleet/burst/replay.json")
	var rows []burstResponse
	if err != nil || json.Unmarshal(raw, &rows) != nil {
		t.Fatal("fixture")
	}
	for _, bad := range []int{0, 1, 2} {
		b := burstReport{Service: "api"}
		b.collect(context.Background(), "edge", []string{"api", "worker"}, rows[0].Start, rows[0].End, func(ctx context.Context, q probeRequest) ([]byte, error) {
			i := b.Reads - 1
			if q.Kind != rows[i].Kind || !q.Start.Equal(rows[i].Start) || !q.End.Equal(rows[i].End) || q.Source != "edge" || strings.Contains(q.Query, "| fields") {
				t.Fatal(q)
			}
			if i == bad {
				return []byte("sensitive"), nil
			}
			return []byte(rows[i].Body), nil
		})
		if b.Reads != bad+1 || strings.Contains(b.Summary, "sensitive") || bad == 0 && (b.Peak != nil || b.Status != "unavailable") || bad > 0 && (b.Peak == nil || b.Links != nil || !strings.Contains(b.Summary, "部分证据缺失")) {
			t.Fatal(b)
		}
	}
}
func TestFleetBurstIsolation(t *testing.T) {
	dir := "../../examples/fleet/burst/"
	for _, args := range [][]string{
		{"--burst-collector", "/bin/false", "--notify", "preview"},
		{"--burst-file", dir + "replay.json", "--incident-review", "ollama-cloud"},
		{"--burst-file", dir + "replay.json", "--review", "preview"},
		{"--burst-file", dir + "replay.json", "--burst-collector", "/bin/false"},
	} {
		var out bytes.Buffer
		err := fleetCLI(context.Background(), append([]string{"--file", dir + "window.json", "--burst-config", dir + "config.json"}, args...), &out)
		if err == nil || out.Len() != 0 {
			t.Fatal("unsafe combination")
		}
	}
	if burstLinkQuery([]string{"a", "bad*"}) != "" {
		t.Fatal("unsafe query")
	}
}
func TestBurstNoFalseAttribution(t *testing.T) {
	b := burstReport{Links: &burstLinks{Distinct: 21, Database: 1}, Dependencies: []burstDependency{{Service: "a", SlowQueries: 10}, {Service: "b", SlowQueries: 5}}}
	if b.databaseCandidate() != "" {
		t.Fatal("multiple candidates")
	}
	b.Dependencies[1].HealthFailures = 1
	if b.databaseCandidate() != "b" {
		t.Fatal("health check")
	}
	for _, v := range []string{`{"distinct_slow":"10","timed_out":"11","database":"0"}`, `{"distinct_slow":"12","timed_out":"1","database":"0","traceid":"private"}`, `{"distinct_slow":"9","timed_out":"1","database":"1","database":"0"}`} {
		if parseBurstLinks([]byte(v), 20) != nil {
			t.Fatal("untrusted counts")
		}
	}
}
