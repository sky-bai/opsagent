package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the full archive format, including missing windows and the optional
// preview, rather than constructing a reduced prediction record by hand.
func roundTripFleetVerify(t *testing.T, report []byte, observations string) verificationReport {
	t.Helper()
	raw, err := os.ReadFile("../../examples/fleet/windows.json")
	if err != nil {
		t.Fatal(err)
	}
	windows := filepath.Dir(fleetFile(t, string(raw)))
	reviews := filepath.Dir(fleetFile(t, string(report)))
	args := []string{"fleet", "verify", "--dir", windows, "--reviews", reviews, "--format", "json"}
	if observations != "" {
		args = append(args, "--observations", fleetFile(t, observations))
	}
	var out bytes.Buffer
	if err := Run(context.Background(), args, &out); err != nil {
		t.Fatal(err)
	}
	var result verificationReport
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.RootCause != "unknown" || result.Quality.Reviews != 1 {
		t.Fatalf("unexpected archive result: %+v", result)
	}
	return result
}

func TestFleetVerifyRoundTripLinkedPrediction(t *testing.T) {
	data, err := readExport("../../examples/fleet/windows.json", readFleet)
	if err != nil {
		t.Fatal(err)
	}
	for _, prediction := range []string{"coincident", "independent"} {
		t.Run(prediction, func(t *testing.T) {
			r := data.analyze()
			in := fleetInputs{propose: true, auto: true, state: filepath.Join(t.TempDir(), "budget"), signals: "../../examples/fleet/signals.json", rounds: 1}
			calls := 0
			mock := func(context.Context, []chatMessage) (string, *cloudUsage, string) {
				calls++
				return strings.Replace(proposalChoice, "coincident", prediction, 1), &cloudUsage{Prompt: 90, Completion: 10, Total: 100}, ""
			}
			if err := r.investigate(context.Background(), in, "ollama-cloud", mock); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || r.Proposal == nil || r.Proposal.Source != "model" || r.Proposal.Gate != "reserved" {
				t.Fatalf("mock calls %d, proposal %+v", calls, r.Proposal)
			}
			raw, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			// No following window exists. Only the intersection of two sets of
			// operations from the prediction window can answer the linked question.
			for _, tc := range []struct {
				source                  string
				overlap                 int
				coincident, independent string
			}{
				{"gateway", 1, "supported", "contradicted"},
				{"gateway", 0, "contradicted", "supported"},
				{"other", 1, "unknown", "unknown"},
			} {
				want := tc.coincident
				if prediction == "independent" {
					want = tc.independent
				}
				observations := fmt.Sprintf(`{"schema":1,"rows":[{"service":"payments","source":%q,"start":"2026-01-01T00:10:00Z","minutes":5,"signal":"retry_storm","related_signal":"timeout","operations":20,"matched":2,"other":4,"overlap":%d}]}`, tc.source, tc.overlap)
				got := roundTripFleetVerify(t, raw, observations)
				q := got.Quality
				if q.Reservations != 1 || q.ModelRuns != 1 || q.Valid != 1 || q.Tokens != 100 || q.Predictions != 1 || len(got.Results) != 1 {
					t.Fatalf("quality %+v", q)
				}
				x := got.Results[0]
				if x.Service != "payments" || x.Signal != "retry_storm" || x.Related != "timeout" || x.Prediction != prediction || x.Verdict != want {
					t.Fatalf("source %s, overlap %d, expected %s, got %+v", tc.source, tc.overlap, want, x)
				}
				if want == "unknown" {
					if q.Verified != 0 || q.Unknown != 1 || q.SupportRate != nil {
						t.Fatalf("unknown counted as verified %+v", q)
					}
				} else if q.Verified != 1 || q.SupportRate == nil || (*q.SupportRate == 1) != (want == "supported") {
					t.Fatalf("unexpected support rate %+v", q)
				}
			}
		})
	}
}

func TestFleetVerifyRoundTripUnpaid(t *testing.T) {
	for _, tc := range []struct{ mode, gate string }{{"off", "offline"}, {"preview", "preview"}} {
		t.Run(tc.mode, func(t *testing.T) {
			var report bytes.Buffer
			args := []string{"fleet", "--file", "../../examples/fleet/windows.json", "--signals", "../../examples/fleet/signals.json", "--auto-review", "--review", tc.mode}
			if err := Run(context.Background(), args, &report); err != nil {
				t.Fatal(err)
			}
			got := roundTripFleetVerify(t, report.Bytes(), "")
			q := got.Quality
			if q.Gates[tc.gate] != 1 || q.Reservations != 0 || q.ModelRuns != 0 || q.UnknownUsage != 0 || q.Tokens != 0 || q.ValidRate != nil || q.Predictions != 0 || len(got.Results) != 0 {
				t.Fatalf("unexpected unpaid quality %+v", q)
			}
		})
	}
}
