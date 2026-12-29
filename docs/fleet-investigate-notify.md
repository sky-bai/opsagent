# 钉钉事件摘要 / DingTalk incident summaries

[事件调查](fleet-investigate.md) · [影响范围](fleet-investigate-impact.md) · [通知与审计](fleet-investigate-tools.md) · [English](#english)

在源码根目录运行以下离线样例。预览不调用模型、不投递、不写通知状态或审计文件。

```sh
go run ./cmd/opsagent fleet investigate --file examples/fleet/investigate.json --notify preview --format markdown
```

## 怎样读一条消息

- **新告警与恶化**。错误行数只计本窗。若本次事件有入口请求证据，另列事件样本的去重请求、明确失败和结果未知数。只有经独立核实的完整分母、明确的全部结果才显示失败率。缺少事件级证据时，优先显示本窗已确认的失败请求数，缺失则提示核对。
- **下一步核查**。有冲突或未知结果时先查入口结果。调用证据不全时先查调用时序。仅有可追溯的传播候选时，才会提示疑似下游异常，需要用成功请求交叉验证。通知只用本地统计和固定文案。
- **恢复**。连续三窗满足恢复条件才进入通知流程。观测跨度从首个错误窗口的开始算到第三个合格窗口结束，包含确认期。若采集中断会标明缺口。因限流延后展示的时间不计入跨度。信号恢复不能证明业务修复。
- **人工标注**。根因确认和误报状态来自本地反馈。缺少标注时保持未确认。反馈没有独立时间戳，仅在导出的最后一个窗口显示当前标注，历史恢复消息中当时的确认状态保留为未知。

在虚构样例中，UTC 00:10 和 00:40 的消息只显示各自窗口已确认的 1 个和 2 个失败请求。01:10 才能看到第一项事件的 4 个去重请求、3 个明确失败和 65 分钟观测跨度。同窗另一项事件的入口结果未知，不能借用第一项的分母。

## 投递边界

事件附件只从其绑定的结束窗口起可用。早期回放不使用后续窗口的结果。保留批准的服务别名、公开展示的事件短码、时间、汇总计数及固定核查建议。禁止把日志、跟踪编号、原始指纹或个人信息填入别名。接口代号、依赖名称、请求编号、具体根因分类、模型输入及其原文都不进入消息。

一条事件摘要整体保留或省略。长消息优先展示升级项，省略项不提交通知状态。真实投递沿用同群的冷却和每日额度，受理失败也预留额度。历史预览使用独立模拟状态，无法预测真实发送是否被限流。实际投递请先核对[授权和状态要求](fleet-investigate.md)。

## English

Run the source command above for an offline preview. Counts of error rows refer to one window. Distinct requests, confirmed failures and unknown outcomes refer to evidence for one incident. Only a complete, verified population with known outcomes permits a failure rate. Without incident evidence the message uses a verified window failure count if available. A possible downstream failure calls for checking the order of calls and comparing successful requests.

Evidence only appears from its bound episode end. Feedback has no timestamp and is shown only at the export's latest window. Recovery duration includes the three-window confirmation period and excludes a delayed send. Gaps are flagged. A recovered signal alone does not establish a fix.

Only approved service aliases, short public incident codes, timestamps, counts and fixed templates are used. Raw fingerprints, individual request identifiers, specific dependencies, model responses and cause labels stay out of messages. Truncation omits entire items without committing their transitions. Actual deliveries continue to share group limits. Preview uses isolated state and cannot predict the group's remaining quota.
