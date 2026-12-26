# OpsAgent roadmap · 开发路线

This is a development preview. Plans describe intended work and may change with feedback. Dates and release numbers are not commitments.

## Available now · 当前可用

- [Compare two Nginx windows](examples/nginx) using a finite local export of JSON Lines or combined with request timing.
- [Investigate a slow API](examples/incident) by joining validated application events, a short Linux host sample and optional database evidence. Generate replayable log projections with `redact`.

- [Compare specialist teams](docs/guide.md#协作排查实验), recall confirmed fictional cases and simulate approval of a verification ticket.

- [Revise a read-only investigation plan](docs/guide.md#动态任务规划) with evidence gates, explicit stop reasons and an optional cloud ranker.

- [Run a read-only MCP stdio server](examples/mcp-stdio) with scoped fictional observations and an independent client.

- [Trace MCP client messages](examples/sdk-client/mcpwalk) against a fixed in-process peer.

- [Replay four incidents end to end](docs/guide.md#端到端故障演练) with local snapshots, explicit evidence gaps and a reviewed next check.

- [Replay Alibaba Cloud metrics and log summaries](examples/sdk-client/aliyun) with a standalone offline provider.

- [Compare public egress and HTTP timings](examples/sdk-client/netdiag) using aligned counters and a loopback experiment.

- [Diagnose message backlog](examples/sdk-client/mqdiag) with adjacent windows, attempt counts and handler evidence.

- [Compare Redis observations](examples/sdk-client/redisdiag) across two windows with key-level and application evidence.

- [Analyze a slow order update](examples/sdk-client/slowsql) with plan, statement and row-wait evidence.

- [Verify a Go call site](examples/sdk-client/codecorr) against the deployed revision and captured application frames.

- [Match a blocking event to a request](examples/sdk-client/txcorr) using a simulated per-execution tag and independent session checks.

- [Trace InnoDB data-lock waits](examples/sdk-client/lockwait) through a bounded offline graph of transaction aliases.

- [Compare pool contention](examples/sdk-client/pooldiag) with independent transaction, ownership and simulated lock evidence.

- [Measure one database read](examples/sdk-client/dbtiming) from connection acquisition through row consumption and release.

- [Inspect a fictional trace](internal/app/trace_loop.go) and check a database timing or a failed attempt with `trace-loop`.

- [Reconstruct one request](examples/sdk-client/correlation) and measure time covered by overlapping child spans.

- [Replay two access log formats](examples/sdk-client/accesslog) and compare route-level latency and error counts.

- [Replay short MySQL, Redis and RabbitMQ samples](examples/sources#english) or explicitly collect from authorized test instances.
- [Schedule read-only checks](docs/monitor.md#english), follow transitions in the local dashboard and opt into cloud ranking and chat notifications.

- [Install and verify](RELEASING.md) a native archive or the Linux amd64 offline container.

- Replay [fictional incidents](examples) and inspect the ordered evidence, missing data and suggested checks.
- Integrate the [Go SDK](pkg/sdk) with an application and [switch between two sample metric sources](examples/sdk-client/providers).
- Explore the loopback HTTP demo and optional model-assisted triage. Validate changes offline with `go run . eval -check`.
- Check the core, SDK example and MCP modules, the three quick-start cases, configuration replay and offline evaluation in [GitHub Actions](.github/workflows/ci.yml).
- Configure simulated collection through [YAML](configs/collect.example.yaml), environment variables or explicit flags. Inspect the effective settings with `collect -check-config`.

## Next · 下一步

| Area | 验收目标 |
| --- | --- |
| Monitoring integration | 在 Nginx 离线导出的基础上，加入独立计数核对，验证文件轮转和采样造成的数据缺口。 |
| Evaluation | 使用可分享的脱敏场景比较排查方向、缺失证据、错误归因与模型调用成本。 |

## Contribute · 参与

Start with a small, reproducible case. A provider that exposes a difference in time alignment or metric units is especially useful. See [Contributing](CONTRIBUTING.md) and [Security](SECURITY.md).
