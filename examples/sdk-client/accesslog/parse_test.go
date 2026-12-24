package main

import (
	"strings"
	"testing"
	"time"
)

const appSample = `{"at":"2026-01-08T14:03:00+08:00","method":"GET","route":"/orders/:id","status":200,"elapsed_ms":3200}`
const gatewaySample = "2026-01-08T06:03:00Z GET /orders/42?view=demo 200 3.200"

func TestParseEquivalentEvents(t *testing.T) {
	want := event{at: time.Date(2026, 1, 8, 6, 3, 0, 0, time.UTC), target: true, status: 200, ms: 3200}
	for format, line := range map[string]string{"app": appSample, "gateway": gatewaySample} {
		got, err := parseLine(format, []byte(line))
		if err != nil || got != want {
			t.Fatalf("%s: got %+v, %v", format, got, err)
		}
	}
}

func TestParseRouteIsolation(t *testing.T) {
	for _, path := range []string{"/orders/", "/orders/42/", "/orders/42/items", "/orders/4x", "/orders/４２", "/orders/%34%32", "/other?path=/orders/42"} {
		line := strings.Replace(gatewaySample, "/orders/42?view=demo", path, 1)
		if got, err := parseLine("gateway", []byte(line)); err != nil || got.target {
			t.Fatalf("unrelated gateway route: %+v, %v", got, err)
		}
	}
	for _, change := range [][2]string{{"GET", "POST"}, {"/orders/:id", "/orders/42"}} {
		line := strings.Replace(appSample, change[0], change[1], 1)
		if got, err := parseLine("app", []byte(line)); err != nil || got.target {
			t.Fatalf("unrelated app route: %+v, %v", got, err)
		}
	}
}

func TestParseGatewaySeconds(t *testing.T) {
	for value, ms := range map[string]int{"0": 0, "0.001": 1, "0.10": 100, "1.005": 1005, "2.3": 2300, "86400": 86400000} {
		line := strings.Replace(gatewaySample, "3.200", value, 1)
		if got, err := parseLine("gateway", []byte(line)); err != nil || got.ms != ms {
			t.Fatalf("want %d ms: got %+v, %v", ms, got, err)
		}
	}
}

func TestParseRejectsInvalidRecords(t *testing.T) {
	check := func(format, line string) {
		t.Helper()
		if got, err := parseLine(format, []byte(line)); got != (event{}) || err != errLine {
			t.Fatalf("expected empty event and sanitized error for %s", format)
		}
	}
	check("unknown", gatewaySample)
	for _, value := range []string{"-1", "3.0000", "3.", ".3", "3e0", "86400.001", "99999999999999999999", "NaN", "+1", "3s"} {
		check("gateway", strings.Replace(gatewaySample, "3.200", value, 1))
	}
	for _, change := range [][2]string{{"00Z", "00"}, {"00Z", "00+24:00"}, {"200 ", "099 "}, {"200 ", "600 "}, {"42", "%xx"}} {
		check("gateway", strings.Replace(gatewaySample, change[0], change[1], 1))
	}
	check("gateway", gatewaySample+" extra")
	for _, change := range [][2]string{
		{"3200", "null"}, {"3200", "-1"}, {"3200", "86400001"}, {"3200", "1.0"}, {"3200", `"3200"`},
		{`,"elapsed_ms":3200`, ""}, {"elapsed_ms", "ms"}, {"elapsed_ms", "status"},
		{"3200", `3200,"private":"example"`}, {"3200", `3200,"status":500`},
		{"status", "STATUS"}, {"+08:00", ""}, {"2026-01-08", "2026-02-30"},
	} {
		check("app", strings.Replace(appSample, change[0], change[1], 1))
	}
	check("app", appSample+" {}")
	check("app", appSample+" trailing")
}
