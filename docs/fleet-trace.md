# 失败请求的跨服务追踪 / Cross-service tracing for failed requests

[English](#english) · [请求样本](fleet-repair.md) · [时间精度](fleet-precision.md)

将下面的合成样例保存为 `traces.json`，配合仓库的[窗口](../examples/fleet/windows.json)和[请求](../examples/fleet/requests.json)运行。`--traces` 依赖 `--requests`，不主动采集调用记录。

```json
{
  "schema": 1,
  "start": "2026-01-01T00:10:00Z",
  "end": "2026-01-01T00:15:00Z",
  "spans": [
    {"service":"orders","id":"r1","trace":"t1","span":"s1","start_ms":10,"end_ms":690,"signal":"error"},
    {"service":"payments","id":"r1","trace":"t1","span":"s2","parent":"s1","start_ms":50,"end_ms":600,"signal":"error"},
    {"service":"catalog","id":"r7","trace":"t1","span":"s3","parent":"s2","start_ms":70,"end_ms":200,"signal":"ok"}
  ]
}
```

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --requests examples/fleet/requests.json --traces traces.json
```

| `service` | `status` | `related_services` | `spans` | `errors` |
| --- | --- | --- | ---: | ---: |
| orders | linked | catalog, payments | 3 | 2 |
| payments | linked | catalog | 2 | 1 |

`orders` 和 `payments` 的请求虽然都叫 `r1`，但只有同一 `trace` 中明确的 `parent` 才能把它们关联起来。每个去重失败请求生成一行，计入入口及其下游，不计上游和兄弟分支。多行可能覆盖同一调用，不能相加或据此证明故障传播。

## 没有父调用时

若其他服务仅记录了同一个请求编号，可在顶层附加可选的 `sightings`。以下文件可替代上面的样例。

```json
{
  "schema": 1,
  "start": "2026-01-01T00:10:00Z",
  "end": "2026-01-01T00:15:00Z",
  "spans": [],
  "sightings": [{"service":"orders","id":"r1","peer":"payments"}]
}
```

每个 `service` 与 `id` 组合必须对应已核验的失败请求，`peer` 必须是窗口中的另一服务。最多 2048 条，按失败请求去重并排序。示例中只有 `orders` 会得到 `observed_peers: ["payments"]`，不自动生成反向观测。两行均保持 `missing_entry`，`related_services` 为空。即使同时提供调用记录，同编号观测也不会增加调用数或改变追踪状态。

## 文件与缺口

- 单个普通文件最大 256 KiB，`spans` 必填，允许空数组，最多 2048 行。时间范围与末窗一致，偏移量按毫秒计。`service` 必须是窗口中的服务。`id`、`trace`、`span`、`parent` 仅使用本次导出的临时别名，首字符为英文字母或数字，其后可用字母、数字、下划线、点或连字符，总长 1–63。根调用省略 `parent`。不要填原始标识、日志或凭据。输出仅含服务别名、状态和计数。
- `signal` 可为 `ok`、`error`、`unknown`。失败入口由请求样本判定。服务与请求别名同时匹配，才会寻找唯一最外层入口。`missing_entry` 表示无匹配，`ambiguous_entry` 表示多条追踪、多个根或多个候选入口。`local_only` 仅观察到本服务，`linked` 观察到跨服务调用。
- `incomplete` 表示有缺口。每条追踪按 `span` 去重，完全重复计入 `duplicates`，冲突则拒绝文件。缺父调用或循环时整条追踪暂停关联，`missing_parents` 和 `cycles` 按追踪统计。`unknown` 计入已接纳但信号未知的调用。
- 子调用必须完全落在父调用内，入口还须落在失败请求内。只接受可核对的同步调用。零时长或受可选 [`precision_ms`](fleet-precision.md) 限制的区间计入 `precision_limited`，其他越界计入 `time_mismatch`。任一不符就停止该分支，保留其他有效分支。异步消费、采样缺失和时钟偏移需要另行核对。

## English

Save the synthetic JSON above as `traces.json` and run the command with both `--requests` and `--traces`. The command reads a local export. Each distinct failed request produces a row for its entry and observed descendants. Ancestors and siblings are excluded. Rows can overlap. A link does not establish fault propagation.

- Use a regular file up to 256 KiB with the same final window, millisecond offsets and 0–2048 spans. Use a known service and temporary aliases for `id`, `trace`, `span` and optional `parent` matching `[A-Za-z0-9][A-Za-z0-9_.-]{0,62}`. Omit `parent` at the root. No request or trace identifiers are reported.
- Only the service and request alias together select an entry. Only explicit parent links within one trace connect spans. The two `r1` aliases above cannot link services on their own. Missing matches yield `missing_entry`. Multiple traces, roots or outermost matches yield `ambiguous_entry`. A verified subtree is `local_only` or `linked` depending on whether another service appears.
- Identical spans count once plus `duplicates`. Conflicting definitions of the same trace/span pair invalidate the export. Missing parents and cycles block the entire trace. Each signal is `ok`, `error` or `unknown`. Unknown signals and observation gaps produce `incomplete`.
- Only synchronous containment is checked. The entry must fit the failed request and each child must fit its parent. Zero durations and uncertain boundaries count as `precision_limited` using the [timestamp rules](fleet-precision.md). Other violations count as `time_mismatch`. Each rejected edge stops that branch. Review asynchronous work, sampling and clock skew separately.

The second example shows a file with no parent links. Optional top-level `sightings` accepts up to 2048 rows. Each `service` and `id` pair must refer to a verified failed request, and `peer` must be a different known service. Only `orders` receives `observed_peers: ["payments"]`. Peers are deduplicated and sorted per request. No reverse observation is inferred. Both rows stay `missing_entry` with empty `related_services`. Sightings never add spans, promote a status to `linked` or change explicit relationships.
