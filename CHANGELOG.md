# Changelog

## Unreleased

- [告警排序](docs/monitor-ai.md)新增 DeepSeek 官方接口与 OpenAI Responses API，显式选择 Ollama Cloud 时默认使用 DeepSeek V4.1 Flash 1214 和 max 思考，支持进程级次数预算、单次输出上限和已知或未知用量统计。
- [Monitor ranking](docs/monitor-ai.md#english) adds opt-in DeepSeek and OpenAI providers, per-process admission limits, output caps and explicit accounting for missing usage.

- [单服务 CRI 导出](examples/cri)支持固定窗口和监控。`tail` 在 Linux 和 macOS 上按检查点汇总 CRI 或业务结果 JSONL，报告轮转和截断缺口。
- [CRI replay and incremental reads](examples/cri#english) add fixed-window diagnosis, monitoring and resumable local batches with rotation and truncation warnings.

- [业务结果回放](examples/outcomes)支持按服务映射结果码，区分 HTTP 200 下的业务失败、取消、未知和独立的 5xx 计数。附[可复现的运行资源记录](docs/resources.md)。
- [Business outcomes](examples/outcomes#english) adds local per-service result mappings, standalone diagnosis, joint replay and monitoring. [Reproduce CPU and memory measurements](docs/resources.md).

- [持续偏慢诊断](docs/guide.md#持续偏慢的接口源码版)支持在快照、Nginx 回放和监控中显式指定 `--api-p95-ms`。默认规则不变。Nginx 双窗汇总新增 P50 与 P99。更改阈值后请使用独立的监控历史文件。
- [API latency](docs/guide.en.md#sustained-api-latency-source-checkout) adds an optional P95 threshold, a two-window signal and `sdk.Client.WithAPIP95ThresholdMS`. Nginx summaries add `p50_ms` and `p99_ms`. Users constructing `nginxlog.Window` in Go should use keyed fields. The API snapshot schema is unchanged.

## v0.4.0

**Incident monitoring · 自动监控与事件历史**

[Quick start / 快速上手](https://github.com/sky-bai/opsagent/blob/v0.4.0/docs/monitor.md) · [Dashboard preview / 控制台预览](https://github.com/sky-bai/opsagent/blob/v0.4.0/docs/assets/monitor.png)

From a native archive run `./opsagent monitor --demo --every 5s --dashboard 8787` and visit `http://127.0.0.1:8787/`. The demo is entirely local. Use Ctrl+C to stop.

- Schedule independent read-only sources including Nginx and application exports, MySQL, Redis, RabbitMQ and the latest CPU average for one Alibaba Cloud ECS instance.
- Detect changes, suppress repeated alerts and distinguish missing data from recovery. Browse 100 transitions through an optional private history file and a loopback-only dashboard.
- Opt into bounded Ollama Cloud ranking and text notifications to Feishu, DingTalk or WeCom. These features transmit data. Cloud services can incur charges. No automated remediation or delivery guarantee.
- 使用原生包体验四轮离线演练。云端分析、机器人通知和外部采集需分别开启。监控历史请使用独立数据库，启用真实接入前核对授权、成本和证据范围。容器保留离线用途。

- Added explicit `sample --live` for MySQL transaction and lock summaries, Redis INFO deltas and RabbitMQ queue statistics. Credentials stay out of flags and reports. Verified TLS is the default.
- [Replay short samples offline](https://github.com/sky-bai/opsagent/tree/v0.4.0/examples/sources#english) with `diagnose --source`. Nginx investigations can join time-aligned `--mysql-file` and `--redis-file`. CI exercises all three readers against disposable services.
- 新增三种只读采样及离线回放。保留采样的实际时间，联合排查时核对服务、来源和当前窗口。未显式采样时无需连接外部数据源。

## v0.3.0

**Local incident diagnosis · 多数据源只读排查**

Use the [bilingual walkthrough](https://github.com/sky-bai/opsagent/tree/v0.3.0/examples/incident) and the fictional files in the native archives. No account, database connection or model is needed.

以 Nginx 为入口，按服务和时间关联应用事件、Linux 主机采样与可选数据库快照。原生包内附可复现实例。应用日志需显式标注事件类型。主机实时采样仅限 Linux，其他平台可回放。统计关联用于选择验证方向，不能单独确认根因。

- Added `diagnose --source app` for explicit JSONL event categories and `--app-log`, `--host-file` and `--db-snapshot` for time-aligned evidence. Conflicting, out-of-scope or malformed exports fail without returning a partial diagnosis.
- Added `redact` for bounded application and Nginx exports. Only allowlisted fields survive. Timestamps, service labels and event patterns can still be sensitive.
- Added `sample-linux` for short CPU and memory observations from procfs. Snapshot replay works on macOS and Linux.
- Existing SDK interfaces, Go 1.22 core minimum and the 11 built-in offline reports are unchanged from v0.2.0.

- Added `diagnose --source nginx` and `pkg/nginxlog` for bounded local JSON Lines and timed combined exports. Both formats share two-window P95 and 5xx checks. The command does not send log data to a model.

- Added Staticcheck, govulncheck and module coverage reports to pull requests, main and weekly checks. Releases require both workflows to pass on the tagged main commit. Dependabot proposes weekly updates for Go modules and Actions.

## v0.2.0

**Evidence-driven replay · 按证据调整排查计划**

Run `./opsagent replan -static` and `./opsagent replan` to compare a fixed plan with a plan that follows new evidence. Try `./opsagent drill` for four end-to-end incidents. Both work offline with fictional data.

本版新增动态规划、协作排查和端到端演练。原有 11 个内置场景的离线 JSON 报告与 v0.1.0 一致。Go SDK 接口及主模块最低 Go 版本（1.22）保持不变。独立示例需从源码构建，MCP 示例要求 Go 1.25+。云端推理需显式启用。

**Compatibility.** The 11 built-in offline JSON reports match v0.1.0. The Go SDK and Go 1.22 minimum for the core module are unchanged. Build the separate SDK and MCP examples from source. MCP requires Go 1.25+. Model access remains opt-in.

- Added a [bilingual incident replay](https://sky-bai.github.io/opsagent/?lang=en) backed by the eleven fictional CLI reports. Both quick starts now link to detailed guides, a terminal recording and an architecture diagram.

- Documented which examples require current source and how to test all three Go modules. The offline CI replay now checks the `slow`, `missing` and `quiet` quick-start reports.

- Added `team` for shared-budget specialist replay, `experience` for scoped local case retrieval, `skill` for simulated approvals and `compare` for evidence coverage across strategies. Cloud ranking is opt-in.
- Added `replan` for bounded evidence-driven changes to a read-only investigation, with a fixed baseline, offline rules and optional cloud ranking.
- Added a standalone Go 1.25+ MCP stdio example with three read-only tools, a subprocess client and scope checks on fictional data.
- Added an in-process MCP client walkthrough with tool discovery, a pool metric and three failure fixtures.
- Added `drill` for offline end-to-end incident replay with a shared evidence trail, bounded decisions, history checks and follow-up questions.
- Added an offline Alibaba Cloud provider example with two-window collection, pagination, scope checks and CLI snapshot replay.
- Added a network diagnostics example with egress accounting, path and dial observations, and a local HTTP first-byte experiment.
- Added an offline queue diagnostics example with logical work accounting, retry observations and conditional drain estimates.
- Added an offline Redis diagnostics example with counter deltas, key activity, memory, client pool timing and tagged MySQL fallbacks.
- Added a slow SQL example that separates estimated and examined rows, merges overlapping row-lock waits and flags incomplete observations.
- Added a standalone Go code correlation example with a temporary Git history, build metadata and runtime call-site checks.
- Added an offline transaction correlation example with scoped event keys, connection reuse and missing or conflicting evidence.
- Added an offline InnoDB wait graph example with pseudonymized CSV input, deduplicated impact counts, cycle detection and explicit handling of incomplete snapshots.
- Added an offline comparison of database pool waits, retained connections, open transactions and a simulated downstream blocker.
- Added a standalone offline database timing example with isolated pool, connection, query, row and timeout scenarios.
- Added `trace-loop` with offline examples, optional bounded cloud tool selection and a shared `pkg/correlation.Replay` parser.
- Added an offline request correlation example with trace isolation, explicit retry attempts and gap reporting for parallel calls.
- Added a standalone access log replay example for two input formats, checked window counts and offline SDK diagnosis.

## v0.1.0

First public release · 首个公开版本。CLI 与 SDK 接口仍可能在后续 0.x 版本调整。

- Added Linux and macOS archives for amd64 and arm64, SHA-256 checksums and a non-root Linux amd64 container for offline replay.

- Added CI for pull requests and pushes to main, covering both Go modules, configuration replay and offline evaluation.
- Added explicit YAML, environment and flag settings to `collect`, a source-aware configuration preview, and an in-memory replay provider.
- Added read-only incident replay with eleven fictional snapshots, ordered evidence and follow-up checks.
- Added a loopback HTTP service, task history, tracing and offline evaluation.
- Added opt-in experiments for model-assisted tool selection, retrieval and hypothesis review.
- Added an in-process Go SDK for offline diagnosis and a single-window metric provider interface.
- Added a standalone Go module demonstrating registration and replacement of simulated metric sources.

The SDK and CLI are in development. The monitoring examples use synthetic data.
