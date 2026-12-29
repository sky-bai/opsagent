# 业务告警分级与根因复核 / Incident review

[English](#english) · [自动补查](fleet-terminal-collector.md) · [跨窗追踪](fleet-terminal-evidence.md) · [钉钉通知](fleet-notify.md)

在源码根目录执行以下离线样例。命令只读取虚构文件，不调用模型、不发送通知。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/notice-batch-windows.json \
  --terminal-evidence examples/fleet/terminal-evidence.json --incident-review preview
```

`incident_review.grades` 按等级和服务名排列，每个服务只展示最优先的一条原因。`api` 的一组回复被显式规则归为系统异常，因此为 `urgent`。`worker` 有任务完成记录，也有一次明确超时。两次尝试分别统计，成功不能覆盖之前的超时。`focus` 是本轮优先复核对象。`choice` 是有待验证的假设和下一项核查。模型不能执行工具、改变等级、关闭事件或自动修复。

| 等级 | 代表性证据 | 如何处理 |
| --- | --- | --- |
| `urgent` | 系统异常码、确认的传输失败、执行失败或明确超时 | 优先查业务影响和对照请求 |
| `review` | 覆盖不足、方法多义、缺回复、冲突或过期未确认 | 先验证数据完整性，不能据此断言失败 |
| `info` | 规则已知的参数错误或预期拒绝、未到期的待确认、已完成 | 观察趋势。存在更高优先级证据时以高者为准 |

- `--incident-review rules` 只做本地判断。`--terminal-collector` 或 `--terminal-history` 在没有显式复核模式时启用该模式。原有单窗输入不自动调用模型。
- `--incident-review preview` 把即将发送的脱敏业务 JSON 放在 `incident_review.preview`。它不请求模型，但如显式指定业务采集器，该程序会运行。使用已导出的文件可完全离线。不要混用真实群通知、其他付费复核和通用采集器。
- `--incident-review ollama-cloud` 仅在获得授权后使用，需在进程环境中安全注入 `OLLAMA_API_KEY`。每次命令最多发起一次 Max 计费请求，沿用项目固定的 Ollama Cloud 模型和 60 秒超时。不能与另一种复核、通知或通用采集器混用。每次执行独立计费，不提供跨进程的消费限额。
- 仅选取排序最靠前且拥有终态证据的紧急或待核查服务。普通信息、仅有日志计数、补查失败或没有可用证据时不发请求。补查状态 `partial` 不能解释为其余服务正常。跨窗已关联的尝试只参与一次分级，原末窗统计和历史队列仍分别可见。
- 除固定提示和候选，仅发送分类和数值。若已有同服务的代码核对结果，还可包括匹配版本的常量数和候选返回点数。它们不能证明执行过某一行。服务名、来源、时间、方法、关联编号、业务码值、代码和日志原文均留在本地。
- Go 只接受候选列表内完全匹配的假设和核查步骤。允许选择 `insufficient`，表示需要对照样本。非法输出或请求失败保留规则结果，查看 `source`、`fallback`、`request_attempts`、`usage`。不要将分级视为故障根因或可用性判定。告警发送和恢复策略保持独立。

## English

Run the fixture above to inspect `incident_review.grades` and the redacted JSON in `preview`. No credentials are needed. Priority is deterministic. An explicit failure or timeout is urgent, missing coverage requires review, and a verified benign outcome is informational unless a stronger signal exists. Use `--incident-review rules` for local analysis. History or automatic evidence collection enables rules by default. A matched previous attempt is not graded again as a new orphan.

`preview` never calls a model, but an explicitly selected terminal collector still runs. Use static files for an entirely offline preview. Only after authorization, provide `OLLAMA_API_KEY` through a trusted environment and select `--incident-review ollama-cloud`. Each invocation can incur one Max request for the highest-priority eligible service. The timeout is 60 seconds. Do not combine it with other reviews, notifications or generic collectors. There is no shared spending limit between invocations.

Only numeric evidence, fixed categories and allowed hypotheses leave the process. Optional same-service counts of code matches and candidate sites do not establish which branch ran. The model can select a supported pair or request more evidence. Invalid responses and cloud errors fall back to local advice. It cannot change severity, mute an alert, run a tool or approve a fix. See `source`, `fallback` and `usage` for the actual outcome.
