package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func rolloutManifest(t *testing.T, r fleetReport, items ...fleetRolloutInput) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"schema": 1, "start": r.End.Add(-time.Duration(r.Minutes) * time.Minute), "end": r.End, "rollouts": items,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFleetRolloutTiming(t *testing.T) {
	const partial = `{"lines":100,"labeled":99,"errors":0}`
	const tiny = `{"lines":19,"labeled":19,"errors":0}`
	const empty = `{"lines":0,"labeled":0,"errors":0}`
	const high = `{"lines":121,"labeled":121,"errors":1}`
	const low = `{"lines":79,"labeled":79,"errors":1}`
	for _, tc := range []struct {
		name, before, after string
		delta               time.Duration
		want                string
	}{
		{"stable volume", fleetCleanWindow, fleetErrorWindow, 0, "aligned"},
		{"boundary 80", fleetCleanWindow, `{"lines":80,"labeled":80,"errors":1}`, 0, "aligned"},
		{"boundary 120", fleetCleanWindow, `{"lines":120,"labeled":120,"errors":1}`, 0, "aligned"},
		{"large", `{"lines":1000000000,"labeled":1000000000,"errors":0}`, `{"lines":800000000,"labeled":800000000,"errors":1}`, 0, "aligned"},
		{"both", fleetErrorWindow, fleetErrorWindow, 0, "preexisting"},
		{"quiet", fleetCleanWindow, fleetCleanWindow, 0, "no_onset"},
		{"decrease", fleetErrorWindow, fleetCleanWindow, 0, "preexisting"},
		{"small", tiny, fleetErrorWindow, 0, "low_sample"},
		{"empty", fleetCleanWindow, empty, 0, "low_sample"},
		{"shift up", fleetCleanWindow, high, 0, "volume_shift"},
		{"shift down", fleetCleanWindow, low, 0, "volume_shift"},
		{"missing before", "null", fleetErrorWindow, 0, "missing"},
		{"missing after", fleetCleanWindow, "null", 0, "missing"},
		{"incomplete before", partial, fleetErrorWindow, 0, "partial"},
		{"incomplete after", fleetCleanWindow, partial, 0, "partial"},
		{"straddling earlier", fleetCleanWindow, fleetErrorWindow, -time.Nanosecond, "mixed_window"},
		{"start of export", fleetCleanWindow, fleetErrorWindow, -10 * time.Minute, "no_baseline"},
		{"older release", fleetCleanWindow, fleetErrorWindow, -time.Hour, "no_baseline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The first and last windows differ from the two that border rollout.
			r := diagnosisFixture(t, fleetServiceInput("orders", fleetErrorWindow, tc.before, tc.after, fleetCleanWindow))
			r.Versions = []fleetVersion{{"orders", "digest_matched", strings.Repeat("b", 40)}}
			at := r.Start.Add(10*time.Minute + tc.delta).In(time.FixedZone("UTC+8", 8*3600))
			input := fleetRolloutInput{"orders", "app", strings.Repeat("a", 40), at}
			got, err := loadFleetRollouts(r, fleetFile(t, rolloutManifest(t, r, input)))
			if err != nil || len(got) != 1 {
				t.Fatal(got, err)
			}
			v := got[0]
			if v.Status != "ready" || v.Timing != tc.want || v.Head != r.Versions[0].Revision || v.Base != input.Base || !v.DeployedAt.Equal(at) || v.DeployedAt.Location() != time.UTC {
				t.Fatal(v)
			}
			if tc.delta == 0 && (v.Before != r.Services[0].Windows[1] || v.After != r.Services[0].Windows[2]) {
				t.Fatal(v)
			}
		})
	}
}

func TestFleetRolloutVersionGate(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("orders", fleetCleanWindow, fleetErrorWindow))
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	input := fleetRolloutInput{"orders", "app", a, r.Start.Add(5 * time.Minute)}
	for _, tc := range []struct{ state, rev, status, head string }{
		{"digest_matched", b, "ready", b}, {"digest_matched", a, "same_revision", a},
		{"tag_candidate", b, "unverified_version", ""}, {"conflict", b, "unverified_version", ""},
		{"ambiguous", b, "unverified_version", ""}, {"unknown", "", "unverified_version", ""},
		{"digest_matched", "HEAD", "unverified_version", ""}, {"", "", "unverified_version", ""},
	} {
		r.Versions = nil
		if tc.state != "" {
			r.Versions = []fleetVersion{{"orders", tc.state, tc.rev}}
		}
		out, err := loadFleetRollouts(r, fleetFile(t, rolloutManifest(t, r, input)))
		if err != nil || len(out) != 1 || out[0].Status != tc.status || out[0].Head != tc.head {
			t.Fatal(tc, out, err)
		}
	}
	input.DeployedAt = input.DeployedAt.Add(time.Second)
	r.Versions = []fleetVersion{{"orders", "digest_matched", b}}
	out, err := loadFleetRollouts(r, fleetFile(t, rolloutManifest(t, r, input)))
	if err != nil || len(out) != 1 || out[0].Timing != "mixed_window" || out[0].Status != "mixed_version" || out[0].Head != "" {
		t.Fatal(out, err)
	}
}

func TestFleetRolloutReject(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("orders", fleetCleanWindow, fleetErrorWindow), fleetServiceInput("billing", fleetCleanWindow, fleetErrorWindow))
	o := fleetRolloutInput{"orders", "app", strings.Repeat("a", 40), r.Start.Add(5 * time.Minute)}
	b := o
	b.Service = "billing"
	good := rolloutManifest(t, r, o)
	got, err := loadFleetRollouts(r, fleetFile(t, rolloutManifest(t, r, o, b)))
	if err != nil || len(got) != 2 || got[0].Service != "billing" || got[1].Service != "orders" {
		t.Fatal(got, err)
	}
	for _, raw := range []string{good + good, good + strings.Repeat(" ", fleetMaxBytes),
		rolloutManifest(t, r, o, o), rolloutManifest(t, r), rolloutManifest(t, r, make([]fleetRolloutInput, 17)...),
		strings.Replace(good, "orders", "unknown", 1), strings.Replace(good, "app", "gw", 1),
		strings.Replace(good, o.Base, "HEAD", 1), strings.Replace(good, o.Base, strings.Repeat("0", 40), 1),
		strings.Replace(good, `"deployed_at":"2026-01-01T00:05:00Z"`, `"deployed_at":"2026-01-01T00:10:00Z"`, 1),
		strings.Replace(good, `"start":"2026-01-01T00:05:00Z"`, `"start":"2026-01-01T00:04:00Z"`, 1),
		strings.Replace(good, "00:10:00Z", "00:11:00Z", 1),
		strings.Replace(good, `"base":`, `"base":null,"base":`, 1),
		strings.Replace(good, `"base":`, `"head":"injected","base":`, 1),
		strings.Replace(good, `"base":`, `"Base":`, 1), strings.Replace(good, `"schema":1`, `"schema":2`, 1),
	} {
		if out, err := loadFleetRollouts(r, fleetFile(t, raw)); out != nil || err != errFleetRollout {
			t.Fatal("invalid manifest accepted", err)
		}
	}
}
