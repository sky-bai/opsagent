package app

import (
	"context"
	"strings"
	"testing"
)

func stagesFixture() (burstConfig, *burstReport) {
	c, b := chainFixture()
	c.Stages = []stageSpec{{"pool", "获取连接", "store/order.go", "Reserve", 14}, {"commit", "提交订单", "store/order.go", "Reserve", 30}}
	b.Chain = &chainReport{Status: "checked", Pair: &pairTiming{Unique: 8}, RPC: &rpcTiming{Measured: 8, Median: 1900}, DB: &chainDB{CommitTimeout: 2}, Service: c.Chain.RPCService, Method: c.Chain.Method}
	return c, b
}

const completeStages = `{"cohort":"8","total":"2001","timed":"8","dominant":"7","complete":"6","samples0":"6","median0":"800","p950":"918","wins0":"4","samples1":"7","median1":"12","p951":"1400","wins1":"2"}`
const missingStages = `{"cohort":"8","total":"2001","timed":"8","dominant":"7","complete":"0","samples0":"0","wins0":"0","samples1":"0","wins1":"0"}`
const commitDetails = `{"cohort":"8","errors":"2","measured":"1","longest":"88.5"}`

func TestBurstStageFollowUp(t *testing.T) {
	for _, tc := range []struct {
		name   string
		rows   []string
		winner string
		ok     bool
	}{
		{"candidate", []string{completeStages}, "pool", true},
		{"missing", []string{missingStages, commitDetails}, "", true},
		{"subset", []string{missingStages, strings.Replace(commitDetails, `"cohort":"8"`, `"cohort":"7"`, 1)}, "", false},
		{"different population", []string{strings.Replace(completeStages, `"timed":"8"`, `"timed":"7"`, 1)}, "", false},
		{"unknown field", []string{strings.Replace(missingStages, "}", `,"traceid":"private"}`, 1)}, "", false},
		{"empty", []string{""}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, b := stagesFixture()
			i := 0
			ok := b.probeStages(context.Background(), c, func(ctx context.Context, q probeRequest) ([]byte, error) {
				if i >= len(tc.rows) || !strings.HasPrefix(q.Kind, []string{"chain_stages_", "chain_details_"}[i]) || q.Start != b.Peak.Start || q.End != b.Peak.End || q.Limit != 2 || q.Source != c.Source || !strings.Contains(q.Query, uniqueChain) || strings.Contains(q.Query, "| fields") || strings.Contains(q.Query, "order.go") {
					t.Fatal("query scope")
				}
				if i == 0 && (!strings.Contains(q.Query, "diff01:>0") || !strings.Contains(q.Query, "diff01:<0") || !strings.Contains(q.Query, "n0:=1 AND v0:range")) {
					t.Fatal("unpaired durations")
				}
				r := tc.rows[i]
				i++
				return []byte(r + "\n"), nil
			})
			s := b.Chain.Stages
			if i != len(tc.rows) || ok != tc.ok || s.Longest != tc.winner || strings.Contains(b.Chain.text(), "private") {
				t.Fatalf("result %+v", s)
			}
			if tc.name == "missing" && (s.Complete != 0 || s.Results[1].Timing.Samples != 0 || s.CommitSamples != 1 || s.CommitMax != 88.5 || !strings.Contains(b.Chain.text(), "无法确认")) {
				t.Fatal("narrow timing substituted for full stage")
			}
		})
	}
}
func TestBurstStagePolicy(t *testing.T) {
	c, _ := stagesFixture()
	if !c.validStages() {
		t.Fatal("valid configuration")
	}
	for _, change := range []func(*burstConfig){
		func(c *burstConfig) { c.Chain = nil },
		func(c *burstConfig) { c.Stages[0].File = "../bad.go" },
		func(c *burstConfig) { c.Stages[0].Label = "入库\n@someone" },
		func(c *burstConfig) { c.Stages[0].ID = "unknown" },
		func(c *burstConfig) { c.Stages[0].ID = "commit" },
		func(c *burstConfig) { c.Stages[0].Line = 0 },
		func(c *burstConfig) { c.Stages[0].Function = "a | query" },
	} {
		c, _ := stagesFixture()
		change(&c)
		if c.validStages() {
			t.Fatal("invalid configuration accepted")
		}
	}
}

func TestBurstStageWinnerControl(t *testing.T) {
	c, b := stagesFixture()
	b.Chain.RPC.Control = 5
	var calls int
	ok := b.probeStages(context.Background(), c, func(_ context.Context, q probeRequest) ([]byte, error) {
		calls++
		if calls == 1 {
			return []byte(completeStages + "\n"), nil
		}
		if calls != 2 || !strings.Contains(q.Query, `business_stage:="pool"`) || !strings.Contains(q.Query, "ac:=0 AND bc:=1") || strings.Contains(q.Query, "sql:") {
			t.Fatal("incorrect follow-up")
		}
		return []byte(`{"controls":"5","samples":"3","median":"51.25"}` + "\n"), nil
	})
	r := b.Chain.Stages
	if !ok || calls != 2 || r.Longest != "pool" || r.Comparison == nil || r.Comparison.Samples != 3 || !strings.Contains(b.Chain.text(), "51.25") {
		t.Fatal("lost control or incorrect ranking")
	}
}
