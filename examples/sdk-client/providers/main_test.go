package main

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/sky-bai/opsagent/pkg/sdk"
)

func TestReplace(t *testing.T) {
	ctx := context.Background()
	old, err := sdk.New().WithProvider("primary", stored())
	if err != nil {
		t.Fatal(err)
	}
	rows := records()
	next, err := old.WithProvider("primary", rows)
	if err != nil {
		t.Fatal(err)
	}
	a, r, err := investigate(ctx, old)
	if err != nil || len(r.Missing) != 0 || len(r.Findings) != 1 || !slices.Equal(r.Findings[0].Sources, []string{"db", "sql"}) {
		t.Fatal(r, err)
	}
	b, s, err := investigate(ctx, next)
	if err != nil || !reflect.DeepEqual(a, b) || !reflect.DeepEqual(r, s) || b.Signals["api"]["previous_p95_ms"] != 120 || b.Signals["api"]["p95_ms"] != 3200 {
		t.Fatal(b, s, err)
	}

	// A different input distinguishes real replacement from an ignored registration.
	changed := records()
	changed[0].latencyUS = 3100000
	third, err := next.WithProvider("primary", changed)
	if err != nil {
		t.Fatal(err)
	}
	for c, want := range map[*sdk.Client]int{old: 3200, next: 3200, third: 3100} {
		snap, err := c.Collect(ctx, request())
		if err != nil || snap.Signals["api"]["p95_ms"] != want {
			t.Fatal(snap, err)
		}
	}
}

func TestRejectInexactDuration(t *testing.T) {
	rows := records()
	rows[0].latencyUS++
	c, err := sdk.New().WithProvider("primary", rows)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Collect(context.Background(), request()); !errors.Is(err, sdk.ErrFetch) {
		t.Fatal(err)
	}
}
