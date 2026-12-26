package sdk_test

import (
	"context"
	"errors"
	"testing"

	"github.com/sky-bai/opsagent/pkg/provider"
	"github.com/sky-bai/opsagent/pkg/sdk"
)

func TestAPIP95ClientIsolation(t *testing.T) {
	base := sdk.New()
	for _, n := range []int{-1, 0, 1_000_000_001} {
		if _, err := base.WithAPIP95ThresholdMS(n); err == nil {
			t.Fatalf("accepted %d", n)
		}
	}
	withThreshold := func(c *sdk.Client) *sdk.Client {
		t.Helper()
		next, err := c.WithAPIP95ThresholdMS(130)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	p := fetchFunc(func(context.Context, provider.Query) (provider.Window, error) {
		return provider.Window{}, errors.New("test source")
	})
	withProvider := func(c *sdk.Client) *sdk.Client {
		t.Helper()
		next, err := c.WithProvider("primary", p)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	ctx := context.Background()
	raw, s := fixture(t, "quiet")
	for _, c := range []*sdk.Client{withThreshold(withProvider(base)), withProvider(withThreshold(base))} {
		if _, err := c.Collect(ctx, collectRequest()); !errors.Is(err, sdk.ErrFetch) {
			t.Fatal(err)
		}
		r, err := c.Diagnose(ctx, s)
		if err != nil || len(r.Findings) != 1 || len(r.Evidence[0].Signals) != 1 {
			t.Fatal(r, err)
		}
	}
	r, err := base.DiagnoseJSON(ctx, raw)
	if err != nil || len(r.Findings) != 0 || len(r.Evidence) != 1 || len(r.Evidence[0].Signals) != 0 {
		t.Fatal(r, err)
	}
}
