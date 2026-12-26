// This case replays fictional evidence with the public APIs. The polling
// calculation is local to the example, not a built-in diagnosis rule.
package polling_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/sky-bai/opsagent/pkg/correlation"
	"github.com/sky-bai/opsagent/pkg/sdk"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSteadyLatency(t *testing.T) {
	report, err := sdk.New().DiagnoseJSON(context.Background(), fixture(t, "incident.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Evidence) != 1 || report.Evidence[0].Tool != "api" ||
		len(report.Evidence[0].Signals) != 0 || len(report.Findings) != 0 {
		t.Fatalf("expected only an unflagged API observation, got %+v", report)
	}
	api := report.Evidence[0].Values
	if api["previous_p95_ms"] != 1700 || api["p95_ms"] != 1710 {
		t.Fatalf("unexpected windows: %v", api)
	}
	t.Logf("P95 %d -> %d ms: no signal from the relative latency rule", api["previous_p95_ms"], api["p95_ms"])
}

type timeline struct {
	Trace    string `json:"trace_id"`
	Ack      int64  `json:"dispatch_ack_ms"`
	Interval int64  `json:"poll_interval_ms"`
	Received int64  `json:"event_received_ms"`
	Visible  *int64 `json:"result_visible_ms"`
	Polls    []struct {
		Start int64 `json:"start_ms"`
		Hit   bool  `json:"hit"`
	} `json:"polls"`
}

// Polls start on fixed ticks after acknowledgement. A result visible exactly
// at a tick can be read on that tick. No visibility timestamp means unknown.
func waitForTick(ack, interval int64, visible *int64) (int64, bool) {
	if visible == nil || *visible < ack || interval <= 0 {
		return 0, false
	}
	elapsed := *visible - ack
	if elapsed == 0 {
		return interval, true
	}
	return (interval - elapsed%interval) % interval, true
}

func TestPolling(t *testing.T) {
	var job timeline
	if err := json.Unmarshal(fixture(t, "event-timeline.json"), &job); err != nil {
		t.Fatal(err)
	}
	report, err := correlation.Replay(bytes.NewReader(fixture(t, "spans.jsonl")), job.Trace)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Steps) != 5 {
		t.Fatalf("unexpected steps: %v", report.Steps)
	}
	gateway, orders, dispatch := report.Steps[0], report.Steps[1], report.Steps[2]
	wantGaps := []correlation.Interval{{Start: 40, End: 840}, {Start: 845, End: 1640}, {Start: 1645, End: 1660}}
	if gateway.Duration != 1680 || orders.Duration != 1640 || orders.Uncovered != 1610 ||
		!slices.Equal(orders.Gaps, wantGaps) {
		t.Fatalf("unexpected coverage: %v", report.Steps)
	}
	t.Logf("gateway %d ms, orders %d ms, uncovered %d ms", gateway.Duration, orders.Duration, orders.Uncovered)

	if dispatch.Service != "inventory" || dispatch.End != job.Ack || len(job.Polls) != 2 ||
		job.Visible == nil || job.Received != 930 || *job.Visible != 990 || job.Interval != 800 {
		t.Fatalf("inconsistent job timeline: %+v", job)
	}
	for i, poll := range job.Polls {
		read := report.Steps[3+i]
		if read.Service != "redis" || read.Parent != orders.Number || read.Start != poll.Start ||
			poll.Start != job.Ack+int64(i+1)*job.Interval || poll.Hit != (poll.Start >= *job.Visible) {
			t.Fatalf("poll %d inconsistent with read or visibility", i+1)
		}
	}
	wait, ok := waitForTick(job.Ack, job.Interval, job.Visible)
	if !ok || wait != 650 || *job.Visible+wait != job.Polls[1].Start {
		t.Fatalf("unexpected wait: %d, known=%v", wait, ok)
	}
	shorter, ok := waitForTick(job.Ack, 200, job.Visible)
	if !ok || shorter != 50 {
		t.Fatalf("unexpected simulated wait: %d, known=%v", shorter, ok)
	}
	t.Logf("event to visibility %d ms, visible to next read %d ms, simulated 200 ms interval would wait %d ms", *job.Visible-job.Received, wait, shorter)
}

func TestTickBoundary(t *testing.T) {
	if _, ok := waitForTick(40, 800, nil); ok {
		t.Fatal("event receipt alone cannot establish visibility")
	}
	for _, tc := range []struct{ visible, want int64 }{{40, 800}, {839, 1}, {840, 0}, {841, 799}} {
		if got, ok := waitForTick(40, 800, &tc.visible); !ok || got != tc.want {
			t.Errorf("visible at %d: wait %d, known=%v, want %d", tc.visible, got, ok, tc.want)
		}
	}
}
