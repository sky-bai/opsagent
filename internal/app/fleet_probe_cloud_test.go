package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sky-bai/opsagent/pkg/victorialogs"
)

func TestProbeConditionalPlanning(t *testing.T) {
	for _, scenario := range []string{"stop", "skip", "unknown", "full", "oversize", "empty", "no_match"} {
		t.Run(scenario, func(t *testing.T) {
			const key = "hidden-1234"
			const tm = "2026-01-01T01:01:00Z"
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch n.Add(1) {
				case 1:
					count := 1
					if scenario == "oversize" {
						count = 33
					}
					for i := 0; i < count; i++ {
						fmt.Fprintf(w, "{\"_time\":%q,\"traceid\":%q}\n", tm, key)
					}
				case 2:
					if scenario == "empty" {
						return
					}
					outcome := "failure"
					if scenario == "unknown" {
						outcome = "unknown"
					}
					fmt.Fprintf(w, "{\"_time\":%q,\"traceid\":%q,\"entry_route\":\"place\",\"entry_outcome\":%q}\n", tm, key, outcome)
				case 3:
					fmt.Fprintf(w, "{\"_time\":%q,\"traceid\":%q,\"service\":\"entry\",\"span_id\":\"span-1\",\"parent_span_id\":\"root\",\"span_status\":\"failed\"}\n", tm, key)
					fmt.Fprintf(w, "{\"_time\":%q,\"traceid\":%q,\"service\":\"peer\",\"span_id\":\"span-2\",\"parent_span_id\":\"span-1\",\"span_status\":\"failed\"}\n", tm, key)
				default:
					t.Error("budget exceeded")
				}
			}))
			defer srv.Close()
			end := time.Date(2026, 1, 1, 1, 5, 0, 0, time.UTC)
			c := investigationResult{Episode: caseEpisode{Service: "entry", Errors: 1, Steps: []episodeStep{{End: end, Errors: 1}}}}
			p := &caseProbe{config: patternSource{PatternConfig: victorialogs.PatternConfig{Endpoint: srv.URL, Source: "edge", Services: []string{"entry", "peer"}, ServiceField: "service", ClassifyErrors: true}}, spec: victorialogs.Probe{Start: end.Add(-5 * time.Minute), End: end, Service: "entry", Pattern: "other"}, expected: 1, summary: &probeSummary{}, result: &c}
			if scenario == "oversize" {
				p.expected = 100
			}
			if scenario == "no_match" {
				p.expected = 2
			}
			tools := c.tools(0)
			delete(tools, "dependencies")
			queries := 0
			model := func(ctx context.Context, m []chatMessage) (string, *cloudUsage, string) {
				queries++
				for _, secret := range []string{key, "span-", "peer", "place", srv.URL} {
					if strings.Contains(m[1].Content, secret) {
						t.Error("projection leaked")
					}
				}
				var msg toolPrompt
				if json.Unmarshal([]byte(m[1].Content), &msg) != nil {
					t.Fatal("bad message")
				}
				if queries == 1 {
					if slices.Contains(msg.Allowed, "dependencies") || n.Load() != 0 {
						t.Fatal("dependencies available prematurely")
					}
					if scenario == "skip" {
						return `{"tool":"dependencies"}`, nil, ""
					}
					if scenario == "stop" {
						return `{"tool":"stop"}`, nil, ""
					}
					return `{"tool":"requests"}`, nil, ""
				}
				if !slices.Contains(msg.Allowed, "dependencies") || queries != 2 || n.Load() != 2 {
					t.Fatal("unexpected follow-up")
				}
				return `{"tool":"dependencies"}`, nil, ""
			}
			run := investigateWithProbe(context.Background(), "ollama-cloud", 3, tools, model, p)
			if int(n.Load()) != p.summary.Reads || queries != run.Requests {
				t.Fatal("unmetered read")
			}
			switch scenario {
			case "stop", "skip":
				if n.Load() != 0 || len(run.Steps) != 0 {
					t.Fatal(run)
				}
			case "empty", "no_match":
				if run.Requests != 1 || !run.LocalBaseline || p.summary.Reads > 2 {
					t.Fatal(run)
				}
			default:
				if run.Requests != 2 || !run.LocalBaseline || p.summary.Reads != 3 || c.Impact.Calls != 1 || c.Impact.FailureRate != nil || p.summary.Truncated != (scenario == "oversize") {
					t.Fatal(run, p.summary)
				}
				if scenario == "unknown" && len(c.Impact.Candidates) > 0 {
					t.Fatal("invented cause")
				}
			}
		})
	}
}

func TestProbeConfigurationBoundaries(t *testing.T) {
	f, err := os.Open("../../examples/fleet/collect-clusters.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg, err := readCollection[collectionConfig](f)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := cfg.plan()
	if err != nil || len(plan) != 3 || !strings.Contains(plan[0].Query, "as p12") {
		t.Fatal(err)
	}
	body := `{"service":"api","lines":"200","labeled":"200","errors":"2"`
	for i := 0; i < 13; i++ {
		body += fmt.Sprintf(`,"p%d":"0"`, i)
	}
	var rows []aggregateResponse
	for _, x := range plan {
		rows = append(rows, aggregateResponse{x.ID, true, body + "}\n"})
	}
	doc, err := cfg.collect(context.Background(), plan, rows)
	if err != nil || len(doc.Series) != 14 {
		t.Fatal(err)
	}
	r, err := doc.prepare()
	if err != nil || len(r.Cases) != 1 {
		t.Fatal(err)
	}
	o := investigationOptions{probeConfig: "../../examples/fleet/collect-clusters.json", review: "preview", focus: r.Cases[0].ID}
	if err := r.bindProbe(o, doc); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*investigationOptions){
		func(a *investigationOptions) { a.focus = "" },
		func(a *investigationOptions) { a.notice = "preview" },
		func(a *investigationOptions) { a.collector = "relative" },
		func(a *investigationOptions) { a.probeConfig = collectFixture },
	} {
		bad := o
		change(&bad)
		if r.bindProbe(bad, doc) == nil {
			t.Fatal("unsafe probe")
		}
	}
	r.End = r.End.Add(time.Minute)
	if r.bindProbe(o, doc) == nil {
		t.Fatal("wrong end")
	}
}
