# 时间精度与请求关联 / Timestamp precision in request checks

[请求核对与修复建议 / Request checks and repair suggestions](fleet-repair.md)

在末窗请求文件中，`requests[]` 和 `events[]` 可各自声明整数 `precision_ms`（0–1000）。填来源实际时间分辨率，例如秒级填 1000。未提供或 0 表示未声明，1 表示毫秒级，这三种情况都不额外扩大该来源的误差。时间仍是相对末窗 UTC 起点的毫秒数。

Each request and event may independently specify `precision_ms`, an integer from 0 to 1000. Use the source resolution, e.g. 1000 for whole seconds. Missing or zero means unspecified. Neither an unspecified source nor a 1 ms source adds a margin. All offsets remain milliseconds from the final UTC window start.

## 示例 / Example

以下合成样例配合 [示例窗口 / sample windows](../examples/fleet/windows.json) 使用。

```json
{
  "schema": 1,
  "start": "2026-01-01T00:10:00Z",
  "end": "2026-01-01T00:15:00Z",
  "requests": [
    {"service":"orders","id":"r1","start_ms":100,"end_ms":500,"precision_ms":10,"outcome":"failed"}
  ],
  "events": [
    {"service":"orders","id":"r1","start_ms":495,"end_ms":495,"precision_ms":1,"kind":"redis","signal":"error"},
    {"service":"orders","id":"r1","start_ms":500,"end_ms":500,"precision_ms":1,"kind":"redis","signal":"error"}
  ]
}
```

`orders/redis` 的误差余量为 9 ms。495 落在原区间内但距结束仅 5 ms，500 正好是排除的结束点。两条都受精度限制，不能据此提出 Redis 修复候选。

For `orders/redis` the margin is 9 ms. The point at 495 is inside but close to the end. The point at 500 is exactly at the excluded end. Neither supports a Redis repair candidate.

| 计数 / Counter | 值 / Value |
| --- | ---: |
| `in_request` | 1 |
| `time_mismatch` | 1 |
| `at_request_end` | 1 |
| `precision_limited` | 2 |
| `precision_limited_inside` | 1 |
| `errors`, `failed_matched` | 0 |

## 判定 / Interpretation

- 仅对服务和匿名请求标识相同的去重事件计算。重复记录的精度声明冲突时拒绝文件。每侧误差按 `max(precision_ms - 1, 0)` 估计，两侧相加得余量 `d`。这项检查不校正时钟偏移。
- 请求区间为 `[start, end)`。事件起点须在区间内，事件终点可等于请求终点。将两端各外扩 `d` 后能容纳、各内缩 `d` 后不能容纳的事件计入 `precision_limited`。外扩只用于识别不确定性。
- `precision_limited_inside` 是其中落在原区间内的部分，已包含在 `in_request` 中。其余已包含在 `time_mismatch` 中。请勿将这些计数相加。精度受限的事件不参与失败或成功关联、错误调用及慢调用计数。零值精度计数省略。复核时优先补采同一时钟下的高精度调用区间。

- Only unique events with a matching service and pseudonymous request ID qualify. Conflicting precision declarations on duplicates invalidate the file. Sum `max(precision_ms - 1, 0)` for both sources to obtain margin `d`. This does not correct clock skew.
- An event must start within `[start, end)` and may finish at `end`. An event that fits after expanding both boundaries by `d` but fails after contracting both by `d` counts as `precision_limited`. Expansion identifies uncertainty only.
- `precision_limited_inside` overlaps `in_request`. The remaining limited events overlap `time_mismatch`. Do not add these counts. Limited events cannot contribute to failure or success matches, error calls or slow calls. Zero precision counters are omitted. Collect finer timestamps on a shared clock for follow-up.
