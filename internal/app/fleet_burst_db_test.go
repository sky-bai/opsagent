package app

import (
	"strings"
	"testing"
)

func TestBurstDatabaseEvidence(t *testing.T) {
	const fields = `,"query_timeouts":"2","health_timeouts":"1","pool_timeouts":"0","connection_limits":"0","lock_errors":"0"`
	row := strings.Replace(burstWorkerRow, "}", fields+"}", 1)
	parse := func(raw string) string {
		t.Helper()
		deps, err := parseBurstDependencies([]byte(raw), []string{"worker"})
		if err != nil {
			t.Fatal(err)
		}
		return (burstReport{Dependencies: deps}).databaseFinding()
	}
	if got := parse(row); !strings.Contains(got, "查询超时") || !strings.Contains(got, "健康检查超时") || strings.Contains(got, "连接池") || strings.Contains(got, "根因") {
		t.Fatal(got)
	}
	if got := parse(burstWorkerRow); strings.Contains(got, "连接池") || strings.Contains(got, "超时") {
		t.Fatal(got)
	}
	for key, expected := range map[string]string{"pool_timeouts": "等待数据库连接超时", "connection_limits": "连接数限制", "lock_errors": "锁"} {
		v := strings.Replace(row, `"`+key+`":"0"`, `"`+key+`":"1"`, 1)
		if got := parse(v); !strings.Contains(got, expected) {
			t.Error(got)
		}
	}
	for _, bad := range []string{strings.Replace(row, `,"lock_errors":"0"`, "", 1), strings.Replace(row, `"health_timeouts":"1"`, `"health_timeouts":"2"`, 1), strings.Replace(row, `"pool_timeouts":"0"`, `"pool_timeouts":"8"`, 1)} {
		if _, err := parseBurstDependencies([]byte(bad), []string{"worker"}); err == nil {
			t.Fatal("accepted inconsistent counts")
		}
	}
}

func TestBurstDatabaseLinks(t *testing.T) {
	const row = `{"distinct_slow":"7","timed_out":"5","database":"3","database_errors":"2"}`
	v := parseBurstLinks([]byte(row), 7)
	if v == nil || v.DatabaseErrors == nil || *v.DatabaseErrors != 2 {
		t.Fatal(v)
	}
	if parseBurstLinks([]byte(strings.Replace(row, `"2"`, `"8"`, 1)), 7) != nil {
		t.Fatal("accepted impossible overlap")
	}
	old := parseBurstLinks([]byte(strings.Replace(row, `,"database_errors":"2"`, "", 1)), 7)
	if old == nil || old.DatabaseErrors != nil {
		t.Fatal("old replay has no db error checks")
	}
	q := burstLinkQuery([]string{"entry", "worker"})
	if !strings.Contains(q, "slow:>0 AND db_error:>0") || !strings.Contains(q, dbPoolTimeout) || !strings.Contains(q, dbLockError) {
		t.Fatal("missing server-side intersection")
	}
}
