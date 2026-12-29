# 本地事件归并 · Local event clustering

[English](#english) · [窗口文件](fleet.md) · [虚构样例](../examples/fleet/windows.json)

`--events` 读取普通 JSON 文件，最多 256 KiB，`events` 必填，允许空数组，最多 2048 条输入记录（含重复行）。`schema` 为 1，`start`、`end` 必须对应**整段**日志窗口。`service` 使用窗口文件的服务别名，`id` 是同一服务内唯一的事件别名，`fingerprint` 是本次导出内稳定的匿名模式别名。`kind` 仅接受 `error`、`timeout`、`panic`、`slow`、`business`、`dependency` 或 `unknown`。`at_ms` 是相对 `start` 的整数毫秒偏移，含起点、不含终点。

```json
{
  "schema": 1,
  "start": "2026-01-01T00:00:00Z",
  "end": "2026-01-01T00:15:00Z",
  "events": [
    {"service":"orders","id":"e1","fingerprint":"f1","kind":"timeout","at_ms":290000},
    {"service":"orders","id":"e1","fingerprint":"f1","kind":"timeout","at_ms":290000},
    {"service":"orders","id":"e2","fingerprint":"f1","kind":"timeout","at_ms":310000},
    {"service":"orders","id":"e3","fingerprint":"f1","kind":"timeout","at_ms":700000}
  ]
}
```

将示例保存为 `events.json`，在源码仓库根目录离线运行。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --events events.json --format text
```

## 如何解读

1. 导出前先将相同事件的重复投递替换为同一 `id`，不同事件使用不同别名。将相同错误模板替换为同一 `fingerprint`。两种别名均以英文字母或数字开头，其余字符限英文字母、数字、点、下划线和连字符。`id` 最长 63 个字符，`fingerprint` 最长 64 个字符。不要填写请求原始标识、凭据、堆栈或日志正文。
2. 同一服务内，相同 `id` 的类别、指纹和时间都相同时只计一次，额外行记入 `duplicates`。任一字段冲突都会拒绝整份输入。不同服务可复用同一别名。
3. 按服务、类别和指纹隔离后按时间排序。相邻事件间隔 **超过 60 秒** 才拆分，时间窗边界不强制拆分。持续到达的事件组可以长于 60 秒。
4. `pattern` 是本次报告内的临时模式编号。同一模式可有多组，编号不能跨报告比对。`first_window` 和 `last_window` 从 1 起，包含首尾两个窗口。报告只展示服务别名、固定类别、临时模式编号、窗口和计数。

示例中的 `e1` 重复一次，`e2` 和它跨窗但仅相隔 20 秒。第 1 至第 2 窗这一组的 `count` 为 2，`duplicates` 为 1。`e3` 单独落在第 3 窗。计数只代表输入样本中的不同事件，无法换算为受影响的请求数或故障数。此文件不会改写日志窗口统计。

## English

Save the JSON above as `events.json` and run the command from the source tree. Use a regular local file up to 256 KiB. Schema 1 requires `start` and `end` to match the **entire** fleet interval. The required `events` array accepts 0–2,048 rows including duplicates. Each `at_ms` is an integer offset in milliseconds from the inclusive start, strictly before the end.

- Use a known `service` alias and an event `id` unique within that service. Assign the same anonymous `fingerprint` to a recurring event template in this export. Both aliases start with an ASCII letter or digit and allow letters, digits, dots, underscores and hyphens. Limit `id` to 63 characters and `fingerprint` to 64. Remove raw identifiers, secrets, stack traces and messages before export.
- Allowed `kind` values are `error`, `timeout`, `panic`, `slow`, `business`, `dependency` and `unknown`. Within a service, repeated IDs must agree on kind, fingerprint and timestamp. Identical repeats increment `duplicates`. Conflicting rows reject the file.
- Events are grouped by service, kind and fingerprint, then ordered by time. A gap **over 60 seconds** between consecutive events starts another group. A group can cross windows or span more than a minute.
- The report replaces the fingerprint with a temporary `pattern` number scoped to this run. `first_window` and `last_window` are one-based and inclusive. The example has two distinct events and one duplicate across windows 1–2, then one event in window 3. These counts describe the sample only. They cannot establish request impact or incident count and do not overwrite window totals.
