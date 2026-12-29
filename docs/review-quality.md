# 慢请求与业务失败的交叉分析

[English](#english) · [发现模式](discovery.md) · [模型预算与外发范围](monitor-ai.md)

## 先核对是不是同一批请求

在发现模式中同时配置 `--discovery-rca` 和带 `business_result` 的 `--discovery-policy`。不需要模型。`discovery.routes[].overlap` 使用该接口在完整窗口中的每条请求。旧历史库中没有交集记录的窗口、或合并了不同阈值的窗口会省略该字段，不能按零处理。

例如下列虚构接口有 40 次请求、10 次慢请求、9 次业务失败。两者没有交集。即使业务失败率很高，慢请求仍需要单独排查。

```json
{"threshold_ms":1500,"slow":10,"slow_failed":0,"slow_unknown":0,"failed":9,"unknown":0}
```

- `threshold_ms` 优先取该接口生效的 `api_p95_ms`，未设置时取 `slow_ms`。耗时等于阈值也计入 `slow`。原有 `slow_requests` 和 `slow_fraction` 仍使用 `slow_ms`。
- `slow_failed` 和 `slow_unknown` 分别是慢请求中的业务失败数、业务结果未知数。慢且成功的数量等于 `slow - slow_failed - slow_unknown`。`failed` 和 `unknown` 是所有请求的对应数量。业务失败与 HTTP 5xx 可能重合。
- 同时存在延迟和业务失败候选且显式启用 `--ai` 时，外发数值增加 `slow_threshold_ms`、`slow_requests`、`slow_failed`、`slow_unknown`。这里模型的 `slow_requests` 对应 `overlap.slow`。只使用固定字段和整数，不发送样本、路径、标识、模型评分或历史回答。

## 模型回答为何被拒绝

最终结果为 `ai_status=fallback`、`ai_reason=invalid` 时，查看 `ai_validation` 确认最后一次回答被拒绝的原因。历史记录没有这个字段时无法追溯具体类别。未保存原始回答、思考过程或错误正文。

| 类别 | 含义 |
| --- | --- |
| `config`、`request` | 本地配置或构造请求有误，通常在请求前跳过 |
| `envelope`、`response_size` | 提供方响应结构无效或超过 64 KiB |
| `truncated`、`tool_call` | Ollama 报告长度截断或返回了工具调用 |
| `output_limit`、`answer_size` | 用量超过输出上限或回答超过 2,048 字节 |
| `empty`、`json`、`fields` | 空回答、JSON 语法错误、字段集合或类型错误（含重复键） |
| `primary`、`alternative` | 首选或备选不合法 |
| `evidence`、`counter`、`history` | 证据、反证或历史引用不符合当前候选约束 |

### 纠正结果

常规排序和发现复核仅在首次拒绝码为 `empty`、`json`、`fields`、`answer_size`、`truncated`、`primary`、`alternative`、`evidence`、`counter` 或 `history` 时考虑纠正。剩余预算允许时最多再请求一次。网络和 HTTP 错误、`envelope`、`tool_call`、`response_size`、`output_limit` 均不重试。

- `ai_repair.first_validation` 保留首次拒绝码，仅当确实发起第二次请求且首次用量可信时，`ai_repair.first_usage` 才会出现。预算不足时仍从 `usage` 读取首次用量。
- `ai_repair.status` 为 `recovered`（第二次通过校验）、`failed`（第二次未成功）、`budget`（无剩余额度）或 `cancelled`（取消）。纠正成功只表示回答通过校验。
- `usage` 对应最后一次实际请求，`ai_budget` 累计整个进程的所有尝试。不要将首次用量再加到累计值上。

## 本地评估优先级

在桌面控制台的最近检查或历史事件详情中，展开接口的「排查证据」。例如 10 次慢请求中业务失败 1 次、结果未知 0 次、成功 9 次，若模型首选业务失败而规则优先核实耗时，「规则对照」会并列显示两个方向，「判断依据」会说明慢请求大多成功。没有 `assessment` 的旧报告仍展示原有建议，不补算规则结论。

`rca.review.assessment` 只评估通过校验的建议，按“先排查能覆盖大多数慢请求的方向”比较。下列规则是可复现的启发式选择，不能用来认定根因或计算真实准确率。评分不影响告警、模型原选项或调用预算。

1. 仅比较候选恰好为延迟和业务失败、所有业务结果已知、至少有 5 次慢请求的窗口。
2. 慢请求中至少 80% 成功，优先排查耗时。慢请求中至少 80% 失败，有至少 5 次更快请求可作对照，且慢请求失败率至少为对照的两倍，优先排查业务失败。
3. 其余情况为 `inconclusive`。可比较时用 `expected` 表示规则建议，`status` 为 `aligned`（一致）或 `disagrees`（有分歧），`basis` 说明依据。分歧值得复查，建议结合请求链路验证。

在仓库根目录离线运行，测试仅用虚构场景。

```sh
go test -count=1 -run '^Test(DiscoveryOverlap|DiscoveryQuality|MonitorValidation|DiscoveryValidation)' ./internal/app
python3 scripts/test_review_quality.py
```

本机已有发现模式的逐行 JSON 报告时，运行 `python3 scripts/review-quality.py < discovery.jsonl`。脚本每行最多接受 1 MiB，按输入记录计数，不去重。只输出汇总。`agreement = aligned / (aligned + disagrees)`，没有可评估项时为 `null`。旧版有效复核缺少评分时归入证据不足。拒绝、跳过、禁用和预算不足单列。存在纠正记录时，汇总还会列出 `first_pass_selected`（首次通过次数）和 `repair`（按纠正结果分类的次数）。请同时检查分母和覆盖范围。

## English

Enable discovery triage and a business policy for exact per-route `overlap` counts. Slow means duration at or above the effective positive `api_p95_ms`, otherwise `slow_ms`. The original slow-fraction rule is unchanged. Missing joint data is omitted. Unknown outcomes never count as successes. With explicit AI access, latency and business candidates share four additional aggregate facts: the threshold, slow count, slow failures and slow unknowns. No identifiers or raw replies are included.

For a final invalid reply, `ai_validation` identifies the failure without retaining model text. In v0.10.0, ranking and discovery can request one correction if budget remains. Only `empty`, `json`, `fields`, `answer_size`, `truncated`, `primary`, `alternative`, `evidence`, `counter` and `history` qualify. Network and HTTP errors, `envelope`, `tool_call`, `response_size` and `output_limit` never qualify.

Check `ai_repair.first_validation` and optional `ai_repair.first_usage`. The field `ai_repair.status` reports `recovered` (second answer validated), `failed`, `budget` (no slot left) or `cancelled`. When known, `usage` covers the last attempted request. Process totals in `ai_budget` already include all attempts.

Accepted reviews include a local `assessment`. It compares only latency versus business with complete outcomes and at least five slow requests. At least 80% successful slow requests favor latency. At least 80% failed slow requests favor business when their failure rate is at least twice that of five or more faster controls. Otherwise the rule abstains. This measures agreement with a heuristic, not root-cause accuracy.

In the latest check or a past incident, expand a route’s evidence to compare the model’s first choice with the recorded local priority and its basis. The dashboard keeps the original advice when older reports lack an assessment.

Run `python3 scripts/review-quality.py < discovery.jsonl` offline on one discovery report per line. The script counts all records without deduplication. Only aligned and disagreeing assessments enter the agreement denominator. Empty denominators yield `null`. Older accepted reviews count as inconclusive. Rejections, skips, disabled runs and budget exhaustion are tracked separately. If any record has `ai_repair`, the summary adds `first_pass_selected` and counts by `repair` status. First usage is separated only when a second attempt actually ran.
