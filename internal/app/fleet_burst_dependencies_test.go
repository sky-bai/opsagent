package app

import (
	"slices"
	"strings"
	"testing"
)

const burstWorkerRow = `{"service":"worker","lines":"7","deadlines":"3","slow_queries":"5","health_failures":"1","fallbacks":"2"}` + "\n"

func TestBurstDependencyScope(t *testing.T) {
	q := burstDependencyQuery([]string{"api", "worker"})
	if !strings.HasPrefix(q, `service:in("api","worker") | stats by (service) count() as lines`) || strings.Count(q, "| stats") != 1 || strings.Count(q, "count() if") != 9 {
		t.Fatal("expected one server-side aggregate scoped to exact aliases")
	}
	for _, fragment := range []string{
		`error:~"(?i)deadline exceeded" OR _msg:~"(?i)deadline exceeded"`,
		`_msg:="slow query"`, `_msg:="database health check failed"`, "失败|熔断",
		" as deadlines", " as slow_queries", " as health_failures", " as fallbacks", " as query_timeouts", " as health_timeouts", " as pool_timeouts", " as connection_limits", " as lock_errors",
	} {
		if !strings.Contains(q, fragment) {
			t.Errorf("missing fixed detector %q", fragment)
		}
	}
	for _, scope := range [][]string{nil, {""}, {"api", "api"}, {"api", "*"}, {`a") OR *`}, {strings.Repeat("x", 64)}} {
		if burstDependencyQuery(scope) != "" {
			t.Error("accepted unsafe scope")
		}
		if _, err := parseBurstDependencies(nil, scope); err == nil {
			t.Error("accepted response for unsafe scope")
		}
	}
}

func TestBurstDependenciesObservedOnly(t *testing.T) {
	api := `{"service":"api","lines":"1","deadlines":"0","slow_queries":"0","health_failures":"0","fallbacks":"0"}` + "\n"
	names := []string{"api", "missing", "worker"}
	got, err := parseBurstDependencies([]byte(burstWorkerRow+api), names)
	// A single line can have multiple signals. Total signals can exceed lines.
	want := []burstDependency{{Service: "api", Lines: 1}, {Service: "worker", Lines: 7, Deadlines: 3, SlowQueries: 5, HealthFailures: 1, Fallbacks: 2}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("want only observed services, got %v (%v)", got, err)
	}
	if rows, err := parseBurstDependencies(nil, names); err != nil || len(rows) != 0 {
		t.Fatal("an empty observation cannot establish a healthy service")
	}
}

func TestBurstDependenciesRejectEntireInvalidBatch(t *testing.T) {
	replace := func(old, val string) string { return strings.Replace(burstWorkerRow, old, val, 1) }
	bad := []string{
		strings.TrimSpace(burstWorkerRow), burstWorkerRow + "\n", burstWorkerRow + burstWorkerRow,
		replace("worker", "unknown"), replace(`"lines":"7"`, `"lines":"0"`),
		replace(`"lines":"7",`, ""), replace(`"fallbacks"`, `"Fallbacks"`),
		replace(`"fallbacks"`, `"deadlines"`), replace("}", `,"_msg":"sensitive"}`),
		replace(`"2"`, "null"), replace(`"2"`, "2"), replace(`"2"`, `"02"`),
		replace(`"2"`, `"-1"`), replace(`"2"`, `"1.0"`), replace(`"2"`, `"8"`),
		replace(`"7"`, `"1000000001"`), replace(`"7"`, `"18446744073709551616"`),
	}
	for i, row := range bad {
		first := replace("worker", "api")
		got, err := parseBurstDependencies([]byte(first+row), []string{"api", "worker"})
		if got != nil || err == nil || strings.Contains(err.Error(), "sensitive") {
			t.Errorf("case %d: invalid response must be rejected without echoing values", i)
		}
	}
}
