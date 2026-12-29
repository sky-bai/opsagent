# OpsAgent roadmap · 开发路线

Released features are grouped by version. Future plans may change as we learn from users.

## v0.17.0 · 事件自主调查（开发中） / Incident investigation (in development)

[七项任务 / Milestone](https://github.com/sky-bai/opsagent/milestone/8) · [离线回放 / Replay](docs/fleet-investigate.md) · [工具和通知审计 / Tools and notification audit](docs/fleet-investigate-tools.md)

## v0.16.0 · 业务结果与分级通知 / Business outcomes and graded alerts

[下载与验收 / Download and verify](RELEASING.md) · [补查与跨窗追踪 / Outcome evidence](docs/fleet-terminal-evidence.md) · [告警分级 / Priority](docs/fleet-incident-review.md) · [复用模型建议 / Reuse reviewed checks](docs/fleet-notify.md)

## v0.15.0 · 代码关联、预测验证与钉钉告警 / Code correlation, forecast verification and DingTalk alerts

[下载与离线验收 / Download and verify v0.15.0](RELEASING.md) · [钉钉告警、恢复与限流 / Opt-in signed DingTalk alerts, recovery and rate limits](docs/fleet-notify.md)

### 代码关联分析 / Code correlation

[GitHub 里程碑 / Milestone](https://github.com/sky-bai/opsagent/milestone/7) · [离线演示 / Offline replay](examples/fleet-changes)

- [部署时间和错误窗口 / Rollout timing](docs/fleet-rollout.md) · #181
- [Go 变更范围 / Changed lines and functions](docs/fleet-diff.md) · #180
- [同包直接调用 / Direct callees](docs/fleet-callees.md) · #179
- [区间提交、证据排序和报告 / Range history, priorities and reporting](docs/fleet-changes.md) · #182, #183, #184

### 预测验证与补查 / Forecast verification and follow-up

[v0.14.0 里程碑](https://github.com/sky-bai/opsagent/milestone/6)的功能随 v0.15.0 一起发布。The v0.14.0 milestone shipped in v0.15.0.

- [验证预测与质量报告 / Forecast verification and quality reporting](docs/fleet-verify.md) · #171, #177
- [反证后反思与只读补查 / Reflection and read-only investigation](docs/fleet-reflect.md) · #172, #176
- [异常生命周期与历史经验 / Incident lifecycle and memory](docs/fleet-incidents.md) · #173, #174
- [自适应复核间隔 / Adaptive review cadence](docs/fleet-adaptive.md) · #175

## v0.13.0 · 业务故障核查 / Business investigation

[下载与离线验收 / Download and verify v0.13.0](https://github.com/sky-bai/opsagent/blob/v0.13.0/RELEASING.md)

[业务分类、定时任务与重试](docs/fleet-patterns.md) · [跨窗趋势](docs/fleet-trends.md) · [动态假设和异常触发](docs/fleet-hypotheses.md) · [故障日报](docs/fleet-daily.md)

[Error classes, scheduled jobs and retries](docs/fleet-patterns.md#english) · [Trends](docs/fleet-trends.md#english) · [Hypotheses and anomaly triggers](docs/fleet-hypotheses.md#english) · [Daily reports](docs/fleet-daily.md#english)

## v0.12.0 · Failure investigation / 故障核查

[v0.12.0](https://github.com/sky-bai/opsagent/releases/tag/v0.12.0)

- [Go response sites](docs/fleet-sites.md) · `--sites` 从已核对的业务码常量定位候选返回分支。
- [Cross-service follow-up](docs/fleet-follow.md) · `--follow-depth` 限定补查深度，入口计为第一层，最多四层。
- [Event clustering](docs/fleet-clusters.md) · `--events` 按服务去重，按类别、匿名指纹和时间间隔归并。
- [Evidence assessment](docs/fleet-confidence.md) · `--confidence` 分别列出每个假设的支持证据、反证和缺口。
- [Local bug report](docs/fleet-bug.md) · `--bug-report` 生成供人工复现与核查的 Markdown 草稿。

## v0.11.0 · Evidence-led investigation / 按证据排查

- [Casebook checks](examples/casebook#english) and [review costs](docs/review-quality.md#cost) · 解释缺失信号，检查过期与重叠覆盖，对比实际调用次数和词元用量。
- [VictoriaLogs investigation](docs/discovery.md), [bounded model checks](docs/monitor-ai.md) and [local reports](docs/incident-report.md) · 可选择按规则只读补查，或让模型在已有证据上选择最多三项核查。故障报告可独立开启。
- [Fleet triage](docs/fleet.md#english) and [evidence collection](docs/fleet-investigation.md#english) · 对齐多服务日志窗口，核实同窗报错，按需选择补证方向。
- [Dependency discovery and history](docs/fleet-loop.md#english) · 从脱敏元数据发现依赖，结合 Go 行号、人工确认的案例和[部署记录](docs/fleet-repair.md)提出供审核的修复建议。
- [Coverage gaps](docs/fleet-gaps.md#english) · 对照[就绪清单](docs/fleet-inventory.md)检查缺观测、零行和同身份的不同采集路径。
- [Business failures](docs/fleet-business.md#english) · 识别 [2xx 业务失败](docs/fleet-outcomes.md)，根据服务码表区分拒绝与异常，按需核对本地 Go 常量。
- [Cross-service traces](docs/fleet-trace.md#english) · 按明确的父子关系核对失败请求的下游调用，检查[时间精度](docs/fleet-precision.md)。
- [Investigation ranking](docs/fleet-rank.md) · 综合样本、涉及范围、证据和持续时间排列核查顺序，公开各项分数。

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
