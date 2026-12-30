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
- 常规复核中，同时存在延迟和业务失败候选且显式启用 `--ai` 时，外发数值增加 `slow_threshold_ms`、`slow_requests`、`slow_failed`、`slow_unknown`。这里模型的 `slow_requests` 对应 `overlap.slow`。只使用固定字段和整数，不发送样本、路径、标识、模型评分或历史回答。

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

本机已有发现模式的逐行 JSON 报告时，运行 `python3 scripts/review-quality.py < discovery.jsonl`。脚本每行最多接受 1 MiB，按输入记录计数，不去重。只输出汇总。`agreement = aligned / (aligned + disagrees)`，没有可评估项时为 `null`。旧版有效复核缺少评分时归入证据不足。拒绝、跳过、禁用和预算不足单列。存在纠正记录时，`repair` 按纠正结果分类计数。请同时检查分母和覆盖范围。

### 多轮核查（v0.10.0 之后的源码功能）

[开启模型核查](monitor-ai.md#model-led-investigation)后，首轮不发送交集。后续请求只提供已核查的范围、阈值、慢请求数、匹配数和未知数等汇总。`--ai-max-checks` 默认 1，最多 3。首查见 `ai_probe.tool` 和 `ai_probe.check`，后续核查按顺序保存在 `ai_probe.additional`。各轮均不发起格式纠正。脚本按 `ai_probe.stop_reason` 汇总到 `probe`。

- `plan_unavailable`、`reassessment_unavailable` 表示规划或复核未完成。结合 `ai_reason` 和 `ai_attempts` 区分预算不足与请求失败。
- `model_stop` 表示模型在规划时停止，`insufficient_overlap` 表示缺少可用交集数据，已知匹配数为零仍可复核。
- `model_abstained` 表示复核后停止，`hypothesis_selected` 表示选出了排查方向。出现 `probe` 或 `repair` 时，`first_pass_selected` 只计常规复核首次通过的记录，扣除模型核查选中和纠正成功的记录。

<a id="cost"></a>

## 复核成本对照（v0.10.0 之后的源码功能）

用同一批窗口、模型、输出上限与预算分别保存关闭和开启案例引用时的发现报告，每组每个窗口一行。保留跳过、失败和未引用的报告。脚本按文件分组，不根据模型是否采纳引用筛选，也不会发起请求。

```sh
python3 scripts/review-quality.py --compare-cost before.jsonl after.jsonl
```

- `requests` 统计当次模型请求尝试，含纠正和多轮核查。`ai_attempts` 反映实际请求数，三项核查加最终复核最多四次请求。若三项核查后预算耗尽，只计三次。`corrections` 为实际纠正次数，`recovered` 为纠正通过次数，`selected` 为通过复核校验的记录数。纠正受预算或取消阻止时，只统计第一次请求。
- `usage` 记录最后一次请求，至少两次时另加 `ai_repair.first_usage` 或 `ai_probe.first_usage`。三次或四次时还要加上 `ai_probe.intermediate_usage` 中的一项或两项用量。中间请求用量未知时对应位置为 `null`，仍计一次请求。核查后的复核不计入 `corrections`。例如首次 10 个词元、纠正 9 个词元，合计 2 次请求、1 次纠正、19 个词元。忽略进程累计的 `ai_budget`。统计结果不含价格，也不代表账单金额。
- `unknown_usage_requests` 为已尝试但无用量的请求数。旧报告的回退记录若同时缺少请求数和用量，单列到 `unknown_attempt_records`。这时已知请求数和词元仅为下限。任一组不完整时 `delta` 为 `null`，原因是 `incomplete_usage`。空组或行数不等时原因为 `unpaired_counts`。
- `delta` 为后组减前组。相同行数不能证明样本配对，需自行核对窗口和复核覆盖率。总量变化可能来自跳过、纠正或回答长短，不能直接推断引用提高了准确率。

## English

Enable discovery triage and a business policy for exact per-route `overlap` counts. Slow means duration at or above the effective positive `api_p95_ms`, otherwise `slow_ms`. The original slow-fraction rule is unchanged. Missing joint data is omitted. Unknown outcomes never count as successes. With standard AI review enabled, latency and business candidates share the threshold, slow count, slow failures and slow unknowns. No identifiers or raw replies are included.

For a final invalid reply, `ai_validation` identifies the failure without retaining model text. In v0.10.0, ranking and discovery can request one correction if budget remains. Only `empty`, `json`, `fields`, `answer_size`, `truncated`, `primary`, `alternative`, `evidence`, `counter` and `history` qualify. Network and HTTP errors, `envelope`, `tool_call`, `response_size` and `output_limit` never qualify.

Check `ai_repair.first_validation` and optional `ai_repair.first_usage`. The field `ai_repair.status` reports `recovered` (second answer validated), `failed`, `budget` (no slot left) or `cancelled`. When known, `usage` covers the last attempted request. Process totals in `ai_budget` already include all attempts.

Accepted reviews include a local `assessment`. It compares only latency versus business with complete outcomes and at least five slow requests. At least 80% successful slow requests favor latency. At least 80% failed slow requests favor business when their failure rate is at least twice that of five or more faster controls. Otherwise the rule abstains. This measures agreement with a heuristic, not root-cause accuracy.

In the latest check or a past incident, expand a route’s evidence to compare the model’s first choice with the recorded local priority and its basis. The dashboard keeps the original advice when older reports lack an assessment.

Run `python3 scripts/review-quality.py < discovery.jsonl` offline on one discovery report per line. The script counts all records without deduplication. Only aligned and disagreeing assessments enter the agreement denominator. Empty denominators yield `null`. Older accepted reviews count as inconclusive. Rejections, skips, disabled runs and budget exhaustion are tracked separately. If any record has `ai_repair`, the summary adds `first_pass_selected` and counts by `repair` status. First usage is separated only when a second attempt actually ran.

### Multiple checks (source builds after v0.10.0)

[Model-led investigation](monitor-ai.md#model-led-investigation) withholds joint counts until the first check. Later requests use aggregate evidence from completed checks. `--ai-max-checks` allows one to three checks and defaults to one. The first check appears in `ai_probe.tool` and `ai_probe.check`, followed by any `ai_probe.additional` steps in order. No phase requests format corrections. The `probe` summary groups records by `ai_probe.stop_reason`. A missing check differs from a measured zero. Read `ai_reason` and `ai_attempts` for incomplete phases. When probes or corrections occur, `first_pass_selected` excludes model-led selections and recovered corrections.

### Offline cost comparison (source builds after v0.10.0)

Run `python3 scripts/review-quality.py --compare-cost before.jsonl after.jsonl` on discovery reports for the same windows, model and limits with case references off and on. Keep all rows including skips. Files define the groups. The script does not match identities or call a model. `ai_attempts` counts per-event requests including model checks and corrections. Three checks plus final reassessment can consume four calls, or three if the budget blocks the last call. Sum `usage` for the last call and, for two or more calls, either `ai_probe.first_usage` or `ai_repair.first_usage`. For three or four calls, also sum the one or two entries in `ai_probe.intermediate_usage`. A `null` slot counts as one call with unknown usage. Reassessment never counts as a correction. Process budget snapshots are ignored. `corrections` counts attempted corrections and `recovered` counts accepted ones. Missing usage or ambiguous older fallback rows make totals lower bounds. The after-minus-before delta is suppressed for incomplete data, empty files or unequal row counts. Equal counts cannot establish pairing. Check selection coverage before interpreting token totals. No currency or accuracy is inferred.
