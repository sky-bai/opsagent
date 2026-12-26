// Command slogdemo emits a fixed, replayable application log export.
package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"time"
)

const service = "orders-api"

type event struct {
	time  time.Time
	level slog.Level
	msg   string
	kind  string
}

var events = []event{
	{time.Date(2026, 1, 8, 1, 30, 0, 0, time.UTC), slog.LevelInfo, "request completed", "other"},
	{time.Date(2026, 1, 8, 1, 40, 0, 0, time.UTC), slog.LevelWarn, "pool acquisition timed out", "pool_timeout"},
	{time.Date(2026, 1, 8, 1, 45, 0, 0, time.UTC), slog.LevelError, "upstream request failed", "upstream_error"},
	{time.Date(2026, 1, 8, 1, 59, 59, 0, time.UTC), slog.LevelError, "consumer failed", "consumer_error"},
}

func emit(w io.Writer) error {
	handler := slog.NewJSONHandler(w, nil)
	for _, event := range events {
		record := slog.NewRecord(event.time, event.level, event.msg, 0)
		record.AddAttrs(slog.String("service", service), slog.String("event", event.kind))
		if err := handler.Handle(context.Background(), record); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	if err := emit(os.Stdout); err != nil {
		panic(err)
	}
}
