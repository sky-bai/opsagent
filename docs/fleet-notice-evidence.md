# 通知前核查零星取消 / Checking isolated cancellations before alerting

[English](#english) · [钉钉告警](fleet-notify.md) · [趋势判据](fleet-trends.md) · [虚构窗口](../examples/fleet/notice-windows.json) · [配套证据](../examples/fleet/notice-evidence.json)

## 离线对照

从源码根目录运行两次，比较同一组虚构窗口。预览不发送消息，也不需要机器人或模型凭据。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/notice-windows.json --notify preview

go run ./cmd/opsagent fleet --file examples/fleet/notice-windows.json --notify preview \
  --notice-evidence examples/fleet/notice-evidence.json
```

第一次，错误行从 1 增至 7，触发 `spike`（突增），预览中 `notification.opened` 为 1。第二次，7 行都是请求上下文取消，涉及 5 个不同跟踪编号。每个编号都唯一关联到一条耗时低于 500 毫秒的 HTTP 2xx 访问记录，且有明确成功的业务码。结合下表中的其他条件，`notification.opened` 为 0，`notification.suppressed` 为 1。原始错误行数仍为 7。

## 同一窗口有多个服务时

用[双服务窗口](../examples/fleet/notice-batch-windows.json)和[批量证据](../examples/fleet/notice-batch.json)做一次离线预览。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/notice-batch-windows.json --notify preview \
  --notice-evidence examples/fleet/notice-batch.json
```

两个服务各有 7 行取消，分别涉及 5 个跟踪编号。`api` 有完整的业务成功证据，核查结果为 `isolated_cancellations`。`worker` 缺少任务执行结果，核查结果为 `partial`，仍会提醒。预览里 `notification.suppressed` 和 `notification.opened` 各为 1。

- 单个 `schema: 1` 对象沿用 `notification.check`。批量输入为 JSON 数组，可混合三种格式，含 1–256 项，每项最多 4 KiB，整个文件最多 1 MiB。
- `notification.checks` 按报告中的服务顺序列出有效且与末窗匹配的核查结果。样例刻意把 `worker` 放在输入数组首位。服务名重复会使该服务的全部证据失效，其他服务仍可独立核查。
- `schema: 2` 仅用于补充错误分类，始终保留原告警判定。必填字段为 `schema`、`service`、`source`、`end`、`minutes`、`lines`、`errors`、`canceled`（取消行数）、`critical`（严重错误行数）、`timeouts`（超时行数）、`traced`（带有效跟踪编号的错误行数）和 `traces`（其中不同编号的个数）。只提供计数，禁止包含实际编号和日志原文。

## 关联其他服务的业务结果

用[虚构关联证据](../examples/fleet/notice-results.json)查看 `worker` 报错时，网关 `api` 返回了什么。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/notice-batch-windows.json --notify preview \
  --notice-evidence examples/fleet/notice-results.json
```

在 `notification.checks` 中找到 `worker`。它的 `reason` 为 `correlated`。7 行错误中 1 行缺少跟踪编号，另 6 行按编号去重为 5 组。`results` 中成功、失败、缺少候选、多个候选、时间不符各 1 组。最后一组的错误发生在网关返回后 200 微秒，不能算作成功。网关结果只描述网关这一侧，不能据此判断任务是否完成或谁导致了故障。`worker` 仍会告警。

在数组中把 `schema` 设为 3，保留格式 2 的其他字段，再提供以下信息。

- `result_service`、`result_source` 必须与末窗有数据的结果提供方匹配。`scope` 标明结果来自网关、远程调用、设备或任务，取值为 `gateway`、`rpc`、`device` 或 `job`。
- 适配器在内存中按跟踪编号分组。只导出匿名 `groups`，每个编号一组，共 1–32 组，组数等于 `traces`。每组的 `lines` 为正整数，合计等于 `traced`。`candidates` 为候选结果数，范围 0–1,000,000。零个记入 `missing`，多个记入 `ambiguous`。
- 仅当 `candidates` 为 1 时，必须补齐四个字段。`before_us` 为首条错误时间减区间起点，`after_us` 为区间终点减末条错误时间，单位均为微秒。任一为负，记入 `time_mismatch`。区间覆盖全部错误时，按 `transport` 区分传输成功（`ok`）、失败（`failed`，单列为 `transport_failed`）和未知（`unknown`）。仅传输成功时使用 `outcome`，取值为 `success`、`failure`、`cancelled` 或 `unknown`。缺少可信业务结果时填 `unknown`。
- `results` 中各结果计数按组统计，`untraced_lines` 单独按行统计。格式 3 仅用于解释告警，不会静音。

Go 适配器可调用 [`correlation.GroupResults`](../pkg/correlation/results.go)。每次只传入同一窗口、一个错误来源和一种结果来源，事先确认两边使用相同的编号体系。它返回匿名分组和缺编号的行数。开始时间包含在窗口内，结束时间排除。只处理完整查询，查询失败或截断时退回格式 2。对同一服务的多个结果来源分别预览，禁止把多个来源的数量相加。32 组和每项 4 KiB 两项限制同时生效。

## 哪些证据能改变决定

只有以下条件同时满足，才跳过本次新告警。已经发出的告警沿用[原恢复规则](fleet-notify.md)，不能靠静音关闭。

| 核查项 | 受信任的适配器需要提供什么 |
| --- | --- |
| 窗口 | `schema` 为 1。`service`、`source`、`minutes`、末窗结束时间 `end`、`lines` 和 `errors` 与窗口文件一致。示例末窗为 UTC 00:10 至 00:15。 |
| 频率 | 只考虑突增。前两个窗口完整且各少于 5 行错误，末窗 5–9 行错误。错误行占比不超过每百万行 30 行，也不超过历史占比的 4 倍。 |
| 异常类型 | 所有错误均为普通错误级别的 `context canceled`，`canceled` 等于 `errors`，`critical` 为 0。 |
| 关联结果 | 按跟踪编号去重后有 1–5 个编号。`traces`、唯一匹配数 `matched` 和其中的 `http_2xx` 相等。关联记录中耗时达到 500 毫秒的数量 `slow` 为 0。 |
| 业务返回 | `business_ok` 是明确返回成功的关联记录数，必须与 `matched` 一致。`business_nonzero` 是非零业务码数，必须为 0。只适用于已确认 0 代表成功的协议。未知、缺失或不明确的业务码保留提醒。 |
| 全窗 HTTP 指标 | `requests` 至少 10,000，`http_5xx` 为 0，`p95_ms` 低于 500 且不超过 `baseline_p95_ms` 的 2 倍。 |
| 历史基线 | 从末窗之前 6–12 个完整同口径窗口取得 `baseline_windows`、`baseline_errors`、`baseline_lines` 和 `baseline_p95_ms`。不要把末窗计入基线。 |

样例的历史错误占比为 24 ÷ 3,600,000，约每百万行 6.67 行。末窗为 7 ÷ 300,000，约每百万行 23.33 行，是历史的 3.5 倍。统计分母为日志行数。错误行数不能用来推算失败请求数。

只提交汇总值。适配器必须核对跟踪编号完整性、唯一匹配和基线覆盖，不能把未知量填成零。缺失、错窗、过期或相互矛盾的证据不能让告警静音。HTTP 2xx 不能证明业务成功，`context canceled` 也不能证明谁取消了请求。

## English

Run the first two commands against the synthetic single-service windows. The first preview opens one alert because the error count rose from one to seven. The second uses a separate evidence file. It reports `notification.opened = 0` and `notification.suppressed = 1` while retaining all seven error lines. Preview needs no credentials and sends no messages.

Only a new spike qualifies. The two preceding windows must be complete with fewer than five error lines each. The latest window must have 5–9 error lines, at most 30 per million log lines and at most four times the historical share. Use 6–12 complete preceding windows for the baseline. In the example, 7 out of 300,000 is 3.5 times the historical 24 out of 3,600,000.

All errors must be ordinary `context canceled` events with no critical signal. Each of the 1–5 distinct trace IDs must match exactly one HTTP 2xx access record under 500 ms. Each matched response must also carry an explicit success code (`business_ok` equals `matched`, `business_nonzero` is zero). Use only a verified zero-success contract. Unknown codes keep the alert. Across the full window, require at least 10,000 requests, no HTTP 5xx, and P95 below 500 ms and at most twice baseline P95.

A trusted adapter must verify coverage and one-to-one matches before exporting aggregates. Bind schema 1 evidence to the same service, source, window end, duration and counts. Never substitute zero for unknown data. Missing, stale or contradictory evidence leaves the original decision in place. Suppression cannot close an active incident. HTTP 2xx alone cannot establish business success or identify who canceled the request.

### Multiple services

Run the `notice-batch-windows.json` command above to preview two services with seven cancellations and five distinct traces each. Only `api` has complete evidence of success. It qualifies for `isolated_cancellations`. The `worker` result is `partial` because job outcomes are unknown. Expect one suppressed alert and one new alert.

A single schema 1 object still uses `notification.check`. For a batch, supply a JSON array of 1–256 objects, up to 4 KiB each and 1 MiB in total. A batch can mix all three schemas. `notification.checks` lists valid matches in report order, independent of input order. Duplicate service names invalidate all evidence for that service only.

Schema 2 provides context and can never suppress an alert. All fields in the [worker example](../examples/fleet/notice-batch.json) are required. Use the same service and window identity, total lines and error count as the report. Include counts of cancellations, critical errors and timeouts. `traced` counts error lines with a valid trace ID and `traces` counts distinct IDs among those lines. Never include the IDs or raw log text.

### Correlating business outcomes

Run the [synthetic results](../examples/fleet/notice-results.json) preview above. Look for `worker` in `notification.checks` with `reason` set to `correlated`. One of seven error lines has no trace ID. The remaining six form five groups. The gateway has one success, one failure, one missing match, one ambiguous match and one time mismatch. In the last group the final error occurred 200 microseconds after the response. Gateway observations cannot establish job completion or causality. Schema 3 never suppresses an alert.

Set `schema` to 3 in a batch entry and keep all other schema 2 fields. Bind `result_service` and `result_source` to a provider with data in the same final window. Set `scope` to `gateway`, `rpc`, `device` or `job`. Group by trace ID in memory and export only anonymous `groups`. Supply one group per distinct trace (1–32). Positive `lines` counts must sum to `traced`. Each group requires `candidates` (0–1,000,000). Zero means `missing`, more than one means `ambiguous`.

Exactly one candidate requires four additional fields. Omit them otherwise. In signed microseconds, `before_us` is the first error time minus the interval start and `after_us` is the interval end minus the last error time. Either negative value yields `time_mismatch`. For a covering interval, `transport` can be `ok`, `failed` (counted as `transport_failed`) or `unknown`. Only `ok` allows interpreting `outcome` as `success`, `failure`, `cancelled` or `unknown`. Use `unknown` when evidence is insufficient. Counts in `results` are per group except for `untraced_lines`.

Go adapters can call [`correlation.GroupResults`](../pkg/correlation/results.go) with one verified trace namespace, one error source and one terminal stream per half-open window. The helper returns anonymous groups and the number of untraced lines. Both the 32-group limit and the 4 KiB item limit apply. On an incomplete query, use schema 2. Preview alternative scopes separately and never sum their results for the same service.
