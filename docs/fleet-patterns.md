# 业务错误与任务信号 / Business errors and job signals

[English](#english) · [信号样例](../examples/fleet/signals.json) · [窗口样例](../examples/fleet/windows.json)

从源码根目录离线运行。包含该功能的原生压缩包解压后，可将 `go run ./cmd/opsagent` 替换为 `./opsagent`。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --signals examples/fleet/signals.json --format text
```

去掉 `--format text` 后，JSON 的 `patterns` 按服务、窗口和固定类别次序列出正数信号。没有命中时该字段可以省略。分类在本地完成，无需模型。

## 如何生成输入

`--signals` 读取普通 JSON 文件，上限 256 KiB。要求 `schema` 为 1，带时区的 `start`、`end` 与主文件**整段**起止时间一致。`rows` 为必填数组，允许为空。每个服务每窗最多一行。下例只提供第三窗的支付服务。

```json
{
  "schema": 1,
  "start": "2026-01-01T00:00:00Z",
  "end": "2026-01-01T00:15:00Z",
  "rows": [
    {"service":"payments","window":3,"errors":8,"invalid_input":0,"timeout":7,"rejected":0,"retries":6,"retry_operations":2}
  ]
}
```

- `service` 为主文件已有的服务别名，`window` 从 1 开始。主文件中对应窗口为 `null` 时不能填入信号。未提供行表示没有该窗的分类数据，不能据此判断恢复。
- 每行必须给出 `errors`。可使用 `status_groups` 自动识别状态码，或提供以下互斥分类。两种格式不能混用。每组只能选择 HTTP 或 gRPC 之一，`count` 是正整数。同一协议的同一状态码只列一组。组的总数不得超过本窗错误行数，不能把成功日志或不同口径的请求计数混入。
- 例如 `"status_groups":[{"http_status":422,"count":2},{"grpc_code":4,"count":1}]` 表示两行参数类错误和一行超时。HTTP 400/422、gRPC 3 归入参数信号，HTTP 408/504、gRPC 4 归入超时，HTTP 401/403/429、gRPC 7/8/16 归入拒绝或配额信号。仅接受 HTTP 400–599 与 gRPC 1–16，其他合法错误码及未覆盖行保留未分类。状态码只提示排查方向。
- 手动分类时还需提供 `invalid_input`、`timeout`、`rejected`。所有计数为 0 至 1,000,000,000 的整数，拒绝负数、未知字段、重复键与 `null`。`errors` 必须等于主文件同一窗口的错误行数。
- 先在数据源按审核后的业务标志或错误码分类。建议按参数校验、超时、业务拒绝的顺序分配，每条错误行只入一类。若只能获得相互重叠的关键词汇总，请先在数据源消除重叠或省略这一行。程序会拒绝三个分类之和超过错误总数的输入，无法从总数恢复逐条交集。余量归为 `unclassified`。
- 任务、重试分别按下表成组提供。没有独立证据时省略整组。不要提供原文、请求编号、操作标识或任务名称。

## 如何判断

| 信号 | 所需证据与触发条件 | 输出的 count |
|---|---|---|
| `invalid_input`、`timeout`、`rejected`、`unclassified` | 该分类有错误。业务拒绝可能符合预期，需核对策略。 | 分类后的错误行数 |
| `job_anomaly` | 对调度器中已过启动宽限期的同批次计划，按计划实例去重。`jobs_expected` 为到期数，`jobs_started` 为其中已启动数，`jobs_failed` 为已启动且最终失败数。三者依次不增。未启动或最终失败时触发。 | 到期数减已启动数，再加最终失败数 |
| `retry_storm` | `retries` 为剔除首次尝试、去除重复采集后的实际重试次数。`retry_operations` 为至少重试一次的不同操作数，不能超过重试次数，两者同时为零或同时为正。重试至少 6 次，且每个重试操作平均至少 3 次。 | 实际重试次数 |
| `burst` | 当前行对应窗口及前一窗均完整标级，前窗至少 20 行，当前日志量未下降 80% 或以上。当前错误至少 20 行，错误行数和占比分别达到前窗的 3 倍和 2 倍，允许前窗零错误。 | 当前错误行数 |

样例中 `payments` 第三窗有 7 行超时、1 行未分类。即使前一窗缺失，独立的重试记录仍显示 2 个操作重试 6 次。不能据此把 6 次重试都归因于超时。`shipping` 第二窗 4 个到期任务中 3 个已启动，其中 1 个最终失败，因此有 2 个异常任务。

各信号可能描述同一批活动，只有四个互斥错误类别可以按错误行相加。集中打印无法证明存在重试或调度异常。阈值是排查提示，需对照服务自身的重试预算、调度规则和去重后的请求结果。

## English

The `status_groups` alternative accepts disjoint groups with a positive `count` and either `http_status` (400–599) or `grpc_code` (1–16). Use a given code once. HTTP 400/422 and gRPC 3 indicate input issues, HTTP 408/504 and gRPC 4 indicate timeouts, HTTP 401/403/429 and gRPC 7/8/16 suggest rejection or quotas. Other errors stay unclassified. Omit the three manual class counts in this mode.

Run the offline example above. Omit `--format text` for the JSON `patterns` array. Only positive findings are reported. Use a regular JSON file up to 256 KiB with schema 1 and the **full** fleet interval. The required `rows` array can be empty. Each pair of service alias and one-based window index must be unique and refer to an observed window. Missing rows convey no classification. Counts are integers from 0 through 1,000,000,000.

Match `errors` to the observed error lines. When using manual counts, assign each line to at most one of the three required counters `invalid_input`, `timeout`, `rejected`, in that order. The remainder becomes `unclassified`. Resolve overlaps at the source. The sum check alone cannot detect every overlap. Omit each optional counter group unless independently measured. Do not include logs or identifiers.

- For due scheduler instances past their grace period, count each scheduled slot once. Supply `jobs_expected`, `jobs_started` and `jobs_failed` in non-increasing order. A `job_anomaly` counts missed starts plus terminal failures. The shipping fixture has one of each.
- Supply deduplicated `retries` excluding original attempts and distinct `retry_operations` that retried. Both must be zero or both positive. Operations cannot exceed retries. At least six retries and an average of at least three per retried operation flag a possible `retry_storm`. The payments example has six retries across two operations.
- A `burst` requires two adjacent fully labeled windows, at least 20 lines previously, a volume drop below 80% and at least 20 current errors. Error lines must reach three times the previous count and error share must reach twice the previous share. A previous zero is allowed. Log volume alone cannot establish retries or a scheduler failure.

Use these heuristics to select follow-up checks. Keep error lines, affected job instances and retry attempts separate. No signal establishes the root cause.
