package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func readDrill(t *testing.T, args ...string) []drillRun {
	t.Helper()
	var buf bytes.Buffer
	if err := Run(context.Background(), append([]string{"drill", "-json"}, args...), &buf); err != nil {
		t.Fatal(err)
	}
	var runs []drillRun
	if err := json.Unmarshal(buf.Bytes(), &runs); err != nil || len(runs) == 0 {
		t.Fatal(err, buf.String())
	}
	return runs
}

func TestDrillEndToEnd(t *testing.T) {
	expected := []struct{ name, path, priority, verdict string }{
		{"slow", "api logs db sql host", "query", "need_evidence"},
		{"errors", "api logs host network", "upstream", "skip"},
		{"mq", "mq host logs", "retry", "need_evidence"},
		{"network", "network host", "network", "skip"},
	}
	runs := readDrill(t)
	if len(runs) != len(expected) {
		t.Fatal(len(runs))
	}
	for i, want := range expected {
		d := runs[i]
		l, r := d.Loop, d.Review
		if d.Case != want.name || d.Stop != "checks_complete" ||
			l.Mode != "offline_demo" || l.Requests != 0 || r.Requests != 0 ||
			!l.RAG || !l.Functions || r.Final == nil || r.Final.Primary != want.priority ||
			r.Critique.Verdict != want.verdict || r.Conclusion != "尚未确认根因" || r.Next == "" {
			t.Fatal(d)
		}
		var path []string
		for _, o := range l.Report.Evidence {
			if slices.Contains(path, o.Tool) || o.Missing || r.Draft.Input.Facts[o.Tool] != o.text() {
				t.Fatal(o)
			}
			path = append(path, o.Tool)
		}
		if strings.Join(path, " ") != want.path || len(r.Draft.Input.Facts) != len(path) ||
			!r.Draft.Input.validChoice(*r.Final) || !reflect.DeepEqual(l.Rechecked, r.Draft.Rechecked) {
			t.Fatal(d)
		}
		for _, round := range l.Rounds {
			if round.After >= len(path) || !slices.Contains(round.Allowed, round.Next) || round.Next != path[round.After] {
				t.Fatal(round)
			}
			if round.Source == "demo" && (round.Call == nil || round.Result == nil ||
				round.Call.Name != round.Next || round.Call.Arguments.Metric != round.Result.Metric ||
				round.Result.Value == nil || *round.Result.Value != l.Report.Evidence[round.After].Values[round.Result.Metric]) {
				t.Fatal(round)
			}
		}
	}
	if len(runs[0].Loop.Rechecked) != 2 || len(runs[3].Loop.Rounds) != 0 {
		t.Fatal("unexpected history or extra decision")
	}
}

func TestDrillStopsAndBudget(t *testing.T) {
	d := readDrill(t, "-case", "slow", "-max-rounds", "1")[0]
	if d.Loop.Disabled != "round_limit" || len(d.Loop.Report.Evidence) != 5 || d.Loop.Report.Evidence[3].Tool != "host" || d.Stop != "checks_complete" {
		t.Fatal(d)
	}
	for name, stop := range map[string]string{"quiet": "no_candidate", "missing": "missing_evidence"} {
		r := readDrill(t, "-case", name)[0]
		if r.Stop != stop || r.Review.Final != nil || r.Review.Critique.Verdict != "skip" || r.Review.Next == "" {
			t.Fatal(r)
		}
	}
	var b bytes.Buffer
	if err := Run(context.Background(), []string{"drill", "-case", "slow"}, &b); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"[slow]", "[demo]", "[rules]", "[自动]", "incident-008", "优先验证", "局限", "备选", "尚未确认根因", "下一步"} {
		if !strings.Contains(b.String(), key) {
			t.Fatal(key, b.String())
		}
	}
}

func TestDrillFileIsolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private-name.json")
	raw, err := snapshots.ReadFile("slow.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	runs := readDrill(t, "-file", path)
	d := runs[0]
	if len(runs) != 1 || d.Case != "file" || d.Loop.RAG || d.Loop.Report.Source != "本地快照" ||
		len(d.Loop.Rechecked) > 0 || len(d.Review.Draft.Input.History) > 0 ||
		d.Review.Final == nil || d.Review.Final.Incident != "" {
		t.Fatal(d)
	}
	if err := os.WriteFile(path, []byte(`{"service":"private-value","service":"x"}`), 0600); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := Run(context.Background(), []string{"drill", "-file", path}, &b); !errors.Is(err, ErrInvalidSnapshot) || b.Len() != 0 {
		t.Fatal(err, b.String())
	}
}

func TestDrillRejectsInvalidInput(t *testing.T) {
	for _, args := range [][]string{{"-live"}, {"-case", "slow", "-file", "x"}, {"-case", "unknown"}, {"-case", ""}, {"-file", ""}, {"-max-rounds", "0"}, {"-max-rounds", "4"}, {"extra"}} {
		var b bytes.Buffer
		if err := Run(context.Background(), append([]string{"drill"}, args...), &b); err == nil || strings.Contains(b.String(), "offline_demo") {
			t.Fatal(args, err, b.String())
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var b bytes.Buffer
	if err := Run(ctx, []string{"drill"}, &b); !errors.Is(err, context.Canceled) || b.Len() != 0 {
		t.Fatal(err, b.String())
	}
}
