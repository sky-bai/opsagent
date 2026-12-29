# OpsAgent roadmap · 开发路线

This is a development preview. Plans describe intended work and may change with feedback. Dates and release numbers are not commitments.

## Source preview · 源码预览

- [Adaptive VictoriaLogs investigation](docs/discovery.md#adaptive-read-only-investigation-source-builds-after-v0100) · 按请求证据选择应用事件和依赖耗时补查，记录停止原因。默认关闭，未包含在 v0.10.0 中。

- [Model-led investigation](docs/monitor-ai.md#model-led-investigation) and [bounded follow-up checks](docs/monitor-ai.md#bounded-rounds) · 模型核查默认关闭。启用后默认查一项，可设为最多三项，每项使用不同工具。

- [Automatic local incident reports](docs/incident-report.md) · 汇总告警影响、证据和下一步。可独立开启，无需模型。选用多项核查时默认生成报告。

- [Fleet investigation loop](docs/fleet-loop.md#english) · 从脱敏元数据发现依赖，复用一次补证，按需核查最多三个方向。支持 Go 行级定位与人工确认后的案例检索。
- [Fleet repair review](docs/fleet-repair.md#english) · 通过构建清单匹配部署版本，核对失败与成功请求内的依赖事件，生成附带复现前提的人工审核清单。
- [Fleet observations](docs/fleet-inventory.md) · 就绪身份覆盖、[业务结果](docs/fleet-outcomes.md)与[时间精度](docs/fleet-precision.md)核查。

- [Fleet triage and optional cloud review](docs/fleet.md#english) · 离线关联同窗错误、排列服务核查顺序并生成报告。可选用 Ollama Cloud 调整核查建议或[选择待补证的依赖方向](docs/fleet-investigation.md)。

## Available now · 当前可用

- [Rank slow Nginx routes and inspect latency trends](docs/monitor.md#接口耗时趋势). [Detect persistent latency](docs/guide.en.md#sustained-api-latency) and [separate HTTP status from business outcomes](examples/outcomes).
- [Read single-service CRI logs and resume local batches](examples/cri). Cloud ranking is optional and has a [per-process request budget](docs/monitor-ai.md).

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

## v0.10.0 · Reviewed incident retrieval

[Milestone](https://github.com/sky-bai/opsagent/milestone/3) · [Offline example / 离线复现](examples/casebook)

- [#124](https://github.com/sky-bai/opsagent/issues/124)–[#126](https://github.com/sky-bai/opsagent/issues/126) · Validate reviewed files, retrieve within scope and cite cases in discovery reports. 校验案例、按证据检索和监控接入。
- [#127](https://github.com/sky-bai/opsagent/issues/127)–[#129](https://github.com/sky-bai/opsagent/issues/129) · Optional model citations, dashboard and offline evaluation. 受约束的模型引用、诊断面板与检索质量评估。

## Next · 下一步

| Area | 验收目标 |
| --- | --- |
| Evaluation | 使用可分享的脱敏场景比较排查方向、缺失证据、错误归因与模型调用成本。 |

## Contribute · 参与

Start with a small, reproducible case. A provider that exposes a difference in time alignment or metric units is especially useful. See [Contributing](CONTRIBUTING.md) and [Security](SECURITY.md).
