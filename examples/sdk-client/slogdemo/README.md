# Go slog application log export

Emit four fictional `orders-api` events with the standard-library `log/slog`
JSON handler, then replay the bytes through the public application log reader.
The clock is fixed so the output is deterministic. No server, model or extra
dependency is required.

From the repository root:

```sh
(cd examples/sdk-client && GOWORK=off go test -mod=readonly -count=1 ./slogdemo)
(cd examples/sdk-client && GOWORK=off go run ./slogdemo) > /tmp/events.jsonl
go run ./cmd/opsagent diagnose --source app --service orders-api \
  --file /tmp/events.jsonl --duration 30m --end 2026-01-08T02:00:00Z --json
```

The test expects one `other`, `pool_timeout`, `upstream_error` and
`consumer_error` event. Each record has one RFC3339 `time`, plus `service` and
`event`; the classification comes from `event`, not the message text.
