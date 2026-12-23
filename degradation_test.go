package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// 让未取得的 SQL 数据与原快照中的 156 条慢查询形成对照。
func TestDegradationSQL(t *testing.T) {
	s := sample(t, "slow")
	full, err := diagnose(context.Background(), s, nil)
	if err != nil || !full.Evidence.has("sql", "慢 SQL 增多") {
		t.Fatal(full, err)
	}
	r, err := diagnoseAlert(context.Background(), s, 1, func(name string) (Observation, error) {
		if name == "sql" {
			// 即使有适配器在返回错误时顺带提供数据，也不能使用。
			untrusted, _ := s.read(name)
			return untrusted, fmt.Errorf("secret: %w", circuitOpenError{tool: name})
		}
		return s.read(name)
	})
	if err != nil || len(r.Evidence) != 4 || !reflect.DeepEqual(r.Evidence, full.Evidence[:4]) || len(r.Missing) != 0 || len(r.Unavailable) != 1 {
		t.Fatal(err, r)
	}
	gap := r.Unavailable[0]
	if gap.Tool != "sql" || gap.Reason != "circuit_open" || !strings.Contains(gap.Verify, "追踪编号") {
		t.Fatal(gap)
	}
	if len(r.Findings) != 1 || !slices.Equal(r.Findings[0].Sources, []string{"db"}) || r.Findings[0].Hypothesis != "存在连接等待压力" {
		t.Fatal(r.Findings)
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"secret", "156", "慢 SQL 增多", "2750"} {
		if strings.Contains(string(data), bad) || strings.Contains(r.String(), bad) {
			t.Fatal("使用了未取得的数据", bad)
		}
	}
	r.Source = "本地模拟告警"
	t.Logf("完整报告 %d 组记录，SQL 熔断后保留 %d 组。降级报告如下\n%s", len(full.Evidence), len(r.Evidence), r.String())
}

func TestDegradationContinue(t *testing.T) {
	s := sample(t, "mysql-lock")
	delete(s.Signals, "logs")
	var route []string
	r, err := diagnoseAlert(context.Background(), s, 1, func(name string) (Observation, error) {
		route = append(route, name)
		if name == "host" || name == "sql" {
			return Observation{}, circuitOpenError{tool: name}
		}
		return s.read(name)
	})
	if err != nil || strings.Join(route, " ") != "api host logs db sql mysql" {
		t.Fatal(route, err)
	}
	if !slices.Equal(r.Missing, []string{"logs"}) || len(r.Unavailable) != 2 || r.Unavailable[0].Tool != "host" || r.Unavailable[1].Tool != "sql" {
		t.Fatal(r)
	}
	if len(r.Findings) != 1 || !slices.Equal(r.Findings[0].Sources, []string{"mysql"}) || r.Evidence.get("mysql").Values["max_lock_wait_ms"] != 2200 {
		t.Fatal(r)
	}
	t.Log("host 和 sql 熔断，logs 原本缺失。后续 mysql 工具仍读到 2200 ms 锁等待，线索只引用 mysql")
}

func TestDegradationBoundaries(t *testing.T) {
	s := sample(t, "slow")
	for _, tc := range []struct {
		name, tool string
		failure    error
		number     int
		wantGap    bool
	}{
		{"entry", "api", circuitOpenError{tool: "api"}, 1, false},
		{"invalid", "sql", errors.New("权限错误"), 3, false},
		{"canceled", "sql", context.Canceled, 3, false},
		{"retry", "sql", errTemporary, 2, false},
		{"exhausted", "sql", errTemporary, 3, true},
		{"timeout", "sql", context.DeadlineExceeded, 3, true},
		{"limit", "sql", rateLimited{after: 31 * time.Second}, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := diagnoseAlert(context.Background(), s, tc.number, func(name string) (Observation, error) {
				if name == tc.tool {
					return Observation{}, tc.failure
				}
				return s.read(name)
			})
			if tc.wantGap {
				if err != nil || len(r.Unavailable) != 1 || r.Unavailable[0].Tool != tc.tool {
					t.Fatal(err, r)
				}
			} else if !errors.Is(err, tc.failure) || len(r.Evidence) != 0 {
				t.Fatal(err, r)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := diagnoseAlert(ctx, s, 3, func(name string) (Observation, error) {
		if name == "sql" {
			cancel()
			return Observation{}, errTemporary
		}
		return s.read(name)
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := diagnoseAlert(context.Background(), s, 3, func(name string) (Observation, error) {
		if name == "sql" {
			return Observation{Tool: "db"}, nil
		}
		return s.read(name)
	}); err == nil {
		t.Fatal("错误工具结果被接受")
	}
}

func TestDegradationDelivery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "partial.db")
	h := openLab(t, builtins, path, time.Now)
	h.alerts.mu.Lock()
	h.alerts.runAttempt = guardedDiagnosis(builtins, time.Now, func(_ context.Context, s Snapshot, name string) (Observation, error) {
		if name == "sql" {
			return Observation{}, circuitOpenError{tool: name}
		}
		return s.read(name)
	})
	h.alerts.mu.Unlock()
	raw := slowBody(t)
	response := receiveAlert(t, h, alertRequest(raw, "partial"))
	if response.State != partial || !response.NeedsReview || response.TaskID == "" || response.Duplicate {
		t.Fatal(response)
	}
	v := taskStatus(t, h, response.TaskID, partial)
	if v.BlockedTool != "sql" || v.Error != "" || v.LastError != "circuit_open" || !v.NeedsReview || v.NextRetryAt != nil || !reflect.DeepEqual(*v.Report, response.Report) {
		t.Fatal(v)
	}
	stopLab(t, h)
	h = openLab(t, builtins, path, time.Now)
	if after := taskStatus(t, h, v.ID, partial); !reflect.DeepEqual(after, v) {
		t.Fatal(after)
	}
	next := receipt(t, asyncAlert(h, raw, "recovered"), 202, false)
	waitTask(t, h.alerts, next.TaskID)
	full := taskStatus(t, h, next.TaskID, succeeded)
	if full.ID == v.ID || len(full.Report.Unavailable) != 0 || !full.Report.Evidence.has("sql", "慢 SQL 增多") || full.NeedsReview {
		t.Fatal(full)
	}
	stopLab(t, h)
	h = openLab(t, builtins, path, time.Now)
	if id := receipt(t, asyncAlert(h, raw, "duplicate"), 200, true).TaskID; id != full.ID {
		t.Fatal(id)
	}
	advanceRetry(h.alerts, time.Now().Add(time.Hour))
	if history := taskStatus(t, h, v.ID, partial); !reflect.DeepEqual(history, v) {
		t.Fatal(history)
	}
	t.Log("同步 HTTP 200 返回 partial 和复核标记，重开库保留旧报告。同一快照重投获得新 ID 和完整结果，模拟 1 小时后旧 ID 仍可查")
}

func TestDegradationExistingInputs(t *testing.T) {
	for _, name := range cases() {
		s := sample(t, name)
		want, err := diagnose(context.Background(), s, nil)
		if err != nil {
			t.Fatal(name, err)
		}
		got, err := diagnoseAlert(context.Background(), s, 1, s.read)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatal(name, err, got)
		}
	}
	t.Logf("全部 %d 个内置样例在无工具故障时保留原报告，包括快照缺组", len(cases()))
}

func TestDegradationAttemptIsolation(t *testing.T) {
	h := testHandler(t, builtins)
	advanceRetry(h.alerts, time.Now())
	h.alerts.mu.Lock()
	h.alerts.runAttempt = func(ctx context.Context, s Snapshot, n int) (Report, error) {
		return diagnoseAlert(ctx, s, n, func(name string) (Observation, error) {
			if name == "sql" {
				return Observation{}, errTemporary
			}
			if name == "logs" && n == maxAttempts {
				return Observation{}, circuitOpenError{tool: name}
			}
			return s.read(name)
		})
	}
	h.alerts.mu.Unlock()
	id := receipt(t, asyncAlert(h, slowBody(t), "retry"), 202, false).TaskID
	for n := 1; n < maxAttempts; n++ {
		v := waitRetry(t, h, id, n)
		if v.Report != nil || v.BlockedTool != "" {
			t.Fatal(v)
		}
		advanceRetry(h.alerts, *v.NextRetryAt)
	}
	waitTask(t, h.alerts, id)
	v := taskStatus(t, h, id, partial)
	if v.Attempts != 3 || v.BlockedTool != "logs" || v.LastError != "dependency_unavailable" || len(v.Report.Unavailable) != 2 || v.Report.Evidence.get("logs").Tool != "" || len(v.Report.Evidence) != 3 {
		t.Fatal(v, v.Report)
	}
	t.Log("前两次等待重试时未发布报告，第三次保留 api、host、db。前两次读到的日志未混入本次报告")
}

func TestDegradationStoredState(t *testing.T) {
	rec := storedTask{taskView: taskView{ID: strings.Repeat("a", 32), State: partial, Report: &Report{}}, Environment: "lab", Rule: "slow", Finished: time.Now()}
	checkReject := func() {
		t.Helper()
		data, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeTask([]byte(rec.ID), data); err == nil {
			t.Fatal("接受了状态与工具缺口不符的记录")
		}
	}
	checkReject()
	rec.State = succeeded
	rec.Report.Unavailable = []ToolGap{{Tool: "sql", Reason: "circuit_open"}}
	checkReject()
}
