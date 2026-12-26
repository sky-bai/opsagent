package latency_test

import (
	"context"
	"os"
	"slices"
	"testing"

	"github.com/sky-bai/opsagent/pkg/sdk"
)

func TestLatencyReplay(t *testing.T) {
	relative := sdk.New()
	target, err := relative.WithAPIP95ThresholdMS(800)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name              string
		previous, current int
		wantDefault       []string
		wantTarget        []string
	}{
		{"below", 300, 400, nil, nil},
		{"onset", 400, 800, []string{"延迟升高"}, []string{"延迟升高", "P95 达到绝对阈值"}},
		{"steady", 800, 810, nil, []string{"连续两窗 P95 达到绝对阈值"}},
		{"recovery", 810, 390, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := os.ReadFile(tc.name + ".json")
			if err != nil {
				t.Fatal(err)
			}
			for _, mode := range []struct {
				client *sdk.Client
				want   []string
			}{{relative, tc.wantDefault}, {target, tc.wantTarget}} {
				r, err := mode.client.DiagnoseJSON(context.Background(), raw)
				if err != nil {
					t.Fatal(err)
				}
				if r.Service != "checkout-demo" || len(r.Evidence) == 0 || r.Evidence[0].Tool != "api" {
					t.Fatalf("unexpected report: %+v", r)
				}
				api := r.Evidence[0]
				if api.Values["previous_p95_ms"] != tc.previous || api.Values["p95_ms"] != tc.current ||
					api.Values["requests"] != 400 || !slices.Equal(api.Signals, mode.want) {
					t.Fatalf("got %+v, want signals %v", api, mode.want)
				}
				if len(mode.want) == 0 && (len(r.Evidence) != 1 || len(r.Findings) != 0) {
					t.Fatalf("expected only an API observation: %+v", r)
				}
				t.Logf("%d → %d ms, %d requests, signals %v", tc.previous, tc.current, api.Values["requests"], api.Signals)
			}
		})
	}
}
