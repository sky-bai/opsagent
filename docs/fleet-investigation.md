# 多服务补证与假设核查 · Fleet investigation

[English](#english) · [窗口输入与基础分诊](fleet.md) · [拓扑](../examples/fleet/topology.json) · [补证](../examples/fleet/evidence.json)

## 先看一个反例

两个服务同窗报错，共用一个 Redis 实例，各自连接不同的 MySQL 实例。先用三份虚构文件离线验证。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --topology examples/fleet/topology.json --evidence examples/fleet/evidence.json \
  --review off --format text
```

| 末窗服务 | 错误行 | 含 Redis 关键词 | 含 MySQL 关键词 | 含 MQ 关键词 |
|---|---:|---:|---:|---:|
| orders | 2 | 2 | 0 | 0 |
| payments | 8 | 0 | 3 | 0 |

规则优先核查 Redis。单个 Redis 实例关联两个报错服务，单个 MySQL 实例最多关联一个。两条 Redis 关键词命中全部来自 orders，payments 没有同类命中。要判断共享缓存是否影响两者，仍需拿失败请求与成功请求对照，核对具体实例、错误类型和延迟。日志行数不能代替受影响的请求数。

## 选择输入

- `--file` 必填，使用[已有窗口格式](fleet.md#准备自己的文件)。仅增加 `--topology` 也可查看依赖关系，无需补证。
- `--topology` 可选。JSON 使用 `schema: 1` 和 1–1,024 条 `edges`。每条指定窗口中的 `service`、`kind`（`mysql`、`redis` 或 `mq`）和实例别名 `target`。别名与服务名遵循相同的字符约束。按类型与别名共同识别实例，重复边只计一次。已知类型但不确定实例时，使用保留值 `"target":"unknown"`。每条此类输出只含一个服务，不同服务的未知实例不会合并。声明来自操作者，省略映射不表示没有依赖。
- `--evidence` 读取已准备的汇总，`--collector` 调用用户选定的采集程序。二选一，也可以都省略。每份 JSON 文件最多 256 KiB，使用普通文件，不接受符号链接。只用非敏感别名，勿填连接串、服务器地址或原始日志。

## 补证协议

采集器从标准输入读取一个 JSON 对象，覆盖**全部末窗有错服务**。仅查最后一个 UTC 半开窗口，含起点、不含终点。示例请求如下。

```json
{"schema":1,"start":"2026-01-01T00:10:00Z","end":"2026-01-01T00:15:00Z","services":["orders","payments"]}
```

标准输出只写一个与 [evidence.json](../examples/fleet/evidence.json) 同格式的 JSON 对象，成功时退出码为 0。窗口起止必须一致，`rows` 最多 256 行，每服务一行。采集器不得返回未请求的服务。静态文件可包含其他服务，只有请求范围内的行参与核查。

使用与窗口汇总相同的日志来源、时间边界和错误级别口径。`errors` 应与该服务末窗错误行数一致，`mysql`、`redis`、`mq` 分别是这些错误行中含对应关键词的行数，均须为 0 至 `errors` 的整数。每类每行最多计一次，各类可重叠，不能相加。分类词表由采集器维护。缺少观测时不要补零。

**采集器会执行本机程序。** 以下命令中的绝对路径需要替换成自行审核、已授权只读的可执行普通文件。禁止使用符号链接。每轮最多调用一次，程序不接收命令行参数，标准输出限 256 KiB，运行超时 20 秒，标准错误丢弃。仅传递已存在的 `PATH`、`HOME` 和 `SSH_AUTH_SOCK`。子进程仍有当前用户的操作系统权限，可能使用本地凭据或访问网络。请自行限制查询范围与子进程权限。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --collector /absolute/path/to/trusted-collector --review off
```

## 模型与核查边界

以下说明适用于默认单轮。更多选择见[多轮、先取证和故障记忆](fleet-loop.md)。未指定补证源时，沿用[基础分诊的核查排序](fleet.md#可选的模型复核)。指定补证源后，模型只选择一个关键词方向或停止，不再另行请求排序。一次补证同时取得三类统计，保留其他方向供对照。末窗未见错误或模型选择 `stop` 时跳过补证。

| `--review` | 提供补证源时的行为 |
|---|---|
| `off`（默认） | 按每类单个实例关联的报错服务数最大值选择方向，并列按 mysql、redis、mq 顺序。即使没有拓扑也会选探索方向。若指定采集器，仍会执行。 |
| `preview` | 预览模型消息，不调用模型或外部采集器。 |
| `ollama-cloud` | 仅在获得授权后使用。通过环境变量 `OLLAMA_API_KEY` 发起最多一次可能收费的 Max 请求。云端失败或选择无效时回退到规则，仍可能执行采集器。 |

假设选择只发送固定提示、服务总数、各窗覆盖计数和每类单实例的最大报错服务数。模型不能指定服务、查询、路径或命令。完整报告保留本地别名，分享前须检查。关键词命中只表明日志中存在相关描述，零命中也无法排除故障。根因仍待验证。

## 如何读结果

`topology` 按依赖类型和实例分组。`services` 是全部映射，`affected` 仅表示该组中末窗有错误的服务。实例为 `unknown` 时不参与共享实例统计。

`investigation.hypothesis` 给出首查方向、选择来源、可用的模型用量和核查结果。`alternatives` 用同一次采集的计数核对另外两个方向。`observed` 只表示有关键词命中，`no_match` 表示完整补证后未命中，`inconclusive` 表示证据不足，`skipped` 表示未执行。看到 `matched: 0` 时先读状态。

| `investigation.status` | 如何处理 |
|---|---|
| `complete` | 末窗全部报错服务的错误总数都与补证一致。仍需核对时间来源和日志口径。 |
| `partial` | 查看 `missing` 和 `mismatch`。缺行或错误总数变化的服务不进入 `rows`，其余已匹配的计数保留。 |
| `unavailable` | 采集器失败或响应不合法，保留基础报告。显式文件格式错误则命令报错。 |
| `preview` | 仅展示待发送消息和请求范围，未启动采集器。静态补证文件在预览模式仍可本地核对。 |
| `skipped` | 没有末窗报错或模型选择停止。 |

`shared_targets` 仅列出至少两个末窗报错服务共享的已知实例。逐个对照 `with_signal`、`without_signal` 和 `unknown`。即使所有服务均有关键词命中，也无法证明它们报错时访问的是该实例。发现同一个服务有多个日志来源时，分别运行，避免重复累计。

## English

Run the first command above from the repository root. The [fictional windows](../examples/fleet/windows.json) contain two services logging errors in the final window. They share one Redis instance and use separate MySQL instances. Rules check Redis first. Both Redis hits come from orders (2 of 2 error lines). Payments has no Redis hits in 8 error lines and has 3 MySQL hits. Compare failed and successful requests against actual dependency targets and timings before attributing a shared cause.

### Inputs and collector contract

- Supply `--file` using the [window schema](fleet.md#english). Optional `--topology` also works alone. Use schema 1 and 1–1,024 edges. Each edge names an existing service, a kind (`mysql`, `redis`, `mq`) and a target alias following the service naming rules. The pair of kind and target identifies an instance. Duplicate edges count once. Use the reserved literal `"target":"unknown"` when only the kind is known. Each such result contains one service. Unknown instances are never grouped across services. Unmapped dependencies are unknown.
- Choose at most one evidence source. Use `--evidence` for a prepared file or `--collector` for a trusted executable selected by absolute path. JSON files must be regular files up to 256 KiB. Symlinks are rejected. Use non-sensitive aliases only.
- Read the single JSON request shown above from stdin. Query all requested services with observed errors in the final UTC window, start inclusive and end exclusive. Return exactly one [evidence object](../examples/fleet/evidence.json) on stdout and exit successfully. Match the time bounds and use up to 256 unique rows. Collectors must stay within the requested set. Extra services in a static file are filtered out.
- Use the original source and severity definition. Each service's `errors` must match the final error count. Supply integer `mysql`, `redis` and `mq` counts between zero and `errors`. Count each matching error line once per family using your collector's vocabulary. Families can overlap. Never add them together or treat missing data as zero.
- Only run a reviewed, authorized read-only executable. The process receives no arguments and inherits only available `PATH`, `HOME` and `SSH_AUTH_SOCK`. It retains the user's OS privileges and may access credentials or the network. The command runs at most once with a 20-second timeout, a 256 KiB stdout limit and discarded stderr.

### Review modes

The defaults below cover a single round. See [multiple rounds and evidence-first planning](fleet-loop.md#english) for the opt-in behavior. Without an evidence source, the [usual review](fleet.md#optional-model-review) orders checks. With evidence, the model selects one keyword family or stops, replacing the ordering call. One collection covers all three families. No observed final errors or an explicit model stop skips collection.

- `off` uses the largest affected-service count on a single mapped instance per family. Ties, including no mappings, favor mysql, then redis, then mq. This default still runs a configured collector.
- `preview` shows the model messages without calling the model or running an external collector.
- `ollama-cloud` uses `OLLAMA_API_KEY` for up to one billable Max request. Only opt in if authorized to share the aggregate counts. Invalid output or provider failure falls back to rules and may still run the collector.

The prompt contains fixed instructions, a service count, window coverage counts and each family's peak affected-service count. The model cannot supply service names, queries or commands. Check local reports for aliases before sharing. A hit indicates a keyword in an error line. A miss cannot rule out a fault. Root cause remains unknown.

### Interpreting results

`topology[].affected` lists mapped services with errors in the final window. Unknown targets never contribute to a shared group. Inspect `investigation.status` before reading counts. A `complete` collection reconciles all error totals. A `partial` result excludes `missing` and `mismatch` services from `rows`. Collector failures return `unavailable`, invalid static files fail the command. A collector preview returns `preview` without execution. Static files can still be checked locally in preview. A stop or no errors returns `skipped`.

`hypothesis` records the chosen direction, source, available usage and verdict. `alternatives` checks the other families against the same collection. Only complete evidence can yield `observed` or `no_match`. Missing evidence is `inconclusive` and unchecked directions are `skipped`. Inspect `shared_targets` for services with a signal, without one or with unknown evidence. A keyword cannot identify an instance. Run overlapping log sources separately.
