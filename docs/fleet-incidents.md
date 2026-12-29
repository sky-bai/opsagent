# 追踪错误行与复用历史经验 / Incident timelines and memory

[English](#english) · [虚构的历史案例](../examples/fleet-verify/memory.json) · [业务假设](fleet-hypotheses.md)

## 查看一段错误信号的变化

`fleet verify` 在本机读取窗口导出，按稳定的服务别名和来源分别整理时间线。将同一环境的导出放在同一目录，保持采样周期不变。临时别名会变化时，请先在本地按各窗口的映射把它们还原为稳定别名。输入顺序不影响结果。重复导出的同一窗口只算一次，相互冲突的计数会中止核查。

例如，连续五个五分钟窗口都完整标注且各有 100 行，错误行数依次为 2、4、0、0、1。时间线会记录首次发现、持续、恢复、复发。连续两个安静窗口只记一次恢复。把第三、四窗替换成缺窗后，最后一次出现记为观测恢复后再次见错，无法确定中途是否恢复。

| 状态 | 解释 |
|---|---|
| `opened` | 该服务与来源第一次观测到错误行 |
| `sustained` | 相邻窗口持续有错误行 |
| `interrupted` | 观测不连续，或无法根据零错误判定恢复 |
| `resumed` | 观测中断后再次见到错误，未证实中间恢复 |
| `recovered` | 在完整、可比的窗口中不再见到错误行 |
| `recurred` | 在已观测到恢复且没有间断后再次见错 |

只输出曾经出现过错误的组合。时间戳取 UTC 窗口起点，隐式缺口按上一窗结束时间记。相同状态连续出现时只列第一次切换。`error_windows` 统计实际见错的窗口数。即使级别标注不完整，观测到的正数也会计入。错误行可能由不同请求或不同原因产生，没有错误行也无法证明业务正常。

判定恢复时要求当前窗零错误、与前窗相邻、周期相同，两窗均至少 20 行且全部标记级别。当前日志量需要落在前窗的 80% 至 120% 之间。若最近的错误窗也符合完整性要求，同样要和它比较，防止流量持续低迷造成误判。观测缺失后，通常要补齐两个连续且可比的完整安静窗口。缺口不会使同一段异常重复累计恢复次数。

## 召回经过人工确认的历史解决办法

在 `fleet verify` 命令中同时传入 `--memory examples/fleet-verify/memory.json --environment lab`。不提供这两项时关闭历史匹配。直接复制[示例文件](../examples/fleet-verify/memory.json)即可演练。它描述的是 `lab` 环境中 `orders` 服务的 `app` 来源。历史原因是重复打印，过去通过日志去重解决。当本次信号为 `error_lines`，可以核对错误行与独立请求数，确认本次是否也存在重复打印。

- 此处读取独立的本地案例快照。已有 `casebook` 案例缺少来源和解决办法，不能直接当作该文件。操作人员负责审阅、脱敏并标注确认状态。程序只读，不会更改状态或自动写入模型猜测。
- JSON 使用 `schema=1` 和 `cases` 数组。文件上限 64 KiB、最多 128 条。编号为 `KB-` 加 4 至 10 位数字，同一快照内唯一。`revision` 范围为 1 至 999999。环境、服务、来源均使用不超过 63 字符的别名。
- 只匹配 `confirmed` 条目。`draft` 和 `revoked` 会被排除。环境、服务、来源、信号必须全部精确匹配，核查时刻必须落在 `[reviewed_at, valid_until)`。时间使用 RFC 3339。按最近审核优先，同一时间按编号升序，最多返回三条。
- 下表定义允许的原因和解决办法。每条结果包含历史编号、修订号、过去的原因、对应的解决办法以及只读核查方向。它不改变当前根因，也不会执行历史操作。

| 信号 / Signal | 历史原因 / Past cause | 历史解决办法 / Resolution |
|---|---|---|
| `error_lines`, `burst` | `repeated_logging` | `deduplicate_logging` |
| `error_lines`, `burst` | `workload_change` | `rebalance_load` |
| `invalid_input` | `contract_mismatch` | `align_contract` |
| `invalid_input` | `batch_input` | `correct_batch` |
| `timeout` | `deadline_budget` | `align_deadlines` |
| `timeout` | `downstream_latency` | `optimize_downstream` |
| `rejected` | `policy_rejection` | `correct_policy` |
| `job_anomaly` | `schedule_gap` | `restore_schedule` |
| `job_anomaly` | `execution_failure` | `repair_job` |
| `retry_storm` | `retry_amplification` | `limit_retries` |

## English

`fleet verify` groups a single environment's observations by stable service and source aliases. Resolve per-window aliases locally before use. Keep a fixed window size. Conflicting overlaps fail validation and identical observations count once. Only series with observed errors produce timelines. Timestamps identify window starts in UTC. An implicit interruption begins at the previous window's end.

For five consecutive fully labeled windows of 100 lines each with 2, 4, 0, 0 and 1 error lines, the timeline is `opened → sustained → recovered → recurred`. Replacing both quiet windows with missing data changes the sequence to `opened → sustained → interrupted → resumed`. A gap leaves the intervening outcome unknown. Consecutive identical states produce a single transition. Positive observations count toward `error_windows` even with partial labeling.

Recovery requires a quiet observation adjacent to a comparable window. Both must be fully labeled and have at least 20 lines. Current volume must be within 80–120% of prior volume and of the latest error window when that window meets the completeness criteria. A gap ordinarily requires two comparable quiet windows before confirming recovery. Reconfirming quiet after missing data without any additional errors does not increment the recovery count. Recovery describes the observed error signal only. Changes in business impact or cause require separate checks.

Add `--memory examples/fleet-verify/memory.json --environment lab` to `fleet verify` to enable read-only recall. Omit both flags to disable it. Use a separate, manually reviewed [snapshot](../examples/fleet-verify/memory.json) containing a schema 1 `cases` array. Older casebooks lack the required source and resolution fields. Each snapshot is limited to 64 KiB and 128 cases. IDs use `KB-` followed by 4–10 digits and must be unique. Revisions range from 1 to 999999. Scope aliases have a 63-character limit.

Only `confirmed` records matching environment, service, source and signal exactly within the RFC 3339 interval `[reviewed_at, valid_until)` can match. Exclude `draft` and `revoked` cases. Return up to three matches ordered by latest review time, then ascending ID. The table above lists all supported combinations. The sample suggests comparing error lines with distinct requests to investigate repeated logging. A match references a prior resolution. It cannot establish the current cause, execute a remedy or write a new case.
