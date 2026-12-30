package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBurstRoutesScope(t *testing.T) {
	const one = `{"endpoint":"/orders","total":"300","slow":"30","focus":"100","affected":"30"}` + "\n"
	const two = `{"endpoint":"/hidden","total":"300","slow":"10","focus":"100","affected":"10"}` + "\n"
	const steady = `{"endpoint":"/search","total":"300","slow":"45","focus":"100","affected":"15"}` + "\n"
	const small = `{"endpoint":"/other","total":"19","slow":"7","focus":"19","affected":"7"}` + "\n"
	for _, tc := range []struct {
		rows, kind                                       string
		requests, slow, total, allSlow, checked, changed int
	}{
		{one + two, "all_observed", 200, 40, 600, 40, 2, 2},
		{one + steady, "single", 200, 45, 600, 75, 2, 1},
		{two + one + small, "multiple", 219, 47, 619, 47, 2, 2},
		{steady + small, "undetermined", 119, 22, 319, 52, 1, 0},
	} {
		p := burstPeak{Requests: tc.requests, Slow: tc.slow, WindowRequests: tc.total, WindowSlow: tc.allSlow}
		v := parseBurstRoutes([]byte(tc.rows), p, []string{"/orders"})
		if v == nil || v.Scope != tc.kind || v.Comparable != tc.checked || v.Affected != tc.changed {
			t.Fatalf("%+v", v)
		}
		data, _ := json.Marshal(v)
		if strings.Contains(string(data)+v.message(), "/hidden") {
			t.Fatal("unapproved path escaped")
		}
	}
	p := burstPeak{Requests: 100, Slow: 30, WindowRequests: 300, WindowSlow: 30}
	for _, bad := range []string{one + two, one + one, strings.TrimSpace(one), strings.Replace(one, "/orders", "/orders?secret", 1), strings.Replace(one, "300", "301", 1), strings.Replace(one, "30\"", "20\"", 1), strings.Replace(one, "}", `,"uri":"invalid"}`, 1)} {
		if parseBurstRoutes([]byte(bad), p, nil) != nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
func TestBurstRoutesQuery(t *testing.T) {
	p := burstPeak{Start: time.Date(2026, 1, 1, 0, 7, 10, 0, time.UTC)}
	p.End = p.Start.Add(30 * time.Second)
	q := burstRouteQuery("api", p)
	if !strings.Contains(q, "from uri | stats by (endpoint)") || !strings.Contains(q, "_time:[2026-01-01T00:07:10Z,2026-01-01T00:07:40Z)") || burstRouteQuery("*", p) != "" {
		t.Fatal(q)
	}
}
