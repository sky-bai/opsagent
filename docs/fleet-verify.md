# 验证排障预测 / Verify investigation forecasts

[English](#english) · [故障历史](fleet-incidents.md) · [反思与补查](fleet-reflect.md) · [付费调度](fleet-adaptive.md)

## 先复盘一个没有命中的预测

在源码根目录运行。使用包含本功能的原生归档时，将 `go run ./cmd/opsagent` 换成 `./opsagent`。整个命令只读取本地文件，不访问模型、执行外部命令或写入额度。

```sh
d=examples/fleet-verify
go run ./cmd/opsagent fleet verify --dir "$d/windows" --reviews "$d/reviews" \
  --checks "$d/checks.json" --memory "$d/memory.json" --environment lab \
  --max-steps 3 --format markdown
```

这里的窗口、模型回答、420 个词元和历史记录均为虚构演示。[原报告](../examples/fleet-verify/reviews/first.json)预测错误信号将消失。[新窗口](../examples/fleet-verify/windows/orders.json)仍有 22 行错误。程序只否定“下一窗消失”这项预测，保留重复打印的原假设。它提出流量变化作为备选解释，发现请求数从 80 变为 85，涉及错误行的独立请求从 12 降到 11，其中重试请求从 2 增至 4。接下来可以核对重试路径。当前根因仍是 `unknown`。

## 输入和时间边界

- `--dir` 必填。目录只放同一环境、相同周期的 [fleet schema 1 窗口导出](fleet.md)，每个文件 2–12 窗，最多 256 KiB。按服务、来源、UTC 起点合并，拒绝不同计数或部分重叠。缺窗可由其他导出补齐。最多 256 个服务来源组合、10 万个时间点。建议先仅提供这个参数检查时间线。
- `--reviews` 可选。放一个调度流的完整 `fleet --file ... --auto-review` 或 `--hypotheses` 的 JSON 输出，每个文件最多 2 MiB。使用稳定别名，保留原始预测和当时的窗口。按结束时间去重，同一结束时间只允许一个决策，多个独立调用请分目录。程序根据原窗口和业务分类重建模型候选，核对证据编号、假设、动作及反证。不能导入仅有结论的简表。存档需由调用方保证来源可信。
- 两个目录均要求固定快照，每目录最多 2048 个条目，JSON 合计不超过 32 MiB。拒绝符号链接。每轮重新分配别名的采集器需先在本地用各窗口的映射还原稳定标识，不能直接跨窗比较编号。
- `--checks` 提供[去重请求计数](fleet-reflect.md)。补查最多 3 步，缺少所需证据时明确停止。`--memory` 与 `--environment` 配合，按预测窗口结束时间查询[有效历史案例](fleet-incidents.md)。程序不写回案例。
- 复盘时先冻结预测，再独立收集验证数据。`forecast_at` 是预测依据的最后一个窗口的结束时间。原窗口必须也在 `--dir` 中，计数冲突中止。`persists` 与 `transient` 只比较紧邻下一窗。两窗须标注完整、各至少 20 行，后窗行数为前窗的 80%–120%。这是日志量可比检查，业务请求量仍需独立核对。不能跳过缺失窗口寻找支持证据。
- `error_lines` 看下一窗是否仍有错误行，`burst` 用相邻窗口重新计算突发条件。其他信号需提供 `--observations` 中同一服务、来源、时长和下一窗起点的独立观测。每项至少 20 个操作，`matched` 为符合原信号判据的操作数，零必须显式提供。未观测记为 `unknown`。

## 独立交集证据

下例是独立的文件格式示例。第一条用于下一窗超时观测。第二条核查原窗口里是否有同一操作既重试又超时。仅两种信号同时升高无法推导交集。

```json
{
  "schema": 1,
  "rows": [
    {"service":"orders","source":"app","start":"2026-01-01T00:10:00Z","minutes":5,"signal":"timeout","operations":80,"matched":0},
    {"service":"orders","source":"app","start":"2026-01-01T00:05:00Z","minutes":5,"signal":"retry_storm","related_signal":"timeout","operations":80,"matched":6,"other":5,"overlap":2}
  ]
}
```

`matched`、`other` 和 `overlap` 必须在同一组去重操作上统计，依次表示主信号、关联信号与两者交集。检验联立预测时两类计数都需大于零，交集不能超过任一计数，并集不能超过 `operations`。`coincident` 预测存在交集，`independent` 在此只表示观测样本没有交集，不能推断统计独立。文件上限 256 KiB，最多 1024 条，拒绝重复键。

## 如何读质量报告

默认 JSON 中 `results` 保留每条预测、判定、核查步骤和停止原因，`incidents` 给出生命周期。`quality` 中以下比率均在 0–1 之间，分母为零返回 `null`。

| 指标 | 分子 | 分母 |
|---|---|---|
| `support_rate` | 获支持的预测 | 获支持与有反证的预测之和，无法判断单列 |
| `reflection_rate` | 产生替代假设的次数 | 有反证的预测 |
| `valid_response_rate` | 通过本地校验的模型回答，包含主动停止 | 进入模型路径的手动和预占记录，包含回退 |

`gates` 统计调度决策。`reservations` 统计自动预占，`model_runs` 统计进入模型路径的记录，未必已经发出 HTTP 请求。仅对已报告用量求和，缺失次数见 `unknown_usage`。模型回答有效、预测命中与根因确认分别核对。实际金额以服务商账单为准。

## English

Run the command above for a fully offline replay. The sample forecast, token counts, request aggregates and past resolution are synthetic. The predicted disappearance was contradicted by 22 error lines in the next window. Three local checks compare volume, distinct affected requests and retries. A different explanation is testable, but the cause remains unknown.

Supply stable aliases, one environment and cadence in `--dir`. Use fixed schema 1 [window exports](fleet.md). Add `--reviews` for full fleet JSON reports generated with `--auto-review` or `--hypotheses`. Keep one final decision per window end per stream. Conflicting duplicates fail. Each directory allows 2,048 entries and 32 MiB of JSON, with 256 KiB per window file and 2 MiB per review. Use only trusted snapshots. Model candidates are reconstructed from the archived inputs.

A temporal forecast needs the same service, source and original window, followed by the exact next window. Both need complete labels, at least 20 lines each and a volume ratio of 0.8–1.2. Error lines and bursts use window data. Other signals need distinct-operation samples via `--observations` (schema above, up to 1,024 rows or 256 KiB). Joint predictions require a new measurement of both sets and their intersection in the original cohort. Require at least 20 operations. Zero overlap denotes disjoint observations, not statistical independence. Missing evidence stays unknown.

Use [read-only checks](fleet-reflect.md#english) and [confirmed memory](fleet-incidents.md#english) for follow-up. Default JSON reports supported / verifiable predictions, alternative explanations / contradictions and valid responses / model-path decisions. Empty denominators return null. A valid stop counts as a response without a prediction. Unknown usage is separate. Reservations and model-path decisions do not measure provider charges. [Adaptive cadence](fleet-adaptive.md#english) is a separate opt-in on the live command.
