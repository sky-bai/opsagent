# 按事件自主调查 / Incident investigation

[按需只读补查 / On-demand evidence](fleet-investigate-probe.md) · [错误分类 / Clustering](fleet-investigate-clusters.md)

[English](#english) · [指纹与恶化判定](fleet-investigate-episodes.md) · [传播与影响](fleet-investigate-impact.md) · [工具、预算与审计](fleet-investigate-tools.md) · [虚构样例](../examples/fleet/investigate.json)

[VictoriaLogs 指纹采集](fleet-investigate-victorialogs.md) · [钉钉事件摘要](fleet-investigate-notify.md) · [同窗离线对照](fleet-investigate-compare.md)

## 从源码离线试用

在仓库根目录运行。使用已导出的匿名统计，无需模型、日志平台或群机器人。已安装的 v0.16.0 不含此子命令。

```sh
go run ./cmd/opsagent fleet investigate --file examples/fleet/investigate.json --notify preview --format markdown
go run ./cmd/opsagent fleet investigate --file examples/fleet/investigate.json --review preview --budget 2
```

第一条生成调查与通知回放。第二条只预览发给模型的首轮消息。默认格式是 JSON，省略 `--notify` 时仍计算回放状态，但不显示通知正文。

| 样例时间（UTC） | 观测 | 解释 |
| --- | --- | --- |
| 00:10 | 首个模式触发提醒 | 开始追踪该次事件 |
| 00:40 | 同一事件恶化 | 同一事件最多升级一次，仍受群限流保护 |
| 01:10 | 原模式确认恢复，另一模式开始告警 | 两个独立事件可同窗出现，合并为一条通知 |

第一个事件共 50 行错误。按入口去重，有 4 个独立请求，3 个失败，1 个成功。样例独立给出了完整分母，因此可报告 75%。`api → worker → store` 有调用证据，`store` 是待查候选。`billing` 仅时间重叠。第二个事件入口结果未知，失败率保留 `null`。不要把多个模式内的影响数直接相加，同一请求可能出现在不同事件中。

## 接入自己的匿名导出

- 输入为单份 `schema: 1` JSON，最多 8 MiB、2,048 个事件。先由可信采集方生成稳定别名和完整的连续窗口。`minutes` 表示采样间隔，`series` 按来源、服务、匿名指纹分组。缺窗直接留空，不能伪造零值。`fleet investigate` 默认不连接线上日志平台。如需先采集可使用独立命令 `fleet collect`。
- 可先只传 `series` 生成时间线。追加 `cases` 时，同步传入 `service`、`source`、`fingerprint`、`start`、`end`，严格匹配输出中的 `episode`。起止均为窗口结束时刻，分别取首次见错和最新一步（含确认恢复的窗口）。每次事件只接收一份 `evidence` 和可选 `feedback`。过期、重复或无对应事件的附件会拒绝整份输入。
- `id` 由上述三种别名、首次见错时刻和采样间隔决定。每次重放应保留在途事件的首窗和必要历史。截掉首窗、改变采样间隔或更换别名可能重置身份，产生重复提醒或再次付费。文件、输出和审计目录都应按内部数据保护。
- 观察 `cases[].impact` 的请求、失败、未知、`affected` 和证据缺口。`investigation.steps` 是实际读取的本地统计。传播图和影响统计来自全部输入，模型只选择调查顺序，无权执行任意查询、发送消息或修改业务。

## 反馈与复盘

`feedback.alert` 接受 `actionable` 或 `false_positive`，`advice` 接受 `accepted` 或 `rejected`。人工核实后才可填 `confirmed_cause`，可选 `dependency`、`capacity`、`configuration`、`deployment`、`client`、`application`。未知时省略，误报不得同时填确认根因。标签由输入方负责，系统无法鉴别标注人身份。

`quality` 的误报占比与建议采纳率分别以已评价的告警与建议为分母。模型有效选择率以本次模型请求为分母，包含合法停止。工具完整率以实际工具读取为分母。请求证据覆盖率和人工确认占比以全部事件为分母。无分母返回 `null`。这些指标都不能单独衡量根因准确率。已知 Token 与用量缺失次数分开记录。`investigation_ms` 和 `mean_investigation_ms` 只统计本次实际启动的云端调查循环，包含失败，离线回放不计时。

`postmortem` 仅对观测到恢复的事件生成。从首次见错窗口的开始到恢复窗口的结束计时，包含恢复确认期，存在缺口时请核查时间线。样例的跨度为 65 分钟。未核实根因保持 `unknown`。只有人工确认后才标记为知识库候选，不自动写入知识库。

## 两条独立的可选路径

1. 经授权后才可用 `--review ollama-cloud --case ID --review-dir DIR --budget 2`。一次只调查一个事件，使用专用私有目录先登记再请求，最多 3 轮，不能同时开启通知。保留登记文件可阻止同一事件重复计费。详见[模型输入与失败处理](fleet-investigate-tools.md)。
2. 实际投递需要 `--notify dingtalk --notify-state FILE --audit-dir DIR`、[已授权的通知配置](fleet-notify.md)和默认本地规则。每个群只使用一个定时发送任务，同一群延续同一状态文件，避免与旧模式并发调度。切换模式前先预览，旧模式未记录指纹身份。真实投递只检查最近一个已结束且未过期的窗口。`decisions` 按事件时间从空状态模拟，真实结果单独看 `delivery` 和[逐窗记录](fleet-investigate-tools.md#逐窗通知审计--notification-audit)。

真实通知按墙钟限制每 30 分钟最多一条、东八区每天最多六条。发送失败也会预留额度。优先显示恶化事件，长消息省略的项目不会记为已经通知。只有后续仍符合条件时才可再次提醒。每个群最多 256 个打开的指纹状态。恢复在冷却期内被拦截时，只有后续持续观测到完整、流量可比的干净窗口才允许补发。不要通过删除状态来重发。

## English

Run the two source commands above for an offline Markdown replay and a model input preview. The v0.16.0 binary predates this command. A trusted adapter supplies anonymous, aligned windows in a schema 1 JSON file (8 MiB and 2,048 incidents maximum). Keep each active incident's first error window, cadence and aliases stable across exports. Optional evidence and feedback must match the episode's service, source, fingerprint and both window end timestamps exactly. The default investigation reads local exports. Explicit probing can retrieve bounded projections.

The sample shows an opening, one escalation and a recovery alongside a new fingerprint. Fifty error rows correspond to three failures among four verified requests. A second incident has an unknown outcome and a null failure rate. Do not sum overlapping populations. Read the [episode rules](fleet-investigate-episodes.md#english), [impact model](fleet-investigate-impact.md#english) and [bounded investigation tools](fleet-investigate-tools.md#english).

Rules are offline unless explicitly configured to probe. Cloud mode requires one explicit case, a persistent private claim directory and a budget of up to three calls. The model may select a local aggregate or stop. It cannot send notifications. Live delivery is a separate rules-only option requiring a current completed window, signed DingTalk configuration, shared state and a private audit directory. Keep one sender per group. Simulated decisions use event time. Real delivery uses wall time and records its own status. At most one message per 30 minutes and six per UTC+8 day are allowed. Omitted lines are excluded from state transitions.

Only rated cases contribute to the respective false-positive and advice adoption metrics. Choice validity counts validated decisions per model request. Completeness counts observed checks per tool read. Coverage and confirmation use all incidents. Empty denominators are null. Missing token usage stays separate. Only newly started cloud runs contribute to mean elapsed time. Recovery reports include the confirmation period and flag gaps. Confirmed causes come from human feedback only. Knowledge candidates require separate approval before ingestion.
