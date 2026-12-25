# Request correlation · 请求关联

Reconstruct one synchronous request from a small, sanitized export of completed spans. This standalone Go example reads stdin and emits a JSON tree flattened in parent-first order. It complements [access log replay](../accesslog). Aggregates alone cannot recover request identity. This command calls [correlation.Replay](../../../pkg/correlation/replay.go) from the repository root module. The shared package uses only the Go standard library.

## Replay · 运行

From the repository root with Go 1.22 or later, select one fictional trace at a time.

```sh
cd examples/sdk-client/correlation
GOWORK=off go run . -trace aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa < testdata/retry.jsonl
GOWORK=off go run . -trace cccccccccccccccccccccccccccccccc < testdata/parallel.jsonl
GOWORK=off go test -v .
```

**Retry.** The [first export](testdata/retry.jsonl) contains six out-of-order rows. Another trace reuses the request ID and some span IDs. Selecting the trace beginning with `a` leaves four rows including one duplicate. Expect one gateway response (200, 1100 ms) and two orders attempts (503 in 800 ms, 200 in 200 ms). The direct children cover 1000 ms. Gaps of 20, 60 and 20 ms need further evidence. Trace `bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb` selects the unrelated 502 response.

**Parallel calls.** In the [second export](testdata/parallel.jsonl), the gateway spans 5000 ms and the orders attempt spans 4900 ms. Its four direct dependencies add up to 8000 ms of individual durations but cover 4700 ms on the shared timeline. Orders has 200 ms outside its recorded direct children. The gateway has a separate 100 ms outside orders.

## Input contract · 输入约定

Use one JSON object per completed span, up to 512 rows, each shorter than 4 KiB. The caller must scope and sanitize the export before use. Use synthetic identifiers in command arguments and shared examples. No raw URLs, request bodies, SQL or credentials. End the stream at EOF.

| Fields | Required meaning |
| --- | --- |
| `trace_id`, `span_id` | Lowercase hexadecimal IDs, 32 and 16 digits respectively, never all zero. Select by trace before indexing spans. |
| `request_id` | One propagated request key per selected tree, 1–64 letters (ASCII), digits, underscores or hyphens. Reuse across traces is allowed. |
| `parent_span_id` | Empty string for the only gateway root, otherwise the direct parent's span ID. |
| `start_ms`, `end_ms` | Integer offsets from gateway start on a common timeline, with `0 ≤ start < end ≤ 86400000`. All intervals are half-open. |
| `service: gateway` | Starts at zero. Include HTTP `status` and `attempts`, the expected count of sequential orders attempts for one operation. |
| `service: orders` | A direct child of the gateway. Include HTTP `status` and explicit one-based `attempt`. |
| `service: mysql, redis, inventory, payment` | A dependency beneath an orders attempt or another dependency. Omit status and attempt fields. |

The [parser](../../../pkg/correlation/replay.go) validates each row, including rows outside the selected trace. The [tree builder](../../../pkg/correlation/correlate.go) deduplicates identical spans and rejects conflicts, missing parents, cycles, mismatched request keys, invalid nesting or missing and overlapping orders attempts. No partial report is emitted on failure. A completely absent dependency without an expected count cannot be detected.

This is a reduced, synchronous projection with explicit attempt metadata, not a full tracing protocol. The ID shapes follow [W3C Trace Context](https://www.w3.org/TR/trace-context/). See [OpenTelemetry traces](https://opentelemetry.io/docs/concepts/signals/traces/) for span relationships. Real exports may need clock alignment, client/server span normalization and separate handling of asynchronous work.

## 结果解读

`number` 与 `parent` 是本报告内的编号，原始标识不会出现在报告中。`attempts_5xx` 统计应用尝试返回 5xx 的次数，网关最终状态单独展示。重试关系依赖导出时已知的操作范围、次数和序号，不能仅凭相近的时间和状态码推断。

[区间算法](../../../pkg/correlation/coverage.go)只合并当前节点的直接子区间，`gaps` 使用相对网关起点的时间。`uncovered_ms` 只表示直接子片段未覆盖的时间。叶子没有已记录的子片段，因此整个区间都未被进一步解释。不要把它直接当成 CPU 时间、网络延迟或故障根因。不要累加父子两层耗时。

[Tests](main_test.go) · [Interval checks](../../../pkg/correlation/coverage_test.go) · [OpsAgent](../../../README.md)
