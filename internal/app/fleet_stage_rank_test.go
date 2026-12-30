package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func rankTestRow(id string, n, complete, wins int, median, p95 string) string {
	return fmt.Sprintf(`{"id":%q,"samples":"%d","complete":"%d","wins":"%d","median":%q,"p95":%q}`+"\n", id, n, complete, wins, median, p95)
}

func TestBurstStageRankOnlyAlignedVotes(t *testing.T) {
	specs := []stageSpec{{ID: "pool"}, {ID: "commit"}}
	for _, tc := range []struct {
		n, pool, commit int
		want            string
	}{
		{4, 4, 0, ""}, // Too few complete requests.
		{5, 3, 1, "pool"},
		{6, 3, 3, ""}, // An even split is not a majority.
		{7, 2, 3, ""}, // Two tied requests cast no votes.
		{7, 1, 6, "commit"},
	} {
		// The higher marginal p95 can belong to a different stage.
		raw := rankTestRow("commit", tc.n+1, tc.n, tc.commit, "20", "1.2e3") +
			rankTestRow("pool", tc.n+2, tc.n, tc.pool, "2.1", "3")
		metrics, complete, winner, ok := parseStageMetrics([]byte(raw), specs, tc.n+3)
		if !ok || complete != tc.n || winner != tc.want || len(metrics) != 2 ||
			metrics[0] != (stageMetric{"pool", tc.n + 2, 2.1, 3, tc.pool}) || metrics[1].P95 != 1200 {
			t.Errorf("%+v: got %+v, %d, %q, %t", tc, metrics, complete, winner, ok)
		}
	}
}

func TestBurstStageRankMissingTiming(t *testing.T) {
	specs := []stageSpec{{ID: "pool"}, {ID: "commit"}}
	for _, raw := range []string{"", rankTestRow("commit", 1, 0, 0, "0", "0")} {
		m, common, winner, ok := parseStageMetrics([]byte(raw), specs, 5)
		if !ok || common != 0 || winner != "" || len(m) != 2 || m[0] != (stageMetric{ID: "pool"}) || (raw != "") != (m[1].Samples == 1) {
			t.Fatalf("missing timing: %+v %d %q %t", m, common, winner, ok)
		}
		if b, err := json.Marshal(m[0]); err != nil || string(b) != `{"id":"pool"}` {
			t.Fatalf("unknown timing rendered as measured: %s", b)
		}
	}
}

func TestBurstStageRankInvalid(t *testing.T) {
	specs := []stageSpec{{ID: "pool"}, {ID: "commit"}}
	a := rankTestRow("pool", 9, 5, 4, "2", "8")
	b := rankTestRow("commit", 6, 5, 1, "4", "10")
	for name, raw := range map[string]string{
		"truncated":              strings.TrimSuffix(a+b, "\n"),
		"missing_complete_stage": a,
		"missing_field":          strings.Replace(a+b, `,"wins":"4"`, "", 1),
		"extra_field":            strings.Replace(a+b, "}", `,"other":"0"}`, 1),
		"duplicate_field":        strings.Replace(a+b, "}", `,"wins":"4"}`, 1),
		"nonstring":              strings.Replace(a+b, `"9"`, "9", 1),
		"unknown_stage":          strings.Replace(a+b, "commit", "other", 1),
		"duplicate_stage":        a + a,
		"empty_line":             a + "\n" + b,
		"negative":               strings.Replace(a+b, `"2"`, `"-1"`, 1),
		"nan":                    strings.Replace(a+b, `"8"`, `"NaN"`, 1),
		"overflow":               strings.Replace(a+b, `"8"`, `"1e900"`, 1),
		"outside_day":            strings.Replace(a+b, `"8"`, `"86400001"`, 1),
		"quantile_order":         strings.Replace(a+b, `"8"`, `"1"`, 1),
		"above_cohort":           a + rankTestRow("commit", 11, 5, 0, "1", "1"),
		"complete_mismatch":      a + rankTestRow("commit", 6, 4, 0, "1", "1"),
		"above_complete":         a + rankTestRow("commit", 6, 5, 2, "1", "1"),
		"too_few_samples":        a + rankTestRow("commit", 4, 5, 1, "1", "1"),
		"empty_row":              rankTestRow("pool", 0, 0, 0, "0", "0"),
	} {
		if m, n, w, ok := parseStageMetrics([]byte(raw), specs, 10); ok || m != nil || n != 0 || w != "" {
			t.Errorf("%s: invalid batch returned partial ranking", name)
		}
	}
	for _, cfg := range [][]stageSpec{nil, {{ID: "pool"}, {ID: "pool"}}, {{ID: ""}}} {
		if _, _, _, ok := parseStageMetrics(nil, cfg, 3); ok {
			t.Error("invalid stage list")
		}
	}
}
