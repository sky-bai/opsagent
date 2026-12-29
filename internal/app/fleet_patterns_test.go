package app

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func fleetPatternInput(rows ...string) string {
	return `{"schema":1,"start":"2026-01-01T00:00:00Z","end":"2026-01-01T00:10:00Z","rows":[` + strings.Join(rows, ",") + `]}`
}

func TestFleetPatternFixture(t *testing.T) {
	input, err := readExport("../../examples/fleet/windows.json", readFleet)
	if err != nil {
		t.Fatal(err)
	}
	p, err := analyzeFleetPatterns(input.analyze(), "../../examples/fleet/signals.json")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	var text strings.Builder
	for _, v := range p {
		if v.Count <= 0 || v.Note == "" {
			t.Fatal(v)
		}
		got = append(got, fmt.Sprintf("%s/%d/%s/%d", v.Service, v.Window, v.Kind, v.Count))
		v.writeText(&text)
	}
	want := []string{
		"orders/1/invalid_input/2", "orders/1/timeout/1", "orders/1/rejected/1", "orders/1/unclassified/1",
		"orders/3/invalid_input/2", "payments/3/timeout/7", "payments/3/unclassified/1", "payments/3/retry_storm/6",
		"shipping/2/timeout/3", "shipping/2/unclassified/1", "shipping/2/job_anomaly/2",
	}
	if !slices.Equal(got, want) || !strings.Contains(text.String(), "payments 第 3 窗 retry_storm 6") || !strings.Contains(text.String(), "未启动 1") {
		t.Fatal(got, text.String())
	}
}

func TestFleetPatternEvidence(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetErrorWindow, fleetCleanWindow), fleetServiceInput("b", "null", fleetZeroWindow))
	row := `{"service":"a","window":1,"errors":5,"invalid_input":1,"timeout":0,"rejected":0}`
	empty := `{"service":"b","window":2,"errors":0,"invalid_input":0,"timeout":0,"rejected":0`
	for _, tc := range []struct {
		extra, kind string
		count       int
	}{
		{"", "", 0},
		{`,"jobs_expected":0,"jobs_started":0,"jobs_failed":0`, "", 0},
		{`,"jobs_expected":3,"jobs_started":3,"jobs_failed":0`, "", 0},
		{`,"jobs_expected":3,"jobs_started":3,"jobs_failed":1`, "job_anomaly", 1},
		{`,"jobs_expected":3,"jobs_started":0,"jobs_failed":0`, "job_anomaly", 3},
		{`,"retries":0,"retry_operations":0`, "", 0},
		{`,"retries":5,"retry_operations":1`, "", 0},
		{`,"retries":8,"retry_operations":3`, "", 0},
		{`,"retries":6,"retry_operations":2`, "retry_storm", 6},
		{`,"retries":1000000000,"retry_operations":1000000000`, "", 0},
	} {
		b := empty + tc.extra + "}"
		v, err := analyzeFleetPatterns(r, fleetFile(t, fleetPatternInput(b, row)))
		if err != nil || len(v) < 2 || v[0].Kind != "invalid_input" || v[1].Kind != "unclassified" || v[1].Count != 4 {
			t.Fatal(tc, v, err)
		}
		if tc.kind == "" && len(v) != 2 || tc.kind != "" && (len(v) != 3 || v[2].Kind != tc.kind || v[2].Count != tc.count) {
			t.Fatal(tc, v)
		}
		w, err := analyzeFleetPatterns(r, fleetFile(t, fleetPatternInput(row, b)))
		if err != nil || !reflect.DeepEqual(v, w) {
			t.Fatal("ordering", tc, err)
		}
	}
	if got, err := analyzeFleetPatterns(r, fleetFile(t, fleetPatternInput())); err != nil || len(got) != 0 {
		t.Fatal("missing rows inferred signals", got, err)
	}
}

func TestFleetPatternBurst(t *testing.T) {
	high := `{"lines":100,"labeled":100,"errors":20}`
	const row = `{"service":"a","window":2,"errors":20,"invalid_input":0,"timeout":20,"rejected":0}`
	for _, tc := range []struct {
		prev  string
		burst bool
	}{
		{fleetCleanWindow, true}, {fleetErrorWindow, true}, {fleetPartialWindow, false}, {fleetZeroWindow, false}, {"null", false},
		{`{"lines":20,"labeled":20,"errors":2}`, true},
		{`{"lines":19,"labeled":19,"errors":0}`, false},
		{`{"lines":20,"labeled":20,"errors":3}`, false},
		{`{"lines":100,"labeled":100,"errors":7}`, false},
		{`{"lines":500,"labeled":500,"errors":0}`, false},
	} {
		r := diagnosisFixture(t, fleetServiceInput("a", tc.prev, high))
		v, err := analyzeFleetPatterns(r, fleetFile(t, fleetPatternInput(row)))
		if err != nil || len(v) == 0 || v[0].Kind != "timeout" {
			t.Fatal(tc, v, err)
		}
		if tc.burst && (len(v) != 2 || v[1].Kind != "burst" || v[1].Count != 20) || !tc.burst && len(v) != 1 {
			t.Fatal(tc, v)
		}
	}
	if fleetBurst(&fleetWindow{100, 100, 0}, &fleetWindow{100, 99, 50}) || fleetBurst(&fleetWindow{100, 100, 0}, &fleetWindow{100, 100, 19}) {
		t.Fatal("incomplete or small window")
	}
}

func TestFleetPatternReject(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetErrorWindow, "null"))
	const row = `{"service":"a","window":1,"errors":5,"invalid_input":1,"timeout":2,"rejected":2}`
	base := fleetPatternInput(row)
	invalid := []string{fleetPatternInput(row, row), base + "{}", base + strings.Repeat(" ", fleetMaxBytes+1-len(base)), strings.Replace(base, `"rows"`, `"raw"`, 1)}
	for _, change := range [][2]string{
		{`"schema":1`, `"schema":2`}, {`"schema":1`, `"schema":1,"schema":1`}, {"00:00:00Z", "00:05:00Z"}, {"00:10:00Z", "00:15:00Z"},
		{`"a"`, `"b"`}, {"window", "Window"}, {`"window":1`, `"window":2`}, {`"window":1`, `"window":0`}, {`"window":1`, `"window":3`},
		{`"errors":5`, `"errors":4`}, {`"invalid_input":1`, `"invalid_input":2`}, {`"timeout":2`, `"timeout":-1`}, {`"timeout":2`, `"timeout":null`},
		{`"timeout":2`, `"timeout":9223372036854775807`}, {`"timeout":2`, `"timeout":2,"timeout":2`}, {`"timeout":2`, `"timeout":2.1`},
		{`"errors":5,`, ""}, {`"invalid_input":1,`, ""}, {`"timeout":2,`, ""}, {`,"rejected":2`, ""},
	} {
		invalid = append(invalid, strings.Replace(base, change[0], change[1], 1))
	}
	for _, extra := range []string{
		`"detail":"private-marker"`, `"jobs_expected":0`, `"jobs_started":1,"jobs_failed":1`, `"jobs_expected":2,"jobs_started":1,"jobs_failed":2`,
		`"jobs_expected":1,"jobs_started":2,"jobs_failed":1`, `"jobs_expected":1000000001,"jobs_started":1,"jobs_failed":1`,
		`"retries":5`, `"retry_operations":1`, `"retries":6,"retry_operations":0`, `"retries":1,"retry_operations":2`,
		`"retries":7,"retry_operations":-1`, `"retries":1000000001,"retry_operations":1`,
	} {
		invalid = append(invalid, fleetPatternInput(strings.TrimSuffix(row, "}")+","+extra+"}"))
	}
	for i, raw := range invalid {
		if got, err := analyzeFleetPatterns(r, fleetFile(t, raw)); got != nil || !errors.Is(err, errFleetSignals) || strings.Contains(err.Error(), "private-marker") {
			t.Fatal(i, got, err)
		}
	}
}

func TestFleetStatusGroups(t *testing.T) {
	r := diagnosisFixture(t, fleetServiceInput("a", fleetErrorWindow, fleetCleanWindow))
	check := func(group string) ([]fleetPattern, error) {
		row := `{"service":"a","window":1,"errors":5,"status_groups":` + group + "}"
		return analyzeFleetPatterns(r, fleetFile(t, fleetPatternInput(row)))
	}
	got, err := check(`[{"grpc_code":3,"count":1},{"http_status":504,"count":1},{"grpc_code":8,"count":1},{"http_status":500,"count":2}]`)
	if err != nil || len(got) != 4 || got[3].Count != 2 || got[3].Kind != "unclassified" {
		t.Fatal(got, err)
	}
	for _, bad := range []string{`[{"http_status":200,"count":2}]`, `[{"grpc_code":17,"count":1}]`, `[{"grpc_code":4,"count":6}]`, `[{"http_status":400,"grpc_code":3,"count":1}]`, `[],"timeout":1`, `[{"grpc_code":4,"count":2},{"grpc_code":4,"count":1}]`, `[{"count":2}]`} {
		if _, err := check(bad); err == nil {
			t.Error(bad)
		}
	}
}
