# 反证后的只读核查 / Read-only investigation after a contradiction

[English](#english) · [原始假设和预测](fleet-hypotheses.md) · [虚构请求计数](../examples/fleet-verify/checks.json)

## 短暂预测落空，下一步查什么？

`fleet verify` 读取归档预测和独立观测。原假设 `original` 与预测分开保存。假如模型猜测同一次请求重复打日志，并预测下一窗错误消失，新的完整窗口仍然报错会反驳“短暂”预测。仅凭这一点，重复打日志的解释仍有可能成立。

只有 `contradicted` 才会尝试反思。程序从同一信号的本地候选中挑选另一个假设，记录 `hypothesis`、核查方法 `check`、反证条件 `refute`，并设 `reflected=true`。这表示换了核查方向，是否有效还需看新证据。`supported` 和 `unknown` 保留原解释并停止。只有一个候选或缺少任务启停细目时转人工核对。超时和输入异常可提出另一种解释，仍需额外的调用耗时或参数证据。

## 请求计数示例

在源码仓库根目录运行。`--dir` 和 `--reviews` 分别指向同一环境的固定窗口导出和已归档的复核报告。

```sh
go run ./cmd/opsagent fleet verify \
  --dir examples/fleet-verify/windows --reviews examples/fleet-verify/reviews \
  --checks examples/fleet-verify/checks.json --max-steps 3 --format json
```

虚构的订单服务在两个窗口分别有 20 和 22 行错误。原假设是 `repeated_logging`。反思后，程序将 `workload_change` 列为待验证方向，对照请求量，查看是否存在稳定流量的反例。`steps` 会列出实际执行过的工具和数字。

| 只读核查 | 样例结果 | 下一步 |
| --- | --- | --- |
| `compare_traffic` | 总请求 80 → 85，变化在前窗的 ±20% 内。请求量接近，仍需检查流量构成。 | 去重对照 |
| `compare_request_counts` | 出现错误行的独立请求数 12 → 11，均小于错误行数。 | 只有出现一请求多行时才核查重试 |
| `inspect_attempts` | 出现错误行且有重试的请求数 2 → 4。 | 检查尚未执行的流量对照，或结束 |

若原假设是 `workload_change`，反思后从请求去重开始。每种工具每次排查最多执行一次，`--max-steps` 取 1 至 3。`checks_complete` 表示这条路径的可用核查已结束。`step_limit` 表示还有未执行的核查。重试请求数并不能证明额外日志来自重试。程序不会确认根因、触发模型请求、执行外部命令或修改业务。

## 补证格式与停止条件

`--checks` 可省略。提供时使用独立的本地普通 JSON 文件，最多 256 KiB。顶层 `schema` 为 1，`rows` 至多 1024 行。请先在可信环境完成请求关联，去掉原始日志、路径、请求 ID 和个人信息。每行包含以下数据。

- `service`、`source` 是稳定别名，`start` 为带时区的整分钟窗口起点，`minutes` 是 1 至 60 的整数。相同服务、来源、起点和长度的行不能重复。
- `error_lines` 必须等于窗口的错误行数。`requests` 是窗口内全部独立请求数，`affected_requests` 是其中至少关联一行错误的独立请求数。每行错误必须恰好归到一个请求。如果无法保证完整关联，应省略该行补证。出现错误日志的请求也可能成功。
- `retried_affected` 可选，表示上述请求中至少重试一次的请求数。各计数为 0 至 10 亿的整数。未观测的重试不能补成 0。

仅错误行和突发信号可以使用这组请求工具。两窗须同服务、同来源、等长、相邻、日志量变化不超过前窗的 20%、日志级别完整，且每窗至少 20 行日志和 20 个请求。窗口无法比较、补证缺失或错误行数不符、请求样本不足、需要但缺少重试计数时，分别停在 `incomparable_windows`、`missing_or_mismatched_counts`、`low_request_sample` 和 `missing_retry_counts`。这些都是局部核查的边界，未观察到的值不参与计算。

## English

Run the command above from the repository root. The verifier compares archived predictions with independent observations. Only a contradicted prediction can trigger reflection. A forecast that errors would disappear can fail even when the original explanation remains plausible. The report keeps `original`, then records an alternative hypothesis, check and refutation condition from the local allowlist. `reflected` means a different direction was selected. A single available hypothesis or missing job breakdown requires manual review. Timeout and invalid-input alternatives need external evidence such as spans or request validation.

For error lines and bursts, `--checks` supplies request aggregates. The example compares 80 and 85 requests, within ±20% of the original volume. Traffic composition may still have changed. Twelve then eleven distinct requests produced 20 then 22 error lines. Multiple lines per request trigger a retry check. Two then four affected requests had retries. These counts alone cannot establish whether retries produced the additional lines. If the first hypothesis was a workload change, investigation starts with the distinct-request check. No tool runs twice. The 1–3 step limit applies to each investigation. `checks_complete` means this path ended, not that the cause has been established. No external command, model call or remediation runs.

Use one fixed regular JSON file of at most 256 KiB with `schema: 1` and at most 1024 entries in `rows`. Match stable `service` and `source` aliases, whole-minute RFC 3339 `start` and `minutes` (1–60). Duplicate keys are rejected. Each error line must be attributable to exactly one request. Count `requests` once per distinct request and `affected_requests` once per request with at least one error line, regardless of application outcome. Optional `retried_affected` counts affected requests with retries. Use integers from 0 to one billion. Omit a row if attribution is incomplete. Never include request IDs or raw logs.

Both windows must be adjacent, equally long, within ±20% of the original log volume, fully labeled and contain at least 20 lines and 20 requests each. A missing export, mismatched `error_lines`, insufficient sample, missing retry counts or exhausted step budget stops the investigation with an explicit reason. Missing data stays unknown.
