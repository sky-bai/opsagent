package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestBurstCallerReplay(t *testing.T) {
	const dir = "../../examples/fleet/burst/"
	var out bytes.Buffer
	err := fleetCLI(context.Background(), []string{"--file", dir + "window.json", "--burst-config", dir + "config.json", "--burst-file", dir + "replay.json", "--notify", "preview"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	var r fleetReport
	if err = json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	b := r.Burst
	if b.Reads != 6 || b.Code == nil || b.Code.Status != "matched" || len(b.Code.Sites) != 2 || b.Code.Change == "" {
		t.Fatal(b)
	}
	f := b.Code.Sites[0]
	if f.Location.Status != "frame_only" || f.Location.File != "handlers/orders.go" || f.Location.Line != 42 || f.Operation != "LoadItems" || f.Location.Function != "" || len(f.Matches) != 2 || f.Matches[1].Signal != "error" || f.Matches[1].Hits != 3 || f.Matches[0] != (callerMatch{"/orders", 105, 37, "deadline", 1}) {
		t.Fatal(f)
	}
	if !strings.Contains(b.Code.text(), "37/105") || strings.Contains(r.Notification.Preview, "LoadItems") || strings.Contains(r.Notification.Preview, ".go:") {
		t.Fatal("report/notification boundary")
	}
}

func TestBurstCallerRejectsInvalidRows(t *testing.T) {
	raw, err := os.ReadFile("../../examples/fleet/burst/replay.json")
	var rows []burstResponse
	if err != nil || json.Unmarshal(raw, &rows) != nil {
		t.Fatal("fixture")
	}
	orig := rows[4].Body
	for _, v := range [][2]string{{"worker", "elsewhere"}, {"handlers/", "../"}, {"42", "0"}, {"LoadItems", "bad label"}, {`"events":"45"`, `"events":"2"`}, {`"deadlines":"41"`, `"deadlines":"41","traceid":"private"`}} {
		if _, ok := parseCallers([]byte(strings.Replace(orig, v[0], v[1], 1)), rows[4].Services); ok {
			t.Fatal(v)
		}
	}
	for _, bad := range []string{orig + orig, strings.TrimSpace(orig)} {
		if _, ok := parseCallers([]byte(bad), rows[4].Services); ok {
			t.Fatal("invalid batch")
		}
	}
	sites, ok := parseCallers([]byte(orig), rows[4].Services)
	if !ok {
		t.Fatal("valid rows")
	}
	links := rows[5].Body
	for _, v := range [][2]string{{"worker|", "elsewhere|"}, {"58||deadline", "58||error"}, {"store/read.go", "../read.go"}, {"37", "42"}, {"LoadItems", "Fake"}, {"orders", "secret"}, {`"linked":"1"`, `"linked":"38"`}} {
		if attachCallerLinks(sites, []byte(strings.Replace(links, v[0], v[1], 1)), map[string]int{"/orders": 105}, "api") || len(sites[0].Matches)+len(sites[1].Matches) > 0 {
			t.Fatal("invalid or partial match", v)
		}
	}
}

func TestBurstCallerReadBoundaries(t *testing.T) {
	raw, _ := os.ReadFile("../../examples/fleet/burst/replay.json")
	var rows []burstResponse
	if json.Unmarshal(raw, &rows) != nil {
		t.Fatal("fixture")
	}
	x := rows[4]
	b := burstReport{Peak: &burstPeak{Start: x.Start, End: x.End}}
	read := func(_ context.Context, q probeRequest) ([]byte, error) {
		if q.Limit != callerLimit || q.Start != x.Start || q.End != x.End || strings.Contains(q.Query, "| fields") || strings.Contains(q.Query, "LoadItems") || strings.Contains(q.Query, "handlers/orders.go") {
			t.Fatal(q)
		}
		if q.Kind == "callers" {
			return []byte(x.Body), nil
		}
		if !strings.Contains(q.Query, "uniq_values(site)") || !strings.Contains(q.Query, "slow:=1") {
			t.Fatal(q)
		}
		return []byte("incomplete"), nil
	}
	if !b.probeCallers(context.Background(), x.Source, x.Services, read) || b.Code.Status != "window_only" || b.Reads != 1 {
		t.Fatal(b)
	}
	b.Routes = &burstRoutes{Top: []burstRoute{{Path: "/orders", Slow: 105}}}
	if b.probeCallers(context.Background(), x.Source, x.Services, read) || b.Code.Status != "partial" || b.Reads != 3 {
		t.Fatal(b)
	}
	if callerLinkQuery(x.Services, []string{"/bad?query"}) != "" || callerQuery([]string{"*"}) != "" {
		t.Fatal("unbounded scope")
	}
}

func TestBurstCallerMarkdown(t *testing.T) {
	const dir = "../../examples/fleet/burst/"
	var out bytes.Buffer
	err := fleetCLI(context.Background(), []string{"--file", dir + "window.json", "--auto-review", "--burst-config", dir + "config.json", "--burst-file", dir + "replay.json", "--notify", "preview", "--format", "markdown"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	report := out.String()
	if strings.Contains(report, "代码位置未定位") || strings.Count(report, "已取得日志记录位置") != 2 || !strings.Contains(report, "handlers/orders.go:42") || !strings.Contains(report, "37/105") {
		t.Fatal("inconsistent caller evidence in Markdown")
	}
}
