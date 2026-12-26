# OpsAgent usage guide

[Monitor incidents and browse the local dashboard](monitor.md#english) · v0.4.0

[Back to project](../README.en.md) · [中文使用指南](guide.md) · [Architecture in Chinese](../ARCHITECTURE.md) · [Design notes in Chinese](../DESIGN.md) · [Contributing](../CONTRIBUTING.md)

OpsAgent is a Go command-line tool and loopback HTTP service for read-only incident triage. It records which metrics it checked, identifies missing evidence and suggests follow-up checks. Findings are hypotheses to verify. The project is an early development preview with offline rules and optional model assistance.

[![CI](https://github.com/sky-bai/opsagent/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/sky-bai/opsagent/actions/workflows/ci.yml) · [Apache-2.0](../LICENSE) · [Roadmap](../ROADMAP.md) · [Changelog](../CHANGELOG.md) · [Security](../SECURITY.md) · [Third-party notices](../THIRD_PARTY_NOTICES.md)

Run commands from the repository root unless a section specifies a different directory.

## Quick start

[Read local Nginx logs](../examples/nginx#english) · [Redact logs, sample Linux and investigate a slow API](../examples/incident#english)

**Choose a version.** This page tracks `main`. The [v0.4.0 CLI](https://github.com/sky-bai/opsagent/releases/tag/v0.4.0) includes `drill`, `replan` and `team`. See the [tagged guide](https://github.com/sky-bai/opsagent/blob/v0.4.0/docs/guide.en.md) for matching commands. Build the [MCP example](../examples/mcp-stdio) separately from source with Go 1.25+.

Download a [v0.4.0 archive](https://github.com/sky-bai/opsagent/releases/tag/v0.4.0) for Linux or macOS on amd64 or arm64. [Verify the checksum](../RELEASING.md) before running `./opsagent -case slow`. The offline replay image targets Linux amd64.

```sh
docker run --rm --read-only --network=none ghcr.io/sky-bai/opsagent:v0.4.0 -case slow
```

### Compare three offline reports

Use the unpacked binary, or replace `./opsagent` with `go run ./cmd/opsagent` in the source tree. The fixtures require no accounts, running services or models.

| Command | Check the JSON | Interpretation |
| --- | --- | --- |
| `./opsagent -case slow -json` | API P95 rises from 120 to 3,200 ms. The first finding cites `db` and `sql`. | Investigate database waits and slow queries. The cause is still unconfirmed. |
| `./opsagent -case missing -json` | `missing` lists `logs`, `db` and `sql`. | The values are unknown. |
| `./opsagent -case quiet -json` | `evidence` contains just `api`, with a P95 of 145 ms. | The entry check stopped before examining other components. |

With Bash and jq, run `bash scripts/check-quickstart.sh ./opsagent` from the current source root. You can also pass the absolute path to an unpacked binary. For any mismatch, [report](../CONTRIBUTING.md) the version, command, expected fields and actual fields using only fictional data.

[Single-service CRI logs, incremental reads and rotation gaps](../examples/cri#english)

[Business outcomes and HTTP errors](../examples/outcomes#english) · [Runtime footprint](resources.md)

### Sustained API latency (source checkout)

Run these from the repository root. The v0.4.0 binaries predate this option.

```sh
go run ./cmd/opsagent -file examples/incidents/device-command-polling/incident.json
go run ./cmd/opsagent -file examples/incidents/device-command-polling/incident.json --api-p95-ms 1500
go run ./cmd/opsagent diagnose --file examples/nginx/timed.jsonl --duration 30m --route '/orders/:id' --api-p95-ms 1500
```

In [Case 001](../examples/incidents/device-command-polling#english), P95 rises from 1,700 to 1,710 ms. The default check requires at least 500 ms and a doubling. With a 1,500 ms target the second command flags both windows. If only the current window reaches the target, the signal describes a single breach. Below target the absolute signal clears. The relative and 5xx checks still run independently. Latency alone cannot identify the cause.

`--api-p95-ms` accepts 1 to 1,000,000,000 integer milliseconds. Omit it to disable the absolute check. Both windows must be valid. With zero previous P95, Nginx replay returns summaries only, the SDK rejects the snapshot and the [monitor](monitor.md#english) marks the source missing. In Go use `client, err := sdk.New().WithAPIP95ThresholdMS(1500)`. Check the error before calling `client.DiagnoseJSON(ctx, raw)`. Provider registrations are preserved and the original client is unchanged.

The third command filters a route template. Each window reports its sample count and P50, P95 and P99 in milliseconds, using one-based nearest rank `ceil(p × n / 100)`. With just three current requests, both P95 and P99 equal the maximum. Treat small samples cautiously. P50 and P99 stay out of the strict snapshot schema.

### From source

Start with Go 1.22 or later. The first build may download Go modules. The following commands use fictional examples and require no model or credentials.

```sh
git clone https://github.com/sky-bai/opsagent.git
cd opsagent
go run ./cmd/opsagent -case slow
go run . -case missing -json
go run . collect -case slow -at 2026-01-08T14:17:00+08:00
go run . eval -check
go test ./...
```

Build with `go build -o opsagent ./cmd/opsagent`. The root command `go run .` remains available and shares the same implementation. Run `go test ./...` to include the internal packages.

In the slow example, request P95 rises from 120 to 3,200 ms while database waits and slow queries increase. Compare the missing example to see how the report handles unavailable evidence. The collect command starts a temporary loopback HTTP server with synthetic metrics. It does not query a production monitoring system. Tests require loopback networking.

### How it works

```mermaid
flowchart LR
    p["Custom metric provider"] --> c["Window checks"]
    c --> s["Snapshot"]
    f["Examples or sanitized file"] --> s
    s --> d["Read-only diagnosis"]
    d --> r["Evidence, gaps and next checks"]
```

## Collaborative diagnosis

Run `go run . team` to compare a single planner with two in-process rule-based specialists. They share log evidence and take turns spending a common read budget. Try `-budget 6 -first database` or inject an isolated failure with `-fault cache -json`.

`experience` stores only explicitly confirmed fictional cases in a dedicated local bbolt file. Retrieval uses observed signals and one exact scoped key. `skill -decision repeat` demonstrates an in-memory approval gate for a simulated verification ticket. There is no external action. See [examples and limits](guide.md#协作排查实验).

`go run . compare -budget 5` reports evidence coverage, requests, known tokens and elapsed time across four synthetic cases and four offline strategies. Only explicit `compare -live -models name1,name2` adds two single-agent cloud rankers via Ollama Cloud with `OLLAMA_API_KEY`. This sends fictional observations, candidate checks and remaining budget for up to eight potentially billable requests. Check stop reasons before interpreting scores. Coverage does not establish diagnostic accuracy.

## Dynamic planning

Run `go run . replan -static` and `go run . replan` against the same fictional incident and five-read budget. The first three observations are identical. Redis timeouts unlock a cache check. A low hit rate unlocks a count of database queries tagged as cache fallbacks. `-case control`, `-case normal-hit` and `-case missing` isolate the two triggers and missing data. `-budget 7 -json` shows revisions, observations, unread checks and the stop reason. The demo adds synthetic counters only within this command.

Offline rules put the newly available check first. Only explicit `-live` uses `OLLAMA_API_KEY` for up to two potentially billable Ollama Cloud ranking requests with fictional observations, candidate names and the remaining budget. Go requires a permutation of the approved checks. Invalid output, cloud errors, unknown usage or 1,200 known tokens stop execution. The last response can exceed this threshold. Check `stop_reason` even on a normal process exit. [Walkthrough](guide.md#动态任务规划) · [Implementation](../internal/app/replan.go)

## Offline incident drill

From the current source, run `go run . drill` for latency, HTTP errors, queue backlog and network pressure. Each incident shares one evidence trail across constrained tool selection, case retrieval, hypothesis ranking and review. The planner simulates function calls locally. No model requests are made.

Use `go run . drill -case slow -json` for the full trace as an array. `-max-rounds 1` limits simulated choices, while rules finish the remaining checks. `-file` accepts one sanitized local snapshot and disables built-in incident history. `checks_complete` describes the checks performed. A cause still needs verification. `missing_evidence` and `no_candidate` suppress prioritization. See the [Chinese walkthrough](guide.md#端到端故障演练).

## Collection settings

From the root, preview the [example YAML](../configs/collect.example.yaml) without starting a server or fetching metrics.

```sh
go run . collect -config configs/collect.example.yaml -check-config
OPSAGENT_COLLECT_CASE=mq OPSAGENT_COLLECT_WINDOW_MINUTES=5 \
  go run . collect -config configs/collect.example.yaml -timeout 1s -check-config
```

Explicit flags override environment variables, then YAML, then defaults. The four keys under `collection` are `provider` (`http` on loopback or `memory`), `case`, `window_minutes` (1–1440, defaults to the scenario) and `timeout` (1ms–1m, shared across both windows). Prefix the uppercase key with `OPSAGENT_COLLECT_` for environment overrides. Use hyphens for flags such as `-window-minutes`. The window changes replay timestamps only. Both providers use synthetic data. Only explicitly selected single-document YAML files up to 16 KiB are read. Keep credentials out of configuration. These settings apply only to `collect`.

## Go SDK preview

Import [pkg/sdk](../pkg/sdk/sdk.go) for in-process, offline diagnosis. Call `sdk.New().Diagnose(ctx, snapshot)` for a Go value or `DiagnoseJSON(ctx, raw)` to validate the original bytes. Both accept up to 64 KiB of encoded input. Check invalid input with `errors.Is(err, sdk.ErrInvalidSnapshot)`. Omit unavailable metric groups and check `report.Missing` for missing evidence. Each finding includes a hypothesis, its sources and a verification step.

The [standalone example](../examples/sdk-client/main.go) uses a local module replacement. External modules can pin the SDK with `go get github.com/sky-bai/opsagent/pkg/sdk@v0.4.0`. Run its tests separately from the root module.

```sh
cd examples/sdk-client
GOWORK=off go test -mod=readonly ./...
GOWORK=off go run -mod=readonly .
```

### Inspect one slow request

From a source checkout, run `go run ./cmd/opsagent trace-loop -case parallel`. The offline policy selects the slowest eligible request and checks one node from the returned trace. Compare `sql` and `missing` with the same 4000 ms database span. Independent fictional timings change the suggested check, or leave it unresolved. Try `retry` for a failed attempt followed by success, `quiet` for zero calls, or `-max-rounds 1` to stop after inspection.

Only the explicit `-live` flag uses `OLLAMA_API_KEY` for up to two potentially billable Ollama Cloud requests. The model sees aliases and fictional summaries. Go checks each tool and target against the current list. Missing usage or the default 1200 known-token threshold prevents another request. A single response may exceed the threshold. [The loop](../internal/app/trace_loop.go) accepts no external trace IDs or files and does not change server behavior.

[Launch an MCP stdio server](../examples/mcp-stdio) and a separate client to query fictional API, pool and slow query metrics. This optional module requires Go 1.25+.

[Follow an MCP client call](../examples/sdk-client/mcpwalk) from capability discovery to a read-only pool metric. Inspect protocol errors and missing evidence in an offline transcript.

[Replay Alibaba Cloud responses](../examples/sdk-client/aliyun) through the provider and SDK. Combine fictional paginated CloudMonitor metrics and Log Service summaries without credentials.

[Investigate network latency](../examples/sdk-client/netdiag) with eleven offline cases and a local HTTP timing experiment. Compare utilization, limiter drops and request phases.

[Investigate queue backlog](../examples/sdk-client/mqdiag) across offline scenarios covering producer bursts, successful throughput, retries, partition skew and drain time.

[Diagnose Redis signals](../examples/sdk-client/redisdiag) with eleven offline cases covering hot and large keys, cache misses, MySQL fallbacks and client pool waits.

[Investigate slow SQL](../examples/sdk-client/slowsql) with nine offline cases. Compare plan estimates, examined rows and overlapping row-lock waits for a three-second update.

[Resolve a Go call site](../examples/sdk-client/codecorr) by running a bundled payment example against two local Git revisions. See how one line can name a different call in a newer checkout.

[Correlate one blocking event](../examples/sdk-client/txcorr) with an application attempt. Eight offline cases distinguish event history from current activity and demonstrate when attribution must stop.

[Follow MySQL lock waits](../examples/sdk-client/lockwait) across transaction pairs. Compare indirect impact, overlapping blockers, cycles and partial exports in six offline examples.

[Diagnose a full connection pool](../examples/sdk-client/pooldiag) with seven offline scenarios. Observe queueing, transaction ownership, missing evidence and how a larger pool can shift waiting to the driver.

[Measure a database read](../examples/sdk-client/dbtiming) in five offline scenarios using the Go connection pool and an in-memory driver. Compare pool contention with slow connection creation, query return, row consumption and a deadline.

### Custom metric sources

[Correlate a request](../examples/sdk-client/correlation) across a gateway, retries and parallel calls using a sanitized span export.

[Replay access logs](../examples/sdk-client/accesslog) from application JSON or gateway text. Compare two complete windows for one route, including request counts, 5xx and P95.

Implement [provider.Provider](../pkg/provider/provider.go) to fetch one service and one half-open time interval per call. Register the implementation with `client, err := sdk.New().WithProvider("primary", source)`. Registering the same name on a client returns a new client and leaves the original unchanged. Call `client.Collect(ctx, req)` with an explicit time, source name, service, entry and window length. Pass the validated snapshot to `client.Diagnose`.

The SDK checks the actual service and interval and requests a preceding window only if needed. Adapters own unit conversion, cancellation, concurrency safety and resource cleanup. A failed collection returns a zero snapshot. Only use trusted adapter code. Run `GOWORK=off go run -mod=readonly ./providers` from `examples/sdk-client` to compare [two fictional sources](../examples/sdk-client/providers/main.go).

## Data and model use

Use sanitized snapshots with `go run . -file examples/slow.json`. Keep incident data and credentials outside version control. The default CLI uses deterministic rules. Model integrations are optional. Read the [usage guide](guide.md) before enabling any model flags. Cloud experiments can send data to a provider and incur charges. The HTTP service is intended for local experiments.
