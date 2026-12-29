# RPC 关联与执行终态 / RPC and completion evidence

[English](#english) · [多服务窗口](fleet.md) · [通知前核查](fleet-notice-evidence.md) · [虚构样例](../examples/fleet/terminal-evidence.json)

从源码根目录运行。只需本地文件，无需模型、凭据、消息机器人或容器。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/notice-batch-windows.json \
  --terminal-evidence examples/fleet/terminal-evidence.json --format text
```

省略 `--format text` 可查看 JSON 的 `terminals`。也支持 `--format markdown`。原始记录留在本地。启用[业务复核](fleet-incident-review.md)后可使用汇总，启用分级通知时可显示本地等级与固定说明。终态证据不改变自动静音和恢复决策。若同时指定其他功能，这些功能仍按各自配置运行。

## 如何解读样例

- `api` 末窗有 7 行错误，选取 5 行，其中 3 行带方法。按跟踪编号与方法归为 4 组。两组通过方法匹配，一组通过唯一回复匹配，一组仅时间吻合。只有匹配的 3 组进入业务码统计。
- 方法 1 的返回码 7 表示参数错误，方法 2 的返回码 7 表示预期拒绝。另一个匹配结果归为系统异常。分类来自样例的显式规则，不能直接套用到其他协议。
- 两次设备指令中，一次有成功回执，另一次只见受理且已过截止时间。后者计为逾期未确认。
- 同一个异步任务第一次明确超时，第二次重试成功。这里统计两次尝试，不能据此推算两个独立用户的结果。

## 输入与边界

导出文件为 `schema: 1`。`start` 和 `end` 必须精确匹配窗口文件的**最后一窗**，左闭右开。`streams` 包含 1–256 项，每项填写服务 `service`、来源 `source` 和类型 `scope`。服务和来源必须出现在末窗且有数据。每个服务的每种类型只允许出现一次。文件上限 256 KiB，每个列表最多 2,048 条。重复键、未知字段、空值、不完整时间或错窗会使该文件校验失败。

适配器在可信环境内将跟踪编号、方法、指令和任务编号分别替换为本窗临时整数 1–65,535。务必隔离租户、来源和协议，避免冲突。时间为相对窗口起点的整数微秒。禁止输入真实编号、请求、原文或凭据。样本必须说明范围，截断的查询无法证明唯一性。仅在同一编号空间内绑定回执。跨窗时使用下文的连续窗口和共享别名映射，不能伪造起点。

### RPC 与业务码

`scope: rpc` 包含 `errors`、`replies` 和可选的 `rules`。至少一行错误，不能超过该服务末窗的错误总数。没有回复时传空数组。`sample` 给出全窗错误数、样本行数、有方法的行数和候选回复数。

- `errors` 每项包含 `trace`、`at_us` 以及可选的 `method`。方法缺失或为 0 表示未知。`replies` 每项包含 `trace`、`method`、`start_us`、`end_us`、`transport` 以及可选的 `code`。
- 相同跟踪编号和方法下的所有错误必须被同一回复区间覆盖。方法明确时排除其他方法。没有方法时，仅该编号只有一组错误和一条覆盖完整的回复才计入 `matched`，其中此类回退数量为 `unique_trace`。多个回复中仅有一条在时间上吻合，计为 `time_only`。多条覆盖、没有回复、方法不符与时间不符均单列。相同回复不能给两个组重复计数。
- `rules` 以本服务的方法和有符号 32 位返回码精确匹配，`class` 使用 `success`、`rejection`、`parameter` 或 `fault`。只有 `transport: ok` 才解释业务码。`failed` 和 `unknown` 表示传输失败或状态未知。未配置方法、缺码、未知码分别计算。不能默认 0 表示成功。规则分类不证明故障根因。

### 设备和异步任务

`events` 每项必填 `id`、`attempt`、`at_us`、`state`。同一编号的不同尝试独立计算。起点可另填 `deadline_us`，可以超出窗口。设备跨服务回执需同时提供 `receipt_service` 和 `receipt_source`，指向同窗有观测的服务。

| 类型 | 起点 | 进度 | 终态 |
| --- | --- | --- | --- |
| `device` | `sent` | `accepted` | `receipt_success`、`receipt_failure`、`receipt_cancelled` |
| `job` | `queued` 或单个步骤的 `started`，二选一 | `running` | `succeeded`、`failed`、`cancelled` |

两类都接受明确的 `timeout` 事件。按事件时间处理乱序，重复事件去重。互斥结果或时序矛盾计入 `conflict`，缺起点计入 `orphan`。无终态时区分待确认、逾期未确认和明确超时。超时后收到真实结果按最终结果计数，另记 `late`。`late`、`retries`、`duplicates` 是补充计数，不与互斥结果相加。步骤成功只证明该步骤完成。

## 跨窗追踪

[前窗](../examples/fleet/terminal-history.json)里，`api` 在 UTC 00:09:58 和 00:09:59 分别下发一条指令。[末窗](../examples/fleet/terminal-current.json)里，`worker` 在 00:10:02 收到第一条的成功回执。第二条仍待确认。以下命令默认只用本地规则。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/notice-batch-windows.json \
  --terminal-evidence examples/fleet/terminal-current.json \
  --terminal-history examples/fleet/terminal-history.json
```

| JSON 路径 | 样例结果 |
| --- | --- |
| `terminals[0].lifecycle` | 末窗单独看，回执缺少同窗起点，`orphan = 1`。 |
| `terminal_carry[0].lifecycle` | 补上前窗起点后，`attempts = 2`、`success = 1`、`pending = 1`。 |

**两组计数不能相加。** 同一条回执会出现在两种视角中。跨窗只跟踪末窗开始前尚未确定结果的尝试，包括已逾期或明确超时的尝试。历史上已经完成的尝试不再计入。进入下一窗本身不会触发 `late`。

- 历史文件上限 256 KiB，使用 `schema: 1` 和 `windows` 数组。按时间顺序提供紧邻末窗的 1–2 个等长完整窗口。每窗格式与末窗相同，时间偏移从各自窗口起点计算。
- 只有 `device` 和 `job` 支持跨窗。在可信适配器内为同一批窗口建立一致的 `id` 与 `attempt` 映射。对应流使用相同的临时 `link`，长度 16–64 个字符，只允许 ASCII 字母、数字、下划线和连字符。`link` 只标识这份映射，不能用它关联各窗独立编号的记录。
- 每个历史窗口必须包含末窗中带 `link` 的全部流，且只能包含这些流。服务、来源、类型和回执来源必须一致，在窗口汇总里均有数据。即使没有新事件也要保留流并传 `"events":[]`。缺窗、错序、来源变更、映射不符或漏传流都会使校验失败。

## English

Run the command above from source. The optional local `terminals` output supports JSON, text and Markdown. Raw records remain local. Optional incident review can use aggregates and a graded alert can show local priority and fixed guidance. Terminal records never authorize suppression or recovery. The fixture produces four RPC groups with three matches and one timing-only observation, two device attempts with one successful and one overdue, and a job that times out before a successful retry.

Bind `schema: 1` and `start`/`end` to the final half-open window. Use 1–256 unique service/scope streams with observed service and source pairs. Limit the file to 256 KiB and each nested list to 2,048 records. Use window-local integer aliases (1–65,535) and relative microseconds. Never export real identifiers or raw messages. Do not treat truncated results as a complete stream.

For `rpc`, a unique reply must cover all sampled errors for that trace and method. An absent method permits fallback only for one group and one reply on that trace. `unique_trace` is part of `matched`. Timing alone cannot resolve several candidates. Only matches enter code classification. Configure exact method/code mappings per service. Missing rules, missing codes and transport failures remain distinct.

For `device` and `job`, group events by ID and attempt. Use one start state from the table above. Mark acceptance or running as progress only. Optional receipt services must be present in the same window. An elapsed deadline does not establish failure. A real result arriving after timeout supersedes it and contributes to `late`. Count attempts separately from underlying tasks. A completed step cannot prove an entire workflow succeeded.

### Tracking attempts across windows

Run the `--terminal-history` example above with the [previous window](../examples/fleet/terminal-history.json) and [current window](../examples/fleet/terminal-current.json). It defaults to local rules. Two commands were sent just before the boundary. Only the first received a success receipt in the final window.

`terminals[0].lifecycle` shows one orphan when viewed in isolation. `terminal_carry[0].lifecycle` resolves both starts and reports two attempts, one successful and one pending. **Do not add these counts.** Both views include the same receipt. Carry includes pending, overdue and explicitly timed-out attempts, excluding those already completed before the final window. Crossing a boundary alone does not mean the result is late.

Use a `schema: 1` history file up to 256 KiB. Supply one or two full `windows`, oldest first, of equal length immediately before the final window. Each uses its own start for offsets. For `device` and `job`, keep the same alias mapping and attempt numbers across windows. Bind the corresponding streams with the same temporary `link` of 16–64 ASCII letters, digits, underscores or hyphens. Never reuse a link for independently numbered exports.

Every previous window must contain exactly the linked streams from the final window. Keep the service, source, scope and receipt producer consistent. Each source must have observations in the fleet data. Supply `"events":[]` for a linked stream without events. Gaps, reordering, missing streams or mismatched bindings invalidate the history.
