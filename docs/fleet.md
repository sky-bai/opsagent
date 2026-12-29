# 多服务日志分诊 · Fleet triage

[English](#english) · [虚构窗口数据](../examples/fleet/windows.json)

这是 v0.10.0 之后的源码功能。`fleet` 离线读取一份预先整理好的服务日志统计，按核查优先级排列服务。它不连接日志平台，不调用模型，也不执行修复。输入是日志行数，同一个请求可能产生多条日志。

## 先运行示例

在源码根目录执行。第一条输出 JSON，第二条使用便于阅读的文本格式。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json
go run ./cmd/opsagent fleet --file examples/fleet/windows.json --format text
```

示例有三个相邻的五分钟窗口，首窗从 UTC 00:00 开始，末窗覆盖 00:10 到 00:15。输出 `services` 中每项含 `service`、`source`、`state`、`next_check` 和 `windows`。顶层 `counts` 按状态统计服务数。文本版每窗依次显示错误行数、带级别的行数和总行数，`—` 表示缺少观测。顶层 `root_cause` 保持 `unknown`。

| 优先级从高到低 | 示例服务 | 判断依据 |
| --- | --- | --- |
| `recurring` | orders | 先有错误，至少一个非空、级别完整的窗口零错误，末窗重新出现错误。两次错误之间不能出现空窗、缺窗或缺级别，两个错误窗也须完整标级。 |
| `errors` | payments | 末窗有错误。中间窗缺失，不能判为再次出现。 |
| `volume_drop` | shipping | 紧邻前窗有错误，末窗行数从 100 降到 20，达到下降 80% 的门槛。降至零也算，缺窗不算。 |
| `missing` | search | 末窗是 `null`，无法确认日志量。 |
| `empty` | mailer | 末窗已采集，返回零行，未满足上面的骤降条件。 |
| `unlabeled` | exports | 末窗 16 行中只有 11 行可识别级别，未识别到错误。 |
| `quiet` | catalog | 末窗非空、级别完整，未发现错误。 |

多项条件同时满足时取表中靠前的状态。同状态下，末窗错误数多的在前，再按服务名升序。即使 `payments` 的错误数比 `orders` 多，后者仍排在前面。零错误无法证明服务恢复，尤其在日志量下降、采集中断或级别缺失时。

`counts` 统计各状态的服务数。`coverage` 按窗口从早到晚统计有观测的服务数（`reported`，含零行）、有日志的服务数（`nonempty`）、非空且级别完整的服务数（`fully_labeled`）和至少一行错误的服务数（`with_errors`）。级别不完整时仍可能观察到错误。

## 准备自己的文件

- 使用非空普通 JSON 文件，最大 256 KiB，拒绝符号链接、重复键和未知字段。只保留统计数值以及非敏感的服务与来源别名。
- `schema` 固定为 1。`start` 是按分钟对齐的首窗起点，可使用示例中的 UTC 格式。`minutes` 是每窗时长，取 1 至 60 的整数。
- `services` 包含 1 至 256 个唯一服务。每项都要提供 `service` 和 `source`，长度均为 1 至 63 个 ASCII 字符，以字母或数字开头，其余可用字母、数字、下划线、点或短横线。每个服务全程固定一个来源。不要把可能重复收录同一日志的来源相加。
- `windows` 按从旧到新依次提供 2 至 12 个相邻窗口，所有服务窗口数一致。无法取得的窗口填 `null`，不要删除该位置或补零。已采集的窗口必须填写总行数 `lines`、可识别级别的行数 `labeled` 和错误行数 `errors`。三者均为整数，满足 `0 <= errors <= labeled <= lines <= 1000000000`。

## English

This source feature comes after v0.10.0. Run the two commands above from the repository root for JSON (default) or text. The fictional file contains three consecutive five-minute windows starting at 00:00 UTC. The command reads local aggregates only. It makes no network or model calls and performs no remediation. One request can produce multiple log lines.

The output lists `service`, `source`, `state`, `next_check` and `windows` under `services`. Top-level `counts` groups services by state. Text mode shows errors, labeled lines and total lines in that order. A dash indicates a missing observation. The first applicable state wins. Within a state, rows sort by descending final error count, then ascending service name.

| Priority | Fictional service | Interpretation |
| --- | --- | --- |
| `recurring` | orders | Errors returned in the final window after earlier errors and at least one nonempty, fully labeled window with zero errors. Any missing or empty window or incomplete labels break the sequence. |
| `errors` | payments | Errors in the last window. The missing middle window prevents a recurrence claim. |
| `volume_drop` | shipping | The preceding window had errors and line count fell by at least 80%, here from 100 to 20. Zero lines qualify, a missing window does not. |
| `missing` | search | The last window was unavailable. |
| `empty` | mailer | Collection returned zero lines without triggering the volume-drop rule. |
| `unlabeled` | exports | No errors detected, but only 11 of 16 lines had identifiable levels. |
| `quiet` | catalog | A nonempty, fully labeled final window had no errors. |

No state confirms recovery. The top-level `root_cause` stays `unknown`.

Use a nonempty regular JSON file up to 256 KiB. Symlinks, duplicate keys and unknown fields are rejected. Set `schema` to 1, `start` to a minute-aligned first-window timestamp and `minutes` to an integer from 1 through 60. Supply 1–256 distinct service names. Both `service` and `source` must match `^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`. Keep one fixed source per service and avoid adding overlapping sources.

Provide the same 2–12 adjacent windows per service, oldest first. Preserve each unavailable slot as `null`. Every measured window requires integer counts for all lines, lines with recognized levels and errors, with `0 <= errors <= labeled <= lines <= 1000000000`.

`counts` groups services by final state. Each `coverage` entry counts services for one window, oldest first. `reported` includes observed zero-row windows. `nonempty` requires some logs and `fully_labeled` requires a nonempty window with every severity known. `with_errors` includes any observed errors, even with partial severity coverage.
