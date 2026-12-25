package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func checkSum(t *testing.T, m measurement) {
	t.Helper()
	sum := m.AcquireUS
	for _, d := range []*int64{m.QueryReturnUS, m.ConsumeUS, m.ReleaseUS} {
		if d != nil {
			if *d < 0 {
				t.Fatal("negative interval")
			}
			sum += *d
		}
	}
	if sum != m.TotalUS {
		t.Fatal("unaccounted time", sum, m.TotalUS)
	}
}

func TestScenarios(t *testing.T) {
	const pause = 10 * time.Millisecond
	for _, tc := range []struct {
		name         string
		waits, opens int64
	}{
		{"pool", 1, 0}, {"connect", 0, 1}, {"query", 0, 0}, {"rows", 0, 0}, {"timeout", 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := experiment(context.Background(), tc.name, pause)
			if err != nil {
				t.Fatal(err)
			}
			checkSum(t, s.measurement)
			if s.WaitCount != tc.waits || s.NewConnections != tc.opens {
				t.Fatalf("unexpected pool activity: %+v", s)
			}
			data, err := json.Marshal(s)
			if err != nil || strings.Contains(string(data), "SELECT") {
				t.Fatal("unexpected output")
			}
			if tc.name == "timeout" {
				if s.Outcome != "deadline_exceeded" || s.FailedAt != "acquire" || s.RowsRead != 0 || s.TotalUS != s.AcquireUS ||
					s.QueryReturnUS != nil || s.ConsumeUS != nil || s.ReleaseUS != nil || !strings.Contains(string(data), `"query_return_us":null`) {
					t.Fatal(string(data))
				}
				return
			}
			if s.Outcome != "ok" || s.FailedAt != "" || s.RowsRead != 1 || s.QueryReturnUS == nil || s.ConsumeUS == nil || s.ReleaseUS == nil {
				t.Fatal(string(data))
			}
			target := s.AcquireUS
			switch tc.name {
			case "query":
				target = *s.QueryReturnUS
			case "rows":
				target = *s.ConsumeUS
			}
			// Only check a lower bound on the injected delay. A busy runner
			// may spend arbitrarily long in any unrelated phase.
			if target < pause.Microseconds()/2 {
				t.Fatal("delay outside expected phase", string(data))
			}
		})
	}
}

var errInjected = errors.New("injected failure")

type faultConnector struct {
	*connector
	fault string
}

func (c faultConnector) Connect(ctx context.Context) (driver.Conn, error) {
	return faultConn{&localConn{c.connector}, c.fault}, nil
}

type faultConn struct {
	*localConn
	fault string
}

func (c faultConn) QueryContext(ctx context.Context, _ string, _ []driver.NamedValue) (driver.Rows, error) {
	if c.fault == "query" {
		return nil, errInjected
	}
	return &faultRows{&localRows{ctx: ctx}, c.fault}, nil
}

type faultRows struct {
	*localRows
	fault string
}

func (r *faultRows) Next(dest []driver.Value) error {
	if r.fault == "read" && r.done {
		return errInjected
	}
	err := r.localRows.Next(dest)
	if r.fault == "scan" && err == nil {
		dest[0] = "not an integer"
	}
	return err
}
func (r *faultRows) Close() error {
	if r.fault == "close" {
		return errInjected
	}
	return nil
}

func TestCleanupOnError(t *testing.T) {
	for _, fault := range []string{"query", "read", "scan", "close"} {
		t.Run(fault, func(t *testing.T) {
			db := sql.OpenDB(faultConnector{&connector{}, fault})
			defer db.Close()
			db.SetMaxOpenConns(1)
			m, err := measure(context.Background(), db)
			checkSum(t, m)
			if err == nil || (fault != "scan" && !errors.Is(err, errInjected)) || m.ReleaseUS == nil || db.Stats().InUse != 0 {
				t.Fatal(m, err)
			}
			if fault == "query" {
				if m.FailedAt != "query_return" || m.QueryReturnUS == nil || m.ConsumeUS != nil {
					t.Fatal(m)
				}
			} else if m.FailedAt != "consume" || m.ConsumeUS == nil {
				t.Fatal(m)
			}
			if fault == "read" && m.RowsRead != 1 {
				t.Fatal("lost partial progress")
			}
		})
	}
}

func TestCanceledBeforeAcquisition(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := &connector{}
	db := sql.OpenDB(c)
	defer db.Close()
	m, err := measure(ctx, db)
	if !errors.Is(err, context.Canceled) || m.FailedAt != "acquire" || m.QueryReturnUS != nil || c.opens.Load() != 0 {
		t.Fatal(m, err)
	}
	checkSum(t, m)
}

func TestRejectUnknownCase(t *testing.T) {
	if _, err := experiment(context.Background(), "unknown", 0); err == nil {
		t.Fatal("expected failure")
	}
}

// Even a driver that responds immediately cannot run on an occupied pool.
// DB.QueryContext can hit its deadline before a query reaches the driver.
func TestDBQueryContextIncludesAcquisition(t *testing.T) {
	db := sql.OpenDB(&connector{})
	defer db.Close()
	db.SetMaxOpenConns(1)
	held, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	rows, err := db.QueryContext(ctx, "SELECT 1")
	if rows != nil {
		rows.Close()
		t.Fatal("unexpected rows")
	}
	if !errors.Is(err, context.DeadlineExceeded) || db.Stats().WaitCount != 1 {
		t.Fatal(err, db.Stats())
	}
}
