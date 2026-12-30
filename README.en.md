<p align="center">
  <img src="site/logo.svg" width="76" height="76" alt="">
</p>

<h1 align="center">OpsAgent</h1>

<p align="center"><strong>Read-only incident triage in Go. Follow the evidence to your next check.</strong></p>

<p align="center">
  <a href="https://sky-bai.github.io/opsagent/?lang=en"><strong>Try the interactive replay</strong></a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="docs/guide.en.md">Usage guide</a> ·
  <a href="README.md">中文</a>
</p>

<p align="center">
  <a href="https://github.com/sky-bai/opsagent/actions/workflows/ci.yml"><img src="https://github.com/sky-bai/opsagent/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/sky-bai/opsagent/releases/tag/v0.17.0"><img src="https://img.shields.io/badge/release-v0.17.0-17615b" alt="Release v0.17.0"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.22%2B-116785" alt="Go 1.22 or later"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-475569" alt="Apache 2.0"></a>
</p>

[Try incident investigation from source](docs/fleet-investigate.md#english) to replay two failure patterns, check distinct failed requests and inspect a recovery report.

Order API P95 jumps **from 120 ms to 3,200 ms** while CPU sits at 32%. Where would you look next? OpsAgent records each check in order, flags missing data and pairs every hypothesis with supporting evidence and a way to test it.

[Try the interactive replay](https://sky-bai.github.io/opsagent/?lang=en) to switch incidents, inspect the evidence and read the original JSON. The browser replays precomputed reports from fictional data. No account, model key or backend required.

![OpsAgent running a read-only incident replay in the terminal](docs/assets/terminal.gif)

## Quick start

With Go 1.22 or later, run this from any directory. Go downloads the release and its dependencies from the module source. Diagnosis runs locally with a built-in snapshot and offline rules.

```sh
go run github.com/sky-bai/opsagent/cmd/opsagent@v0.17.0 -case slow
```

Alternatively, [download v0.17.0](https://github.com/sky-bai/opsagent/releases/tag/v0.17.0), [verify and unpack the archive](RELEASING.md), then run `./opsagent -case slow`. See the [guide for that release](https://github.com/sky-bai/opsagent/blob/v0.17.0/docs/guide.en.md).

**[Investigate multiple services](docs/fleet.md#english)** Run this offline example from the source repository root. Compare errors across [seven fictional services](examples/fleet/windows.json) and check failed requests against successful ones. No API key is required.

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --requests examples/fleet/requests.json --repair --format text
```

Two services log errors in the final window. Start with `orders`, where Redis evidence overlaps the failed sample. The slow call in `payments` appears only in the successful sample. [Inspect the ranking](docs/fleet-rank.md) and [review the proposed checks](docs/fleet-repair.md#english). No application code is changed.

- [Compare ready identities](docs/fleet-inventory.md#english) and [find logging gaps](docs/fleet-gaps.md#english), including missing observations, zero rows and gaps hidden by a second collection path.
- [Check HTTP 2xx outcomes](docs/fleet-outcomes.md#english), [distinguish expected rejections from faults](docs/fleet-business.md#english) with reviewed codes and [trace failed requests across services](docs/fleet-trace.md#english). Account for [timestamp precision](docs/fleet-precision.md).
- [Collect scoped evidence](docs/fleet-investigation.md#english) and [check dependencies, Go locations and reviewed history](docs/fleet-loop.md#english) over multiple rounds. Cloud review is opt-in.

**Business investigation** · [Error classes, scheduled jobs and retries](docs/fleet-patterns.md#english) · [Trends](docs/fleet-trends.md#english) · [Hypotheses and anomaly triggers](docs/fleet-hypotheses.md#english) · [Daily reports](docs/fleet-daily.md#english)

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --signals examples/fleet/signals.json --auto-review --format markdown
```

`--auto-review` stays offline by default. Paid automatic review requires `--review ollama-cloud`, `--review-state` and a key. Run `fleet daily` on local window exports, using an external scheduler for recurring reports.

**v0.17.0 · Latency burst investigation** · [Replay a 30-second burst](docs/fleet-burst.md#english), check affected paths and inspect [business stage timings](docs/fleet-stages.md#english) for paired timeouts.

**v0.16.0 · From error lines to business outcomes** · Two services each log seven errors. [Inspect the evidence](docs/fleet-terminal-evidence.md#english) to find a fault response and a job that succeeded after a timeout. Preview the [local priorities](docs/fleet-incident-review.md#english) and DingTalk message without credentials.

```sh
go run ./cmd/opsagent fleet --file examples/fleet/notice-batch-windows.json \
  --terminal-evidence examples/fleet/terminal-evidence.json \
  --incident-review rules --notify preview
```

[Batch checks](docs/fleet-notice-evidence.md#english) can suppress isolated cancellations under strict conditions. An [optional collector](docs/fleet-terminal-collector.md#english) checks outcomes for the latest window. Model review is off by default. If you run it separately, [`--notice-advice`](docs/fleet-notify.md#english) validates the selected check and displays local wording without another cloud call.

**Code correlation** · Why did 22 error lines appear after deployment when the entry point stayed the same? Follow a changed Go callee in the [offline Git replay](examples/fleet-changes#english). Check the [evidence and limitations](docs/fleet-changes.md#english) before attributing the fault to a change.

**Forecast verification** · A fictional forecast predicts the errors will disappear, yet the next window has 22 error lines. Explore [verification and quality metrics](docs/fleet-verify.md#english), [reflection and read-only checks](docs/fleet-reflect.md#english) and [incident timelines and memory](docs/fleet-incidents.md#english). Paid reviews have a separate [adaptive cadence option](docs/fleet-adaptive.md#english).

```sh
go run ./cmd/opsagent fleet verify --dir examples/fleet-verify/windows \
  --reviews examples/fleet-verify/reviews --checks examples/fleet-verify/checks.json \
  --memory examples/fleet-verify/memory.json --environment lab --format markdown
```

**DingTalk alerts and recovery** · Group notifications are off by default. [Preview a synthetic alert](docs/fleet-notify.md#english) without credentials or delivery. Signed alerts and recoveries sharing a state file are limited to one attempt every 30 minutes and six per UTC+8 calendar day.

```sh
go run ./cmd/opsagent fleet --file examples/fleet/notify.json --auto-review --notify preview --format text
```

**Evidence review** · [Locate candidate Go return sites](docs/fleet-sites.md#english), [follow calls across services](docs/fleet-follow.md#english) and [cluster anonymous events](docs/fleet-clusters.md#english). [Review evidence for each hypothesis](docs/fleet-confidence.md) and [draft a local Markdown bug report](docs/fleet-bug.md).

**Incident knowledge base** · [Search cases, explain misses and check expiration](examples/casebook#english) · [Offline evaluation](docs/casebook-acceptance.md#english) · [Local incident reports](docs/incident-report.md#english)

**Route diagnosis** · [Inspect route evidence and next checks](docs/rca-acceptance.md#english). Add `--discovery-rca` to [discovery](docs/discovery.md#english) with a fresh history file. Cloud review is opt-in.

**Multi-route monitoring** · [Monitor 2–8 CRI routes in one pass](docs/cri-follow.md#multi-route-monitoring) with independent alerts and recovery.

**CRI monitoring** · [Monitor a growing CRI log](docs/cri-follow.md#english) with rolling P95, slow request and 5xx rates, and persistent gap warnings.

**Nginx monitoring** · [Rank slow routes and plot latency over time](docs/monitor.md#english). Use `--api-p95-ms` for persistent latency. [Start a fresh Nginx history file when upgrading](RELEASING.md).

**Combine local evidence.** Use the [v0.17.0 incident walkthrough](examples/incident#english) to compare Nginx windows, project logs to a small field set and correlate application events with Linux and database snapshots. The native archives include the fixtures.

**Case 001.** [Why did the API wait another 650 ms after the print result became readable?](examples/incidents/device-command-polling#english) Replay a fictional request from a source checkout and compare its spans with the job timeline.

[Choose DeepSeek, OpenAI or Ollama Cloud for alert ranking and inspect usage](docs/monitor-ai.md#english). Model calls are disabled by default. Run the optional example scripts from a source checkout.

[Read a CRI export or resume a local log after restart](examples/cri#english). The checkpoint reader runs on Linux and macOS without cluster access. Use `tail` to see remaining bytes, catch-up status and matched event ages in each batch.

[Numbered archive recovery](examples/cri#numbered-archive-recovery) · [Paired Linux tests](docs/resources/rotation-recovery.md#english-summary)

**Business outcomes.** [Replay business failures under HTTP 200](examples/outcomes#english) · [Review CPU time, peak RSS and elapsed time](docs/resources.md). The native archives include the outcome fixtures. The measurement scripts require a source checkout.

**Incident monitor.** [Follow an alert through recovery](docs/monitor.md#english) or [replay short samples](examples/sources#english). From an unpacked native archive, run the command below and open the [loopback dashboard](http://127.0.0.1:8787/). The demo needs no credentials.

```sh
./opsagent monitor --demo --every 5s --dashboard 8787
```

### Compare three offline reports

Change the `-case` value above. Append `-json` to inspect the ordered `evidence`, `missing` groups and `findings`. The CLI prints diagnostic text in Chinese.

| Case | What the report shows | Next step |
| --- | --- | --- |
| [slow](examples/slow.json) | 98 of 100 connections in use. Slow queries rise from 3 to 156. | Compare connection waits and SQL execution on the same request. Window totals alone cannot establish causality. |
| [missing](examples/missing.json) | The API slows down. Logs, pool metrics and slow query data are missing. | Collect the missing groups for the same service and window. Unknown values cannot be treated as zero. |
| [quiet](examples/quiet.json) | The only check was the API, with a P95 of 145 ms. | The entry signal did not trigger further checks. Downstream health remains unknown. |

### From source

[v0.17.0](CHANGELOG.md#v0170) includes `drill`, `replan` and `team` in the CLI. Build the [standalone MCP example](examples/mcp-stdio) separately with Go 1.25+. Compare two plans on the same fictional incident.

```sh
git clone https://github.com/sky-bai/opsagent.git
cd opsagent
go run ./cmd/opsagent replan -static
go run ./cmd/opsagent replan
```

Both plans check the API, host and logs first. The static plan spends its last two reads on the pool and slow queries. The dynamic plan follows Redis timeouts to the cache hit rate and fallback query count, leaving `db` and `sql` pending. [Planning rules and budgets](docs/guide.en.md#dynamic-planning)

### All 11 built-in cases

From the repository root, list the cases and tools, then inspect just the connection pool (`db`) in `slow`.

```sh
go run ./cmd/opsagent -list
go run ./cmd/opsagent -tools
go run ./cmd/opsagent -case slow -tool db -json
```

For a full replay, run `go run ./cmd/opsagent -case mq -json` with any case name below. Each link opens the input snapshot. The last column follows `evidence[].tool` in report order.

| Case | What to look for | Tools in order |
| --- | --- | --- |
| [errors](examples/errors.json) | API 5xx responses and upstream errors | api → host → logs → network |
| [linux-disk](examples/linux-disk.json) | Slow requests with high disk I/O wait | api → host → linux → logs → db → sql → network |
| [linux-net](examples/linux-net.json) | Slow requests with high egress and packet loss | api → host → linux → logs → db → sql → network |
| [missing](examples/missing.json) | API slowdown with gaps in the evidence | api → host → logs → db → sql |
| [mq](examples/mq.json) | Growing queue lag and consumer errors | mq → host → logs |
| [mysql-lock](examples/mysql-lock.json) | Long-running transactions and lock waits | api → host → logs → db → sql → mysql |
| [mysql-pool](examples/mysql-pool.json) | A full connection pool with no lock waiters | api → host → logs → db → sql → mysql |
| [network](examples/network.json) | Outbound traffic near the bandwidth limit | network → host |
| [quiet](examples/quiet.json) | Stable API latency with no follow-up checks | api |
| [redis](examples/redis.json) | High Redis memory usage and a low cache hit rate | api → host → logs → db → sql → redis |
| [slow](examples/slow.json) | A busy connection pool and more slow queries | api → host → logs → db → sql |

In `missing`, OpsAgent tried to read `logs`, `db` and `sql` but found no data. All three appear in both `evidence` and `missing`. In `quiet`, it checked only `api`. An empty `missing` list says nothing about the health of unchecked components.

## How it works

![Architecture: validate snapshots or collected metrics, run read-only checks and report evidence, gaps and next steps](docs/assets/architecture.svg)

- **Input** · Start with a built-in case, a [sanitized snapshot](docs/guide.en.md#data-and-model-use) or an explicitly registered [metric provider](pkg/provider/provider.go).
- **Planning** · Go rules select checks by default. Optional model experiments have separate entry points. Cloud modes may send data and incur charges. Read the [model usage notes](docs/guide.en.md#dynamic-planning) first.
- **Output** · Review observations, gaps and hypotheses through the [CLI](docs/guide.en.md), the [loopback HTTP demo](docs/guide.md#本机-http-服务) or the Go SDK.

## Go SDK preview

In an external module, run `go get github.com/sky-bai/opsagent/pkg/sdk@v0.17.0`. Pass the original JSON bytes to `sdk.New().DiagnoseJSON(ctx, raw)`. Check the error before reading `report.Missing` and `report.Findings`. [Complete example](examples/sdk-client/main.go) · [Custom sources](docs/guide.en.md#custom-metric-sources)

| Question | Runnable examples |
| --- | --- |
| Why is the request slow? | [Access logs](examples/sdk-client/accesslog) · [Request correlation](examples/sdk-client/correlation) · [Pool waits](examples/sdk-client/pooldiag) · [Slow SQL](examples/sdk-client/slowsql) |
| What changed the load? | [Redis](examples/sdk-client/redisdiag) · [Fourteen queue scenarios](examples/sdk-client/mqdiag) · [Network timing](examples/sdk-client/netdiag) |
| How do I connect other tools? | [Offline Alibaba Cloud replay](examples/sdk-client/aliyun) · [MCP client](examples/sdk-client/mcpwalk) · [Standalone MCP server](examples/mcp-stdio) |

<details>
<summary>Browse the guide by topic</summary>

- <a name="collaborative-diagnosis"></a>[Collaborative diagnosis](docs/guide.en.md#collaborative-diagnosis) · <a name="dynamic-planning"></a>[Dynamic planning](docs/guide.en.md#dynamic-planning) · <a name="offline-incident-drill"></a>[Offline incident drill](docs/guide.en.md#offline-incident-drill)
- <a name="collection-settings"></a>[Collection settings](docs/guide.en.md#collection-settings)
- <a name="inspect-one-slow-request"></a>[Inspect one slow request](docs/guide.en.md#inspect-one-slow-request) · <a name="custom-metric-sources"></a>[Custom metric sources](docs/guide.en.md#custom-metric-sources) · <a name="data-and-model-use"></a>[Data and model use](docs/guide.en.md#data-and-model-use)

</details>

## Contribute

OpsAgent is an early development preview. [Pick a first issue](https://github.com/sky-bai/opsagent/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22) or [share feedback](https://github.com/sky-bai/opsagent/issues/new/choose) with a version, command, expected result and actual output. Use fictional inputs only. [Report security concerns privately](SECURITY.md).

[Contributing](CONTRIBUTING.md) · [Roadmap](ROADMAP.md) · [Architecture](ARCHITECTURE.md) · [Design](DESIGN.md) · [Changelog](CHANGELOG.md) · [Apache 2.0](LICENSE) · [Third-party notices](THIRD_PARTY_NOTICES.md)
