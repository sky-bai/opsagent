# 按异常变化安排复核 / Adaptive review cadence

[English](#english) · [基础触发条件与费用](fleet-hypotheses.md)

同一服务错误行数从 25 变到 26，通常无需马上重复询问模型。`--adaptive` 让同类异常等待更久，给新信号留出额度。省略开关沿用固定冷却。

## 先离线核对

下列命令只预览候选和发给模型的消息。预览不读取调度状态，无法预测实时额度是否充足。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --signals examples/fleet/signals.json --auto-review --review preview
```

## 启用付费调度

仅在授权的调度器上使用。预先在独立服务中提供 `OLLAMA_API_KEY`，每次传入最新窗口和匹配的信号文件。`--signals` 可省略。每次至多一次计费请求。

```sh
mkdir -p -m 700 "$HOME/.opsagent"
opsagent fleet --file windows.json --signals signals.json \
  --auto-review --adaptive --review ollama-cloud \
  --review-state "$HOME/.opsagent/fleet-review.json"
```

按调度流使用同一私有路径，保持服务与来源别名稳定。先应用原有触发条件、并发锁、窗口去重、15 分钟冷却和每个 UTC 日 8 次预占上限。表中时长从上一次预占开始算，跳过窗口不会重置计时。

| 末窗候选与上次预占比较 | 最短间隔 |
|---|---|
| 新候选组合或原状态没有摘要 | 15 分钟 |
| 组合不变，含任务异常、重试风暴、`spike` 趋势或单条候选计数至少 100 | 30 分钟 |
| 组合不变，其他情况 | 60 分钟 |

第一份合格窗口可立即预占。15 分钟内显示 `proposal.gate=cooldown`，超过基础冷却仍需等待时显示 `unchanged_evidence`。UTC 跨日只重置当日次数。超时或无效响应也占用一次。不同路径不共享上限，账户总费用需另行监控。

只比较入选的至多 8 条候选。每条包含本地服务与来源、信号种类、趋势、是否满足高优先条件及允许的假设集合。排序变化、时间变化及没有改变这些条件的计数波动均忽略。分类计数可指错误行、重试次数等不同单位，时间间隔是调度规则，不能推算业务影响。

新版本可直接读取旧版状态文件。自适应预占额外写入一个本地 SHA-256 摘要，仍需按敏感数据保护，不发给模型。停用 `--adaptive` 后仍沿用原计数和基础冷却，下次成功预占时恢复旧字段。旧版程序会拒绝含新字段的账本。不要删除账本或并用两个版本。

## English

Preview the eligible evidence with the first command. Preview never consults the budget or contacts a provider. The second command can incur charges. Provide `OLLAMA_API_KEY` only to the authorized scheduler. Keep service and source aliases stable and use a private state file per input stream.

The first eligible window may reserve immediately. Existing locking, window deduplication, the 15-minute cooldown and eight reservations per UTC day still apply. A changed candidate set uses the 15-minute minimum. An unchanged set waits 60 minutes, shortened to 30 minutes for a job anomaly, retry storm, `spike` trend or any candidate count of at least 100. The additional wait returns `proposal.gate=unchanged_evidence`. Skips never restart the timer. Failed attempts consume their reservation. Midnight resets only the daily count.

The local digest covers up to eight selected candidates, including service, source, signal, trend, priority tier and allowed hypotheses. It ignores ranking order, timestamps and count changes within a tier. These thresholds govern scheduling only. They do not measure impact. Protect the digest as local state. It is never sent to the model.

Omitting `--adaptive` retains the fixed cadence. This version reads existing ledgers and preserves hard limits across mode changes. An adaptive reservation adds `evidence_digest`, which older binaries reject. The next successful fixed reservation restores the old field set. Never delete a ledger to reset the budget or mix versions on one state path.
