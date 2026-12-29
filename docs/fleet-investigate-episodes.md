# 按故障指纹追踪事件 / Incidents by fingerprint

[English](#english) · [告警趋势](fleet-trends.md) · [群限流](fleet-notify.md)

将下列虚构数据保存为 `episodes.json`，从仓库根目录运行 `go run ./cmd/opsagent fleet investigate --file episodes.json`。窗口时间为结束时间。该例累计 44 行错误，第三窗触发升级，连续三窗零错误后恢复。

```json
{
  "schema": 1,
  "minutes": 5,
  "series": [
    {
      "service": "orders",
      "source": "edge",
      "fingerprint": "pattern-01",
      "windows": [
        {"end":"2026-01-01T00:05:00Z","lines":200,"labeled":200,"errors":6,"failed":1},
        {"end":"2026-01-01T00:10:00Z","lines":200,"labeled":200,"errors":8,"failed":2},
        {"end":"2026-01-01T00:15:00Z","lines":200,"labeled":200,"errors":30,"failed":4},
        {"end":"2026-01-01T00:20:00Z","lines":200,"labeled":200,"errors":0},
        {"end":"2026-01-01T00:25:00Z","lines":200,"labeled":200,"errors":0},
        {"end":"2026-01-01T00:30:00Z","lines":200,"labeled":200,"errors":0}
      ]
    }
  ]
}
```

- 按服务、来源、稳定的匿名错误模式别名分别追踪。由适配器在本地归类，同一模式跨窗保持相同别名。禁止使用原始日志、请求标识或客户信息。`lines` 和 `labeled` 分别为该来源的总行数与已标注行数。`errors` 只统计该模式。可选的 `failed` 仅统计这些错误行中经业务结果确认、窗内去重的失败请求数，最大为 `errors`。未知时省略，已核实为零时填 0。不同窗、不同指纹的失败数可能重叠。
- 每个指纹按整分钟结束时间排序，同窗相同计数去重，冲突或区间错位拒绝。首次见错即开始追踪。`eligible` 沿用至少 20 行错误、突增或持续高位的提醒条件。符合条件也要经过通知去重和限流。
- `escalated` 要求事件已存在，当前窗和以前两窗相邻、各至少 20 行且级别齐全。前窗有错误，当前日志量大于前两窗各自的 20%，错误数较前窗增加至少 5 行，错误占比至少达到前窗及前两窗合计占比的两倍。当前明确零失败时不升级。前窗提供 `failed` 时，当前也须提供且数值更高。只有错误计数时，升级表示日志异常加剧，仍需核查业务影响。
- `gap` 标记缺窗，前后不连续时重新累计恢复证据。连续三个完整零错误窗，且每窗日志量大于相邻前窗与本事件错误窗峰值各自的 20%，才判信号恢复。恢复后连续观测中再次见错会开启复发事件。不能用一次信号恢复证明业务已修复。

## English

Save the fictional JSON above as `episodes.json` and run `go run ./cmd/opsagent fleet investigate --file episodes.json` from the repository root. Expect 44 error lines, an escalation in the third window and recovery in the sixth.

The adapter supplies a stable anonymous pattern alias scoped to a service and source. Keep raw logs and identifiers out of the file. Window end times are sorted and normalized to UTC. Identical repeats count once. Conflicting counts or misaligned windows invalidate the input. `lines` and `labeled` describe service volume. `errors` counts lines for this pattern. Optional `failed` counts distinct confirmed failed requests among those lines in this window. Omit it when unknown. Do not sum across overlapping sets.

An episode starts at the first error. Alert eligibility follows the existing spike, sustained or 20-line threshold. Escalation requires three adjacent fully labeled windows of at least 20 lines each, a nonzero previous error count, current volume above 20% of both prior volumes, at least five additional errors and double both the previous and pooled two-window error shares. Known zero failures block escalation. If the previous window counted failures, require a larger measured count. Without outcomes, this is evidence of worsening log activity only.

Gaps reset the recovery streak. Recovery requires three consecutive complete windows with no errors and volume above 20% of both the adjacent previous window and the peak error-window volume for this episode. Fresh errors after an observed recovery start a separate episode. Notification limits still apply.
