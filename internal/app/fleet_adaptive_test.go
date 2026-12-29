package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFleetAdaptiveCLI(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state")
	args := []string{"--file", "../../examples/fleet/windows.json", "--signals", "../../examples/fleet/signals.json", "--adaptive"}
	for _, flags := range [][]string{
		{}, {"--auto-review", "--review", "preview"}, {"--review", "ollama-cloud"},
		{"--auto-review", "--review", "ollama-cloud"},
	} {
		var out bytes.Buffer
		if err := fleetCLI(context.Background(), append(args, flags...), &out); err == nil || out.Len() != 0 {
			t.Fatal(flags, err)
		}
	}
	// A busy stream must never reach the provider, even when requested by CLI.
	t.Setenv("OLLAMA_API_KEY", "")
	if err := os.Mkdir(path+".lock", 0700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := fleetCLI(context.Background(), append(args, "--auto-review", "--review", "ollama-cloud", "--review-state", path), &out); err != nil {
		t.Fatal(err)
	}
	var r fleetReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Proposal == nil || r.Proposal.Gate != "busy" || r.Proposal.Model != "" {
		t.Fatal(r.Proposal, err)
	}
}

func TestFleetAdaptiveGate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	in := fleetInputs{auto: true, adaptive: true, state: path}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	calls := 0
	query := func(context.Context, []chatMessage) (string, *cloudUsage, string) {
		calls++
		return "", nil, "timeout"
	}
	check := func(minute, count int, source, want string) {
		t.Helper()
		at := now.Add(time.Duration(minute) * time.Minute)
		r := fleetReport{
			End: at, Services: []fleetFinding{{fleetSeries: fleetSeries{Service: "private-api", Source: source}}},
			Trends: []fleetTrend{{Service: "private-api", Current: &fleetWindow{Lines: 500, Labeled: 500, Errors: count}, Latest: count, Kind: "steady"}},
		}
		before := calls
		p, err := proposeFleet(context.Background(), r, in, "ollama-cloud", query, at)
		if err != nil || p.Gate != want {
			t.Fatal(minute, p, err)
		}
		if want == "reserved" {
			if calls != before+1 || p.Fallback != "timeout" {
				t.Fatal(minute, calls, p)
			}
		} else if calls != before || p.Model != "" {
			t.Fatal(minute, calls, p)
		}
	}
	check(0, 25, "app", "reserved")
	check(0, 120, "app", "replayed_window")
	check(10, 120, "app", "cooldown")
	check(15, 26, "app", "unchanged_evidence")
	check(59, 25, "app", "unchanged_evidence")
	check(60, 25, "app", "reserved")
	check(75, 100, "app", "reserved")
	check(90, 101, "app", "unchanged_evidence")
	check(105, 101, "app", "reserved")
	check(120, 101, "worker", "reserved")
	raw, err := os.ReadFile(path)
	var state fleetReviewState
	if err != nil || bytes.Contains(raw, []byte("private-api")) || bytes.Contains(raw, []byte("worker")) ||
		json.Unmarshal(raw, &state) != nil || state.Used != 5 || calls != 5 || len(state.Evidence) != 64 {
		t.Fatal(state, calls, err)
	}
	// Changing modes never discards the cumulative daily count or cooldown.
	in.adaptive = false
	check(129, 101, "worker", "cooldown")
	check(135, 101, "worker", "reserved")
	in.adaptive = true
	check(149, 101, "worker", "cooldown")
	check(150, 101, "worker", "reserved")
	check(165, 25, "worker", "reserved")
	check(180, 150, "worker", "daily_limit")
	check(1440, 150, "worker", "reserved")
}

func TestFleetAdaptiveKey(t *testing.T) {
	r := proposalSample(t)
	facts := proposalFacts(r, true)
	key := adaptiveFleetCadence(r, facts)
	if len(facts) < 2 || key.interval != 30*time.Minute {
		t.Fatal(facts, key)
	}
	facts[0], facts[1] = facts[1], facts[0]
	if reordered := adaptiveFleetCadence(r, facts); reordered != key {
		t.Fatal(reordered, key)
	}
	for _, mutate := range []func(*proposalFact){
		func(f *proposalFact) { f.Trend = "spike" },
		func(f *proposalFact) { f.service = "new-service" },
		func(f *proposalFact) { f.Signal = "rejected" },
		func(f *proposalFact) { f.Options = []proposalOption{{Hypothesis: "other"}} },
	} {
		changed := append([]proposalFact(nil), facts...)
		mutate(&changed[0])
		if adaptiveFleetCadence(r, changed).digest == key.digest {
			t.Fatal(changed)
		}
	}
}

func TestFleetAdaptiveConcurrentAndCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	now := time.Date(2026, 1, 2, 23, 55, 0, 0, time.UTC)
	r := proposalSample(t)
	key := adaptiveFleetCadence(r, proposalFacts(r, true))
	var wg sync.WaitGroup
	var reserved atomic.Int32
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g, err := reserveFleetReviewSlot(path, now, now, key)
			if err != nil {
				t.Error(err)
			}
			switch g {
			case "reserved":
				reserved.Add(1)
			case "busy", "replayed_window":
			default:
				t.Error(g)
			}
		}()
	}
	wg.Wait()
	if reserved.Load() != 1 {
		t.Fatal(reserved.Load())
	}
	// Midnight resets the daily counter, but never bypasses either cooldown.
	for minute, want := range map[int]string{5: "cooldown", 15: "unchanged_evidence"} {
		at := now.Add(time.Duration(minute) * time.Minute)
		if g, err := reserveFleetReviewSlot(path, at, at, key); err != nil || g != want {
			t.Fatal(g, err)
		}
	}
	bad, err := json.Marshal(fleetReviewState{Schema: 1, Last: now, End: now, Used: 1, Evidence: "invalid"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bad, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := reserveFleetReview(path, now, now); !errors.Is(err, errFleetReviewState) {
		t.Fatal(err)
	}
}
