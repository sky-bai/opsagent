# 日志覆盖缺口核查

[English](#english) · [就绪清单与离线示例](fleet-inventory.md#离线复现)

运行上面的清单示例即可查看核查建议。`fleet --inventory` 会自动生成缺口清单。去掉 `--format text` 可查看 JSON 顶层的 `gaps`。没有提供清单或没有发现缺口时省略该字段。检查只使用本地窗口和显式映射。

| `kind` | 判定依据 | 先核对什么 |
|---|---|---|
| `unmapped_identity` | 就绪身份没有映射 | 清单范围、别名和采集路径 |
| `missing_all` | 所有窗口都缺观测 | 采集任务、权限、时间范围 |
| `empty_all` | 每个窗口都有采样且均为零行 | 同期流量、输出条件和过滤 |
| `missing_and_empty` | 缺观测和零行并存，从未看到日志 | 先核对采集记录，再对照流量 |
| `latest_missing` | 此前有日志，末窗缺观测 | 末窗导出进度和写入延迟 |
| `latest_empty` | 此前有日志，末窗采样为零行 | 流量与过滤变化 |
| `intermittent` | 末窗有日志，之前存在缺窗或零行 | 逐窗比较流量和采集延迟 |
| `path_gap` | 同一身份有其他来源出日志，但该路径缺观测或零行 | 按容器、直写或 OpenTelemetry 检查对应管道 |
| `unmapped_source` | 日志别名未分配给任何就绪身份 | 核实归属，避免按相似名称关联 |

`identity` 是就绪身份，`service` 是来源别名。`missing_windows` 与 `empty_windows` 从最早一窗按 1 开始编号，空列表省略。每个身份最多一条身份级建议，每条采集路径最多一条路径级建议。同一窗口的身份级缺口不会再按路径重复记录。`next_check` 是建议，工具不会执行修复。

清单示例产生 6 条建议。`billing` 的第 2 窗缺观测，末窗有日志。`index` 末窗缺观测，`notifications` 末窗为零行。另有 1 个未映射身份和 2 个未映射来源。`exports` 同时出现在两份名单中，仍需要明确确认归属。建议条数不能用作故障数，零行也无法证明没有流量。

## English

Run the [offline inventory example](fleet-inventory.md#离线复现). The local check runs automatically with `fleet --inventory`. Drop `--format text` to inspect the top-level JSON `gaps` array. It is omitted without an inventory or when no gaps are found.

Each ready `identity` gets at most one identity-level check. A missing mapping gives `unmapped_identity`. If no window has logs, distinguish all samples missing (`missing_all`), all sampled with zero rows (`empty_all`) and a mix (`missing_and_empty`). After earlier logs, the final window may be absent (`latest_missing`) or sampled with zero rows (`latest_empty`). Earlier gaps with a positive final window give `intermittent`.

A `path_gap` collects only windows where another path for that identity had logs. This avoids duplicating identity-level gaps. Each path appears at most once. An unassigned `service` alias yields `unmapped_source`. Missing and zero-row samples are listed separately in `missing_windows` and `empty_windows`, numbered from 1, oldest first. Empty lists are omitted.

The example yields six checks. `billing` is intermittent, `index` lacks the final sample and `notifications` has a final zero-row sample. One identity and two sources lack explicit mappings. Inspect `next_check` before drawing conclusions. The count measures checks, not outages. Zero rows alone cannot establish idle traffic or service health.
