package main

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/sky-bai/opsagent/pkg/sdk"
)

func TestOrders(t *testing.T) {
	c := sdk.New()
	ctx := context.Background()
	t.Run("slow", func(t *testing.T) {
		s := orders()
		r, err := c.Diagnose(ctx, s)
		if err != nil || r.Service != s.Service || len(r.Findings) == 0 || !slices.Equal(r.Findings[0].Sources, []string{"db", "sql"}) || len(r.Missing) != 0 {
			t.Fatalf("full: %+v, %v", r, err)
		}
	})
	t.Run("zero", func(t *testing.T) {
		s := orders()
		s.Signals["sql"] = map[string]int{"previous_count": 3, "count": 0, "max_ms": 0}
		r, err := c.Diagnose(ctx, s)
		if err != nil || len(r.Missing) != 0 || len(r.Findings) == 0 || !slices.Equal(r.Findings[0].Sources, []string{"db"}) {
			t.Fatalf("zero: %+v, %v", r, err)
		}
		for _, o := range r.Evidence {
			if count, ok := o.Values["count"]; o.Tool == "sql" && !o.Missing && ok && count == 0 && len(o.Signals) == 0 {
				return
			}
		}
		t.Fatal("expected a SQL observation without an alert")
	})
	t.Run("missing", func(t *testing.T) {
		s := orders()
		delete(s.Signals, "sql")
		r, err := c.Diagnose(ctx, s)
		if err != nil || !slices.Equal(r.Missing, []string{"sql"}) {
			t.Fatalf("missing: %+v, %v", r, err)
		}
	})
	t.Run("partial", func(t *testing.T) {
		s := orders()
		s.Signals["sql"] = map[string]int{"count": 0}
		if _, err := c.Diagnose(ctx, s); !errors.Is(err, sdk.ErrInvalidSnapshot) {
			t.Fatalf("partial group: %v", err)
		}
	})
}
