# Changelog

## v0.17.0

**从短时延迟突增追查到业务环节 · Investigate latency bursts down to business stages**

- `fleet investigate` 支持按事件补查、聚合证据、请求与父子调用关联、影响评估和恢复报告。可在本地对比两次排查结果。
- `fleet` 可按 5 秒分桶，定位最集中的 30 秒，区分单个或多个接口变慢，并按请求核对依赖超时和数据库信号。可选本地 Git 映射会区分标签候选与已核实的构建提交。
- 已审核的串行调用可以继续核对共享超时预算和分段耗时。只有同一批请求的完整计时才能用于排名。缺少计时保留未知。请核对数据源、字段语义与版本，再启用主动补查。
- 钉钉预览优先展示受影响的接口和恢复情况。北京时间每日最多六次尝试，最后一次预留给紧急事件，同群仍有 30 分钟冷却。保留原通知状态文件，升级不重置已用额度。

Run this synthetic replay in an unpacked native archive. It uses no model, log backend or messaging credentials. 在原生压缩包解压目录运行以下离线示例。

```sh
d=examples/fleet/burst
./opsagent fleet --file "$d/window.json" --auto-review \
  --burst-config "$d/config.json" --burst-file "$d/replay.json" \
  --notify preview --format text
```

Expect two affected paths and 37 of 105 slow `/orders` requests matching a timeout at one log site. The root cause remains unknown. New evidence collection is opt-in. An approved path, a trusted local collector and matching telemetry are required for live analysis. Stage ranking compares aligned requests only. Private source locations stay out of notifications. The last of six daily delivery attempts is reserved for urgent incidents.

## v0.16.0

**业务结果补查、告警分级与钉钉排查建议 · Business outcomes, alert priorities and DingTalk guidance**

在原生包解压目录运行虚构样例。Run this offline preview from an unpacked native archive.

```sh
./opsagent fleet --file examples/fleet/notice-batch-windows.json \
  --terminal-evidence examples/fleet/terminal-evidence.json \
  --incident-review rules --notify preview
```

两个服务各有 7 行错误。查看 `incident_review.grades`，`api` 有一组业务码命中系统异常规则，`worker` 的任务首次超时、重试成功。两者都标为 `urgent`。在 `notification.preview` 中核对两条新告警。示例无需凭据，不请求模型或发送群消息。

Both services have seven error lines. In `incident_review.grades`, a fault code on `api` and a timeout followed by a successful retry on `worker` both warrant urgent attention. Inspect the two alerts in `notification.preview`. The demo needs no credentials and makes no model or robot calls.

- [通知前核查 / Pre-alert checks](https://github.com/sky-bai/opsagent/blob/v0.16.0/docs/fleet-notice-evidence.md) · 按服务关联错误组与业务结果。只有满足完整成功证据和基线要求的零星取消才可静音。Group errors and check outcomes by service. Cross-service results alone cannot suppress an alert.
- [业务结果与跨窗追踪 / Outcome tracking](https://github.com/sky-bai/opsagent/blob/v0.16.0/docs/fleet-terminal-evidence.md) · 按方法解释 RPC 返回码，跟踪设备回执与任务尝试，可关联前一至两个连续窗口。Apply method-specific response rules and match device receipts and job attempts across up to two prior windows.
- [自动补查 / Collection](https://github.com/sky-bai/opsagent/blob/v0.16.0/docs/fleet-terminal-collector.md) · 可选的可信本地程序一次补查最多 11 个服务，缺失结果保留为未知。An optional trusted executable handles up to 11 services in one batch. Missing evidence remains unknown.
- [复核与分级 / Incident review](https://github.com/sky-bai/opsagent/blob/v0.16.0/docs/fleet-incident-review.md) · 本地规则确定等级。显式选择 `--incident-review ollama-cloud` 后，每次运行最多发起一次付费请求。Local rules assign priority. Opt-in model review can incur one paid request per run. Invalid responses fall back to local guidance.
- [钉钉 / DingTalk](https://github.com/sky-bai/opsagent/blob/v0.16.0/docs/fleet-notify.md) · 可附上等级，用 `--notice-advice` 复用独立复核选中的预设建议。群通知和付费复核均默认关闭。保留现有通知状态文件，告警与恢复仍合并限流。Messages can include priorities and validated, predefined checks from a separate review without another model request. Delivery and paid review remain opt-in. Keep the existing notification state file to preserve shared alert and recovery limits.

## v0.15.0

**验证排障预测、定位 Go 变更与钉钉告警 · Forecast verification, Go change analysis and DingTalk alerts**

本次从 v0.13.0 直接升级，包含 v0.14.0 里程碑的功能。This release includes the v0.14.0 milestone. Upgrade directly from v0.13.0.

在原生包解压目录预览虚构告警。Run this offline preview from the unpacked native archive.

```sh
./opsagent fleet --file examples/fleet/notify.json --auto-review --notify preview --format text
```

示例中，`orders` 的 1,200 行日志中有 32 行错误，触发一条预览。`catalog` 的两行错误没有触发通知。预览不读取机器人凭据，不发送群消息。

The sample shows one alert for `orders` with 32 error lines out of 1,200. Two error lines on `catalog` do not trigger an alert. Preview reads no robot credentials and sends no messages.

- [预测复盘 / Forecast verification](https://github.com/sky-bai/opsagent/blob/v0.15.0/docs/fleet-verify.md) · `fleet verify` 对照后续窗口核查预测，遇到反证时可用独立计数补查最多三步，并追踪恢复、复发和历史处置。Compare predictions with later observations, investigate counterevidence in up to three steps and review recovery, recurrence and prior actions.
- [变更关联 / Code changes](https://github.com/sky-bai/opsagent/blob/v0.15.0/docs/fleet-changes.md) · `fleet --changes` 按部署记录和 Git 版本定位可疑改动，追查同包内一层 Go 直接调用。Use deployment evidence and a local Git repository to rank changes, including direct calls one level deep in the same Go package. Confirm the execution path before assigning a cause.
- [钉钉告警 / DingTalk alerts](https://github.com/sky-bai/opsagent/blob/v0.15.0/docs/fleet-notify.md) · 默认关闭。加签群机器人合并告警与恢复，每个状态文件至少间隔 30 分钟，北京时间每天最多 6 次，失败也占额度。Signed notifications are opt-in. Alerts and recoveries share a minimum 30-minute interval and six attempts per UTC+8 day per state file, including failures.
- [自适应复核 / Adaptive review](https://github.com/sky-bai/opsagent/blob/v0.15.0/docs/fleet-adaptive.md) · 可选 `--adaptive` 按证据变化调整付费复核间隔。v0.13.0 无法读取含 `evidence_digest` 的新账本。Optional adaptive scheduling spaces paid reviews 15, 30 or 60 minutes apart. Older binaries reject ledgers containing the new digest. Keep review and notification state separate.

## v0.13.0

**业务异常核查与故障日报 · Business investigation and daily reports**

从原生压缩包解压目录运行虚构样例。Run this synthetic example from the unpacked native archive.

```sh
./opsagent fleet --file examples/fleet/windows.json \
  --signals examples/fleet/signals.json --auto-review --format markdown
```

示例中，`payments` 的两个独立操作共重试 6 次，`shipping` 有一次任务未启动、一次启动后失败。程序建议检查重试是否放大了故障，根因仍待确认。

The example shows six retries across two payment operations, one missed shipping job and one failed run. Check whether retries amplified the failure. The root cause remains unconfirmed.

- [业务分类 / Error classes](https://github.com/sky-bai/opsagent/blob/v0.13.0/docs/fleet-patterns.md) · 根据 HTTP、gRPC 状态码或互斥计数区分参数、超时、拒绝与未分类信号。Classify error lines using status groups or disjoint counters.
- [任务与重试 / Jobs and retries](https://github.com/sky-bai/opsagent/blob/v0.13.0/docs/fleet-patterns.md#english) · 依据独立调度和尝试计数识别任务异常与重试风暴。Detect missed starts, failed runs and retry storms using explicit counters.
- [跨窗趋势 / Trends](https://github.com/sky-bai/opsagent/blob/v0.13.0/docs/fleet-trends.md) · 对比相邻窗口的错误数和占比，标记缺窗和小样本。Track spikes, sustained errors, declines and signs of recovery with coverage checks.
- [业务假设 / Hypotheses](https://github.com/sky-bai/opsagent/blob/v0.13.0/docs/fleet-hypotheses.md) · 为假设列出核查动作和反证。Validate model predictions against the observations and allowed actions.
- [异常触发 / Review gates](https://github.com/sky-bai/opsagent/blob/v0.13.0/docs/fleet-hypotheses.md#english) · 同一状态路径下重复窗口跳过，冷却 15 分钟，每个 UTC 日最多预占 8 次。Automatic review reserves before calling the provider. Manual review uses a separate path without this budget.
- [故障日报 / Daily reports](https://github.com/sky-bai/opsagent/blob/v0.13.0/docs/fleet-daily.md) · 按指定日期和时区去重，展示覆盖缺口。Summarize local exports as Markdown or JSON and flag incomplete days.

`--auto-review` 默认离线。自动付费复核须显式设置 `--review ollama-cloud`、`--review-state` 并提供密钥。`fleet daily` 从本地窗口导出目录生成日报，需要定时运行时请配置外部调度器。

`--auto-review` stays offline by default. Paid automatic review requires `--review ollama-cloud`, `--review-state` and a key. Run `fleet daily` on local window exports, using an external scheduler for recurring reports.

## v0.12.0

**从失败请求到本地核查报告 · From failed requests to a local investigation report**

在原生包解压目录运行，无需模型密钥。Run this synthetic example offline from an unpacked native archive.

```sh
./opsagent fleet --file examples/fleet/windows.json --requests examples/fleet/requests.json \
  --traces examples/fleet/traces.json --follow-depth 3 --follow-file examples/fleet/follow.json \
  --events examples/fleet/events.json --evidence examples/fleet/evidence.json \
  --plan evidence-first --format markdown
```

虚构示例沿 orders、payments、catalog 三层核查。4 条输入包含 1 条重复记录，3 条独立事件归入 2 组。根因仍未确认。Expect three services, two groups, one duplicate and an unconfirmed root cause.

- [业务码定位 / Go response sites](https://github.com/sky-bai/opsagent/blob/v0.12.0/docs/fleet-sites.md) · `--sites` 从已核实的常量查找候选返回位置，保留检索缺口。Inspect committed source for candidate branches without claiming runtime execution.
- [递归补查 / Cross-service follow-up](https://github.com/sky-bai/opsagent/blob/v0.12.0/docs/fleet-follow.md) · `--follow-depth` 最多四层、32 个服务，同编号观测仅作线索。Use a local file or a trusted read-only collector with bounded traversal.
- [事件归并 / Event clustering](https://github.com/sky-bai/opsagent/blob/v0.12.0/docs/fleet-clusters.md) · `--events` 先按服务和事件编号去重，再按类别、指纹和相邻间隔分组。Group repeated signals without counting groups as independent incidents.
- [证据分级 / Evidence assessment](https://github.com/sky-bai/opsagent/blob/v0.12.0/docs/fleet-confidence.md) · `--confidence` 列出支持、反例与缺口。Grades describe observed support and do not estimate probabilities.
- [报告 / Local report](https://github.com/sky-bai/opsagent/blob/v0.12.0/docs/fleet-bug.md) · `--format markdown` 输出待复现报告，`--bug-report` 可把报告附在 JSON 中。Review reproduction steps and regression checks locally. No ticket is filed.

新增功能均按需启用。原有默认离线行为保留。报告可能含服务别名和源码路径，分享前请复核。All new options are opt-in. The default remains offline. Review aliases and paths before sharing.

## v0.11.0

**多服务故障排查与证据核查 · Fleet investigation and evidence review**

[用七个虚构服务离线复现](https://github.com/sky-bai/opsagent/blob/v0.11.0/docs/fleet.md) · [English walkthrough](https://github.com/sky-bai/opsagent/blob/v0.11.0/docs/fleet.md#english)

从同窗报错开始，核对请求、部署版本和日志覆盖，再决定先查什么。Run from the tagged source tree with Go 1.22+ and no model key.

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --requests examples/fleet/requests.json --repair --format text
```

- [多服务排查](https://github.com/sky-bai/opsagent/blob/v0.11.0/docs/fleet-investigation.md) · `fleet` 对齐时间窗、关联同窗错误并生成核查队列。可选[多轮补证与历史案例](https://github.com/sky-bai/opsagent/blob/v0.11.0/docs/fleet-loop.md)。Compare aligned exports, check competing explanations and use dependency metadata or reviewed history to guide follow-ups.
- [部署与修复核查](https://github.com/sky-bai/opsagent/blob/v0.11.0/docs/fleet-repair.md) · 核对本地版本、Go 调用位置和成功对照，再生成有条件的修复建议。Compare build records, call sites and per-request evidence. Review the suggested reproduction and regression checks before changing code.
- [日志缺口](https://github.com/sky-bai/opsagent/blob/v0.11.0/docs/fleet-gaps.md) · `--inventory` 按就绪身份去重，区分未映射、缺观测、零行和单条采集路径缺口。Inspect gaps even when another source covers the same identity.
- [业务码核对](https://github.com/sky-bai/opsagent/blob/v0.11.0/docs/fleet-business.md) · 对 HTTP 2xx 内的业务失败按已审核规则分类，保留未分类结果。Use reviewed codes to separate rejections from faults and optionally check Go constants in a local repository.
- [跨服务追踪](https://github.com/sky-bai/opsagent/blob/v0.11.0/docs/fleet-trace.md) · `--traces` 配合 `--requests` 沿明确的父子关系核对下游调用。Follow explicit span links from failed requests and retain incomplete evidence separately.
- [核查排序](https://github.com/sky-bai/opsagent/blob/v0.11.0/docs/fleet-rank.md) · 列出样本失败率、涉及范围、证据与持续时间的分项依据。Inspect the inputs behind the investigation order. Scores do not estimate root-cause probability.
- [接口发现](https://github.com/sky-bai/opsagent/blob/v0.11.0/docs/discovery.md) · 可选 VictoriaLogs 只读补查、[模型选择核查工具](https://github.com/sky-bai/opsagent/blob/v0.11.0/docs/monitor-ai.md)和[本地故障报告](https://github.com/sky-bai/opsagent/blob/v0.11.0/docs/incident-report.md)。Opt into evidence-driven source queries or bounded model checks on existing data. Local reports work without a model.
- [案例库巡检](https://github.com/sky-bai/opsagent/tree/v0.11.0/examples/casebook) · `casebook search --explain` 解释未命中，`casebook audit` 检查有效期和覆盖重叠。Explain missing signals, audit reviewed cases and [compare actual review costs](https://github.com/sky-bai/opsagent/blob/v0.11.0/docs/review-quality.md#cost).

**升级与限制 · Upgrade and limits**　备份程序、配置和历史库。启用 `--vl-investigate` 或 `--ai-investigate` 时使用新的私有历史库。云端调用默认关闭，开启后可能计费。Back up the binary, configuration and history. Use fresh private history when enabling adaptive VictoriaLogs or model-led checks. Review permissions and costs before enabling external calls. [Upgrade guide](https://github.com/sky-bai/opsagent/blob/v0.11.0/RELEASING.md)

## v0.10.0

**故障知识库与受控引用 · Reviewed incident retrieval**

- [本地故障知识库](https://github.com/sky-bai/opsagent/tree/v0.10.0/examples/casebook) · `casebook check` 校验人工复盘，`casebook search` 按环境、服务、有效期和当前信号选出最多三条历史参考。Local retrieval uses a reviewed JSON file. No model or vector database is required.
- [接口诊断](https://github.com/sky-bai/opsagent/blob/v0.10.0/docs/discovery.md) · 用 `--casebook` 和 `--casebook-env` 为 CRI 或 VictoriaLogs 初诊增加历史参考。桌面面板分开展示当前观察、历史编号与修订、命中信号和下一步核查。A match suggests a check. It cannot confirm the current root cause.
- [模型引用](https://github.com/sky-bai/opsagent/blob/v0.10.0/docs/monitor-ai.md) · `--ai-case-references` 默认关闭。显式开启后，仅对匹配的接口复核，沿用请求预算和本地校验。Opting in adds fixed historical signal names and temporary references to the existing aggregate payload. Case IDs and narratives remain local.
- **控制台 · Dashboard**　补充业务失败率分母、采样指标单位、进程请求预算与累计 Token，区分单次用量。The dashboard labels CRI and business metrics and separates cumulative usage from the last model request. Thanks to @yaoboyuzuishuai for #132 and #133.
- [离线验收](https://github.com/sky-bai/opsagent/blob/v0.10.0/docs/casebook-acceptance.md) · 原生包附带虚构案例、16 条标注查询及验收脚本。The fixtures check retrieval, abstention and scope isolation. They do not measure production diagnosis accuracy.

**升级 · Upgrade**　保持原配置、不启用检索时可沿用相同范围的 v0.9.0 初诊历史。启用或停用检索、更换环境时使用独立历史库。更改案例后需重启。Use a separate `--history` file when switching retrieval on or off or changing the environment. Restart after updating the file. Keep reviewed casebooks private.

## v0.9.0

**接口诊断与证据复核 · Route diagnosis and evidence review**

从异常接口展开整窗统计、请求样本与证据缺口，按建议继续核实。默认不开启模型。Inspect window counts, sample evidence and missing information before deciding what to check next. No model key is required.

- [诊断面板与升级演练](https://github.com/sky-bai/opsagent/blob/v0.9.0/docs/rca-acceptance.md) · 接口详情展示整窗交集、有限样本、证据缺口和只读核查建议。增加模拟日志平台异常、告警保持和 v0.8.0 历史库往返验证。Discovery now separates observations, samples, gaps and optional review priorities. Offline checks cover source failure, alert continuity and rollback to v0.8.0.

- [模型回答纠正与预算](https://github.com/sky-bai/opsagent/blob/v0.9.0/docs/monitor-ai.md) · 常规排序和发现复核遇到指定校验失败时，可在预算内再请求一次，用 `ai_repair` 记录结果。显式选择 Ollama Cloud 的默认 `max` 档时，单次输出默认值和上限均为 8192 Token。Ranking and discovery can spend one more budget slot to correct a rejected reply. Explicit Ollama Cloud with max thinking now defaults to 8192 output tokens per call, also the upper limit.

- [交叉分析与复核质量](https://github.com/sky-bai/opsagent/blob/v0.9.0/docs/review-quality.md) · 按请求统计慢请求与业务失败交集，为模型校验失败提供固定原因码，并在本地评估排查优先级。Discovery can now compare overlapping failures and latency, explain rejected model replies and report agreement with a local triage heuristic.

- [接口告警复核](https://github.com/sky-bai/opsagent/blob/v0.9.0/docs/discovery.md#ai-复核) · 发现模式可显式启用 `--discovery-rca --ai`，在通知处理后按汇总证据复核最多一个告警接口。Optional AI review ranks two leads for at most one eligible route per alert change. Local alerts and notifications stay unchanged.

- [依赖证据](https://github.com/sky-bai/opsagent/blob/v0.9.0/docs/discovery.md) · `--vl-dependencies` 区分单次请求与同窗资源指标，标明缺口和冲突，并合并重叠耗时。Opt in to structured MySQL, Redis and RabbitMQ evidence without double-counting overlapping operations.

- [应用事件关联](https://github.com/sky-bai/opsagent/blob/v0.9.0/docs/discovery.md) · 发现模式可选 `--vl-trace-field`，按服务、窗口与请求标识核对应用事件，报告关联覆盖率和证据缺口。VictoriaLogs can optionally correlate application events with selected samples and report coverage without retaining identifiers.

- [接口初诊](https://github.com/sky-bai/opsagent/blob/v0.9.0/docs/discovery.md) · 新增 `monitor --discovery-rca`，在独立历史库中保留有限请求摘要，展示异常事实、证据缺口和下一步检查。Opt in to local triage for CRI or VictoriaLogs discovery with a fresh history file. Local triage alone adds no queries or model calls.

- [Nginx 独立计数](https://github.com/sky-bai/opsagent/tree/v0.9.0/examples/nginx) · 可选核对两个时间窗的筛选后请求数。另有 [Go slog 回放示例](https://github.com/sky-bai/opsagent/tree/v0.9.0/examples/sdk-client/slogdemo)和 CRI 空轮询与过滤回归测试。Check filtered Nginx counts against independent totals, replay structured Go logs and distinguish idle from filtered CRI batches.

### 离线体验 · Offline check

解压原生包后运行以下命令。Run from an extracted native archive with Python 3.

```sh
python3 scripts/check-discovery.py ./opsagent --rca
```

### 兼容性与限制 · Compatibility and limits

先停写并备份。普通发现沿用原参数可复用旧库。切换到初诊、关联或依赖采集时另建历史库。回退时恢复旧程序、参数和旧库。开启 AI 后，纠正请求可能额外计费。建议与规则一致也不能证明根因。

Back up history before upgrading. Keep ordinary discovery settings to reuse the previous database. Use a fresh database for RCA, trace correlation or dependency collection. Roll back with the previous binary, flags and matching database. Optional AI retries can incur charges. Agreement with a heuristic does not confirm a root cause.

## v0.8.0

**接口自动发现与历史基线 · Automatic route discovery and historical baselines**

用一份 CRI 日志或限定服务的只读 VictoriaLogs 查询发现异常接口。无需先列出每条路径，也无需模型密钥。[使用说明与控制台截图](https://github.com/sky-bai/opsagent/blob/v0.8.0/docs/discovery.md)

- **发现变慢的接口**　优先比较前 7 天同一 UTC 时段，历史不足时改用之前 7 个窗口。至少 3 个合格窗口才计算 P95 中位数。达到正基线的 2 倍且增加至少 100 ms 时触发相对告警。
- **识别小流量异常和业务失败**　默认 1–4 次请求只观察，5–19 次可按重复慢请求或业务失败告警，20 次起启用常规 P95 和 5xx 规则。支持按接口覆盖阈值、观察单次极慢请求、展开嵌套 JSON 和单列 HTTP 200 中的业务失败。
- **核对证据**　控制台展示样本量、异常原因和历史对比。支持固定窗口回放，查询统计反映客户端开销。多接口 CRI 监控连续两轮读到半行才发出共享提醒，保留各接口的告警和冷却状态。

Discover routes in one pass over a CRI log or through service-scoped, read-only VictoriaLogs queries. No model key is required. [Guide and screenshots](https://github.com/sky-bai/opsagent/blob/v0.8.0/docs/discovery.md#english)

- Compare P95 with the median of at least three eligible windows from seven prior daily UTC slots, falling back to seven recent windows. Relative alerts require both 2× the positive baseline and a 100 ms increase.
- Watch isolated extreme requests, alert on repeated failures in sparse traffic and override thresholds per route. Extract nested JSON and distinguish business failures within HTTP 200 responses.
- Review sample counts, alert reasons and client query costs, or replay a fixed window. Multi-route CRI monitoring now confirms a partial line on the second poll and preserves route alert state.

### 离线体验 · Try it offline

在原生包解压目录执行以下命令，用虚构数据验证基线、路径隐藏和重启去重。Run this from an extracted native archive with Python 3 to test discovery on synthetic data.

```sh
python3 scripts/check-discovery.py ./opsagent
```

### 升级与限制 · Upgrade and limits

升级前备份程序和历史库。启用发现、更换数据源或修改策略时新建独立历史库。每窗最多 512 个接口，报告最多展示 64 个。默认路由 ID 可被猜测，请谨慎开启模板显示。

Back up the binary and history together. Use fresh private history for discovery and source or policy changes. Reports display up to 64 of 512 routes per window. Route hashes are guessable. Review paths before enabling templates. macOS binaries have no Developer ID signature or notarization. The Linux amd64 container is for offline replay. [Installation and rollback](https://github.com/sky-bai/opsagent/blob/v0.8.0/RELEASING.md)

Thanks to @Pybsama for testing saved route rankings across restarts in #102. [Full comparison](https://github.com/sky-bai/opsagent/compare/v0.7.0...v0.8.0)

## v0.7.0

**一份日志，分别监控多个接口 · One CRI stream, independent route alerts**

### 从一个接口扩展到八个

- 用 `monitor --live --cri-follow --cri-routes` 在同一服务中选择 2 至 8 个接口。一个读取位置，按接口统计 P95、慢请求占比和 HTTP 5xx，分别告警和恢复。原单接口命令保持可用。
- 看板保留最近 60 分钟的接口趋势。`--cri-min-requests` 默认 1，可提高延迟告警和恢复所需的样本数。达到 5xx 阈值仍会告警。`idle` 区分目标接口空闲与整个日志流缺少证据，`stream.triage` 给出只读核查建议。
- `explain-trace` 分析单次请求中子调用未覆盖的时间。空白可能来自等待、计算或缺少埋点，不能直接认定根因。

### Try the native archive · 解压后离线验证

```sh
./opsagent explain-trace \
  --file examples/incidents/device-command-polling/spans.jsonl \
  --trace aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --service orders --json
```

The synthetic request takes 1,640 ms. Overlapping direct children cover 30 ms in total, leaving 1,610 ms to investigate. No account or model is required.

Follow [the multi-route walkthrough](https://github.com/sky-bai/opsagent/blob/v0.7.0/docs/cri-follow.md#multi-route-monitoring) to monitor 2–8 routes with one reader, independent alerts, low-volume safeguards and an hour of persisted minute trends. See [the eight-route Linux test](https://github.com/sky-bai/opsagent/blob/v0.7.0/docs/resources/monitor-acceptance.md) for the workload, checks and resource measurements.

### Upgrade · 升级

保留原程序和历史库的配套备份。切换单接口和多接口、修改接口集合或别名、调整最低请求数时请使用新历史库。仅调整顺序无需换库。

Back up the binary and history together before upgrading. Keep the original history for rollback. Use a fresh database when switching modes, changing the monitored routes or labels, or changing the minimum request count. [Upgrade guide](https://github.com/sky-bai/opsagent/blob/v0.7.0/RELEASING.md) · [All changes](https://github.com/sky-bai/opsagent/compare/v0.6.0...v0.7.0)

## v0.6.0

**Growing CRI logs, rolling latency and gap alerts · 持续日志监控与完整性告警**

### 接口变慢时，先看最近五分钟

- `monitor --live --cri-follow` 现在可以持续读取一个接口的容器日志。按匹配请求计算滚动 P95、达到耗时阈值的条数和占比、HTTP 5xx 比例。看板同时显示文件积压和历史缺口。无需模型密钥。
- `tail` 在有积压时每轮可连续读取多批。使用 `--archive-prefix` 可续读已重命名的文件，保存多文件检查点。原地截断可能永久删除未读数据。发现历史缺口后需要人工核实，积压清零不会自动解除警告。
- 单次 `diagnose --source cri` 显式指定 `--api-p95-ms` 时新增 `latency_limit`。混合日志的 Go 示例见 [#79](https://github.com/sky-bai/opsagent/pull/79)，慢请求统计见 [#82](https://github.com/sky-bai/opsagent/pull/82)。

### Try the native archive · 解压后离线验证

```sh
./opsagent diagnose --source cri --service orders-api \
  --file examples/cri/mixed.cri --cri-request-message request.done \
  --method POST --route /checkout --api-p95-ms 2100 --json
```

Two of six records match. One request reaches 2,100 ms, so `latency_limit.rate` is 0.5. HTTP 200 alone cannot establish a business outcome. See the [incremental monitor walkthrough](https://github.com/sky-bai/opsagent/blob/v0.6.0/docs/cri-follow.md) for a live, synthetic example and the [Go SDK example](https://github.com/sky-bai/opsagent/tree/v0.6.0/examples/sdk-client/crirequests) for stdin filtering.

### Upgrade · 升级

For incremental monitoring, use a dedicated new `--history` file. Existing fixed-export monitors keep their defaults. Use a new checkpoint to enable numbered archives in `tail`. An incomplete or stale sample cannot clear an incident. In-place truncation can destroy unread bytes. Reconcile a historical gap before starting a new history.

增量监控要使用独立的新历史库。给 `tail` 开启编号归档时需新建检查点。Go SDK 的 `CRIOptions` 和 `CRIResult` 增加了字段，按位置初始化的客户端需改用具名字段。Use keyed literals for these two public Go structs. Run SDK tests before upgrading.

[Full comparison / 完整变更](https://github.com/sky-bai/opsagent/compare/v0.5.0...v0.6.0)

## v0.5.0

**API latency and business outcomes · 接口耗时与业务结果诊断**

Find routes with persistently high latency, distinguish an HTTP 200 from a successful operation and follow the evidence through recovery. The demo uses fictional data and requires no model key.

**升级注意 · Nginx history**

升级后首次使用 Nginx 监控时，请给 `--history` 指定一个新文件。停止旧监控后，可用 `./opsagent dashboard --history old.db` 只读浏览原记录。新库不继承旧告警及冷却状态。

Use a fresh Nginx history file even if you keep the defaults. History now checks the route and window to prevent a healthy endpoint from clearing a different endpoint’s alert. Old files remain readable in the dashboard.

### 离线体验 · Try it offline

解压原生程序包，执行以下命令，打开 [本机控制台](http://127.0.0.1:8787/)。选择 `/orders/:id`，观察慢请求、缺失、低样本与恢复。按 Ctrl+C 结束演练。

```sh
./opsagent monitor --demo --every 5s --dashboard 8787
```

[Dashboard guide / 控制台指南](https://github.com/sky-bai/opsagent/blob/v0.5.0/docs/monitor.md) · [Preview / 预览](https://github.com/sky-bai/opsagent/blob/v0.5.0/docs/assets/route-trend.png)

### 功能与限制 · Highlights and limits

- **慢接口排行与趋势**　用 `--rank-routes` 配置 Nginx 路由模板，按当前窗口 P95 排行。趋势图和键盘可访问的明细表展示 P50、P95、P99，区分真实零值、低样本与缺失。The local chart uses the latest check and up to 100 saved transitions. Repeated checks are not a continuous time series.
- **持续偏慢**　用 `--api-p95-ms` 在快照、Nginx 回放和监控中检查绝对耗时。原有相对规则仍然生效。The Go SDK adds `WithAPIP95ThresholdMS`. Use keyed literals for `nginxlog.Window` and `outcomes.CRIOptions`. Snapshot JSON is unchanged.
- **业务结果**　[按服务映射结果码](https://github.com/sky-bai/opsagent/tree/v0.5.0/examples/outcomes)，识别 HTTP 200 下的业务失败，取消和未知结果不进入失败率分母。Business outcomes and HTTP 5xx counts are independent.
- **容器日志**　[按消息、方法和路径筛选单服务 CRI 日志](https://github.com/sky-bai/opsagent/tree/v0.5.0/examples/cri)。Linux 和 macOS 可用 `tail` 断点续读 CRI 或业务结果 JSONL，并报告轮转或截断缺口。The monitor checks a fixed export each round. Incremental batches do not send notifications or call a model.
- **可选云端排序**　[DeepSeek、OpenAI Responses 和 Ollama Cloud](https://github.com/sky-bai/opsagent/blob/v0.5.0/docs/monitor-ai.md) 默认关闭。显式开启后会发送汇总证据，可能产生费用。The default budget is three attempts per monitor process. Restarts reset the counter. Unknown usage is tracked separately. This is not a billing cap.
- **源码示例**　[慢接口与恢复](https://github.com/sky-bai/opsagent/tree/v0.5.0/examples/incidents/steady-latency) · [设备指令轮询](https://github.com/sky-bai/opsagent/tree/v0.5.0/examples/incidents/device-command-polling) · [Markdown 交接报告](https://github.com/sky-bai/opsagent/tree/v0.5.0/examples/sdk-client/markdown) · [消息队列清空](https://github.com/sky-bai/opsagent/tree/v0.5.0/examples/sdk-client/mqdiag) · [Synthetic resource measurements](https://github.com/sky-bai/opsagent/blob/v0.5.0/docs/resources.md)

感谢 [@walmart4676](https://github.com/walmart4676) 和 [@yaoboyuzuishuai](https://github.com/yaoboyuzuishuai) 贡献示例、回归测试、排行、趋势图和历史隔离修复。

[Full comparison / 完整变更](https://github.com/sky-bai/opsagent/compare/v0.4.0...v0.5.0)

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
