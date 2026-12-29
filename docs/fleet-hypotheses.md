# 从异常到可证伪的业务假设 / Business hypotheses

[English](#english) · [业务分类和任务信号](fleet-patterns.md) · [跨窗趋势](fleet-trends.md) · [离线日报](fleet-daily.md)

## 先离线试用

在源码仓库根目录运行。虚构样例里，支付服务末窗 8 行错误中有 7 行超时，另有独立观测的 2 个操作共重试 6 次。两组数字的分母不同，不能直接相加。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --signals examples/fleet/signals.json --auto-review --format markdown

go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --signals examples/fleet/signals.json --auto-review --review preview
```

第一条从本地规则生成待验证的建议。第二条在 `proposal.preview` 展示消息，不读取模型凭据、不写额度、不请求云端。若用 `--hypotheses` 代替 `--auto-review`，手动核查允许低于自动门槛的正数信号。两种模式均附带趋势。未提供信号文件时，只依据窗口里的错误行和趋势提出核查方向。

## 怎样读 proposal

- `service` 是本地服务别名。`evidence` 是本次候选中的临时序号，`signal` 和 `count` 指向同一服务末窗的观测。先看 `source`、`gate` 和 `fallback`，预览、跳过和回退仍可显示规则建议。
- `hypothesis` 列出可能解释，`check` 指定怎样验证，`refute` 指定反证。模型只能引用同一条观测允许的组合。比如业务参数异常可核对客户端与服务端的字段约定，也可以按批次分组对照。
- `related` 为同一服务同一末窗的第二条观测序号。模型可预测两类信号在独立操作上重合或分离（`coincident`、`independent`）。没有联立时，可预测下一窗持续或短暂（`persists`、`transient`）。预测需用新的观测验证。仅凭同窗不能得出交集。
- `source=model` 表示结构化响应通过引用与语义检查。`hypothesis=stop` 表示模型不再提出假设。越界引用、错配核查方法、额外字段和无效预测均退回规则。`note` 来自本地固定说明，模型不能输出可执行动作。任何分支均保持 `root_cause=unknown`。

## 自动复核与费用

在授权的调度器里，对每份新窗口文件执行一次。以下命令会使用 `OLLAMA_API_KEY`，符合条件时产生费用。请先核对上面的预览，使用受信任的本地目录并限制访问。示例中的文件名由调度器换成实际文件。

```sh
mkdir -p -m 700 "$HOME/.opsagent"
opsagent fleet --file windows.json --signals signals.json \
  --auto-review --review ollama-cloud \
  --review-state "$HOME/.opsagent/fleet-review.json"
```

仅 `--review ollama-cloud` 允许付费。`--auto-review` 对每个服务的**末窗**分别判断。以下任一条件可触发。

- 任务异常、重试风暴或错误突发达到[分类判据](fleet-patterns.md)。
- 单个参数、超时或拒绝类别至少 5 行。
- 没有以上具体信号，但错误至少 20 行，或趋势为 `spike`、`sustained`。

服务之间不累加。按任务或重试、具体分类、一般报错分层，层内按数量和稳定的本地顺序选最多 8 条观测。每次执行至多请求一次，替代原有云端排序与多轮关键词核查。请省略 `--plan`、`--rounds`。其他本地采集器仍需单独审核。预览业务假设时请使用静态补证文件。

| gate | 含义 |
|---|---|
| `below_threshold` 或 `no_signal` | 无符合条件的信号，跳过云端 |
| `offline` 或 `preview` | 仅本地规则或预览，不预占额度 |
| `manual` | 手动核查，未使用自动调度额度 |
| `reserved` | 已在模型请求前记录本次预占 |
| `busy`、`replayed_window` | 同一状态有并发写入，或结束时间未向前推进 |
| `cooldown`、`daily_limit` | 距上次预占不足 15 分钟，或当前 UTC 日已预占 8 次 |
| `unchanged_evidence` | 开发版启用 `--adaptive` 后，候选组合未变，仍在延长等待期内 |

每条调度流固定一个专用状态路径，按本机 UTC 时钟限额，以输入窗口结束时间去重。多个不同路径互不共享额度。默认预占保存版本、两个时间和计数。并发进程通过同目录独占锁和原子替换防重。预占后失败也占一次，避免超时重发。状态文件损坏、权限不符或无法写入时停止请求。进程异常退出可能遗留 `.lock` 目录，确认没有并发调用后再由维护者清理空锁。不要删除状态文件来处理重复窗口。该限制无法替代供应商账户总预算。

**v0.14.0 开发中**　[自适应调度](fleet-adaptive.md)兼容读取旧账本。`--adaptive` 预占时额外保存本地候选摘要 `evidence_digest`，不发送给模型。v0.13.0 会拒绝含该字段的文件。关闭开关后，下一次成功预占恢复旧字段集。不要混用版本或删除账本。已保存的完整报告可以[离线验证预测](fleet-verify.md)。

云端只收到临时序号、固定分类与趋势、计数、候选词汇和固定提示词。不发送服务名、日志原文、请求编号、代码、日报或本地状态路径。默认不安装任何定时任务。

## English

Run the first two commands offline. `--hypotheses` builds a local investigation plan, including weak signals. `--auto-review` restricts it to latest-window anomalies. Both include trends. Check `proposal.preview` before enabling paid review.

A job anomaly, retry storm, burst or at least five errors in one specific class qualifies. Otherwise the fallback is at least twenty errors or a spike or sustained high share. Only the top eight eligible facts are projected. The model selects an evidence-bound explanation, a check and a counterexample. It can predict persistence or link two observations from the same service and predict overlap or independence. Local validation rejects inconsistent combinations. No action runs and the root cause remains unknown.

Scheduled cloud review requires `--review ollama-cloud --auto-review --review-state PATH` and a dedicated private path per stream. The command reserves before sending. A replay, concurrent lock, 15-minute cooldown or eight reservations per UTC day suppresses a new request. Failed attempts consume a reservation. If a process crashes, check for live writers before removing a stale empty lock directory. Manual review bypasses the scheduled budget. There is at most one provider call per invocation in these modes. No raw logs, identifiers, timestamps or local reports are sent. Use a separate scheduler to invoke the CLI.

**In development for v0.14.0** · [Adaptive review](fleet-adaptive.md#english) reads older ledgers. An `--adaptive` reservation adds a local `evidence_digest` that v0.13.0 rejects. The digest never goes to the model. Unchanged candidates may trigger an additional wait marked `unchanged_evidence`. The next successful fixed reservation restores the original fields. Avoid mixing versions or deleting the ledger. [Verify forecasts offline](fleet-verify.md) using archived full reports.
