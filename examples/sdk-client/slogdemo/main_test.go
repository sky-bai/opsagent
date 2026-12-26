package main

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/sky-bai/opsagent/pkg/applog"
)

func TestEmitIsReplayableByAppLogReader(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer
	if err := emit(&output); err != nil {
		t.Fatal(err)
	}
	result, err := applog.Read(context.Background(), &output, applog.Options{
		Service:  service,
		End:      time.Date(2026, 1, 8, 2, 0, 0, 0, time.UTC),
		Duration: 30 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Matched != 4 || result.Outside != 0 || result.Other != 1 ||
		result.PoolTimeouts != 1 || result.UpstreamErrors != 1 || result.ConsumerErrors != 1 {
		t.Fatalf("unexpected result: %+v", result)
	}
}
