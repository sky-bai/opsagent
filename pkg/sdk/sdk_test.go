package sdk_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/sky-bai/opsagent/examples"
	"github.com/sky-bai/opsagent/pkg/sdk"
)

func fixture(t *testing.T, name string) ([]byte, sdk.Snapshot) {
	t.Helper()
	raw, err := examples.Snapshots().ReadFile(name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var s sdk.Snapshot
	if err = json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return raw, s
}

func TestStrictSnapshot(t *testing.T) {
	c := sdk.New()
	ctx := context.Background()
	raw, s := fixture(t, "quiet")
	replace := func(old, new string) []byte {
		t.Helper()
		if !bytes.Contains(raw, []byte(old)) {
			t.Fatal("bad fixture substitution", old)
		}
		return bytes.Replace(raw, []byte(old), []byte(new), 1)
	}
	for name, b := range map[string][]byte{
		"duplicate":   replace(`"minutes": 10`, `"minutes": 10, "minutes": 10`),
		"null":        replace(`"errors_5xx": 1`, `"errors_5xx": null`),
		"cross-field": replace(`"errors_5xx": 1`, `"errors_5xx": 1001`),
		"unknown":     replace(`"minutes"`, `"extra": 0, "minutes"`),
		"trailing":    append(bytes.Clone(raw), '1'),
		"oversize":    append(bytes.Clone(raw), bytes.Repeat([]byte(" "), (64<<10)+1-len(raw))...),
		"empty":       nil,
	} {
		t.Run(name, func(t *testing.T) {
			r, err := c.DiagnoseJSON(ctx, b)
			if !errors.Is(err, sdk.ErrInvalidSnapshot) || !reflect.DeepEqual(r, sdk.Report{}) {
				t.Fatalf("%+v, %v", r, err)
			}
		})
	}
	if _, err := c.DiagnoseJSON(ctx, append(raw, bytes.Repeat([]byte(" "), (64<<10)-len(raw))...)); err != nil {
		t.Fatal(err)
	}
	s.Start = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := c.Diagnose(ctx, s); !errors.Is(err, sdk.ErrInvalidSnapshot) {
		t.Fatal(err)
	}
}

func TestContext(t *testing.T) {
	raw, s := fixture(t, "slow")
	var c sdk.Client
	check := func(ctx context.Context, want error) {
		t.Helper()
		r, err := c.Diagnose(ctx, s)
		if !errors.Is(err, want) || !reflect.DeepEqual(r, sdk.Report{}) {
			t.Fatalf("%+v, %v", r, err)
		}
		r, err = c.DiagnoseJSON(ctx, raw)
		if !errors.Is(err, want) || !reflect.DeepEqual(r, sdk.Report{}) {
			t.Fatalf("%+v, %v", r, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	check(ctx, context.Canceled)
	ctx, cancel = context.WithDeadline(context.Background(), time.Unix(1, 0))
	defer cancel()
	check(ctx, context.DeadlineExceeded)
}

func TestMissingAndZero(t *testing.T) {
	_, s := fixture(t, "missing")
	c := sdk.New()
	ctx := context.Background()
	r, err := c.Diagnose(ctx, s)
	if err != nil || !slices.Equal(r.Missing, []string{"logs", "db", "sql"}) {
		t.Fatalf("%+v, %v", r, err)
	}
	s.Signals["logs"] = map[string]int{"pool_timeouts": 0, "upstream_errors": 0, "consumer_errors": 0}
	r, err = c.Diagnose(ctx, s)
	if err != nil || !slices.Equal(r.Missing, []string{"db", "sql"}) || len(r.Evidence) < 3 || r.Evidence[2].Missing || !reflect.DeepEqual(r.Evidence[2].Values, s.Signals["logs"]) {
		t.Fatalf("%+v, %v", r, err)
	}
}

func TestIndependentReports(t *testing.T) {
	raw, s := fixture(t, "slow")
	c := sdk.New()
	ctx := context.Background()
	want, err := c.DiagnoseJSON(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		t.Run("caller", func(t *testing.T) {
			t.Parallel()
			r, err := c.Diagnose(ctx, s)
			if err != nil || !reflect.DeepEqual(r, want) {
				t.Fatalf("%+v, %v", r, err)
			}
			r.Evidence[0].Values["p95_ms"] = 0
			r.Evidence[0].Signals[0] = "edited"
			r.Findings[0].Sources[0] = "edited"
			if s.Signals["api"]["p95_ms"] != 3200 || reflect.DeepEqual(r, want) {
				t.Fatal("shared result")
			}
		})
	}
}
