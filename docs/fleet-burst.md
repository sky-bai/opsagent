# 短时延迟突增与依赖补查

[通知规则](fleet-notify.md) · [虚构回归案例](../examples/fleet/burst/README.md) · [English](#english)

## 离线复现

在仓库根目录运行。示例只读本地文件，不连接 VictoriaLogs、云端模型或钉钉。

```sh
go run ./cmd/opsagent fleet \
  --file examples/fleet/burst/window.json --auto-review \
  --burst-config examples/fleet/burst/config.json \
  --burst-file examples/fleet/burst/replay.json \
  --notify preview --format text

go test ./internal/app -run 'Test(FleetBurst|Burst|FleetNoticeReserved|FleetCaseReserved)' -count=1
```

删除两个 `--burst-` 参数可以看到只有错误行汇总时的建议。保留参数时，程序从 60 个 5 秒桶找到北京时间 08:07:10–08:07:40 这个慢请求最集中的区间。峰值 5 秒有 400 次请求，其中 60 次达到 1.5 秒。165 条慢请求追踪中，45 条关联超时，26 条关联数据库信号。两组可能重叠。其中 1 条慢请求追踪与明确的数据库错误记录匹配。根因仍为 `unknown`。

## 何时读取

默认关闭。在[配置](../examples/fleet/burst/config.json)里指定一个入口 `service` 和 1–4 个同来源的 `dependencies`。配置由运维人员审批，依赖关系不会从日志内容推导。所有别名必须存在于 `--file` 同一 `source`。要求末窗已结束，长度为 1–5 分钟。

当入口出现至少 20 行错误，或趋势为 `spike`、`sustained` 时，才启动第一步。仅有慢请求且未达到上述条件时不会触发。慢请求指 `latency_ms` 在 1500–86400000 毫秒内的完成记录。需确认每个请求只产生一条含该字段的记录。

| 步骤 | 读取范围与判断 |
| --- | --- |
| `slices` | 入口末窗按 5 秒统计请求、慢请求和近似 P95。按慢请求总数取最密集的连续 30 秒，平局取最早。区间内外各至少 100 次请求，区间内至少 20 次慢请求、占比至少 5% 且达到其余时间的 3 倍。 |
| `signals` | 确认突增后，仅在该 30 秒内按入口和依赖分别统计超时、慢查询、健康检查失败及 PG 查询失败、熔断或回退线索。各类可能重叠。 |
| `links` | 在同一范围由日志平台按 `traceid` 聚合，再返回慢请求追踪去重数及其与入口超时、数据库信号的交集计数。追踪编号和原文留在平台。 |
| `routes`（可选） | 只在确认突增后，对入口同一完整末窗按去除查询参数及片段的 URI 路径聚合，比较突发区间与同窗其余时段。 |
| `callers`（可选） | 在突增的 30 秒内按服务、Go 日志位置和可选的操作名统计记录、超时、慢查询和健康检查失败。 |
| `caller_links`（可选） | 仅对已获准展示的重点接口，按单个慢入口的追踪去重，分别关联指定位置的超时、入口的其他错误，并统计同时出现数据库查询超时的数量。 |

字段要求为顶层 `service`、`latency_ms`、`traceid`、`error` 和 `_msg`。只适用于这些字段语义明确、追踪键在同一窗口内不复用的日志。入口超时关联匹配 `error` 内的 `deadline exceeded`。服务超时行还会检查 `_msg`，两种数字口径不同。数据库健康检查与慢查询同时出现会提高核查优先级。单靠这些证据不能确认锁等待、主库故障或用户请求失败。

## 先验证数据库现象，再给修改方案

`signals` 在原有聚合里增加 `query_timeouts`、`health_timeouts`、`pool_timeouts`、`connection_limits`、`lock_errors`，查询超时要求存在数据库上下文。`links` 新增 `database_errors`，以慢请求追踪为单位对齐查询、取连接、连接上限或锁错误。健康检查通常独立于请求，不纳入此交集。原 `database` 字段仅统计慢查询或 PG 回退等信号，二者不能直接相加。旧导出缺少新增字段时不补零。两次读取均在同一短窗内，查询次数保持不变。

`burst.database_plan` 包含本次观测、关联范围、修改方案和验收方法。只报告有记录支持的现象，群消息不展示追踪编号或交集数量。只有查询超时或健康检查异常时，先拆分调用预算、获取连接和执行语句的耗时。即使明确出现连接上限或锁错误，也要进一步核实对应事务及因果关系。未采集到相关日志不能排除故障。计划不执行生产修改。

## 确定哪些接口变慢

配置 `route_paths` 后启用。只适用于低基数静态路径，每个路径代表一个接口，不按请求方法拆分。包含订单号等动态路径时，在日志源先替换为固定模板，否则不要启用。最多 512 个路径。最多配置 128 个允许展示的路径，只显示按慢请求数量排名前三且允许展示的路径。`[]` 仅显示影响范围，省略该字段则不发起此查询。仅在内存中比较各路径，未获准的名称不进入报告或通知。

- 突发的 30 秒至少 20 次请求，同窗其余时间至少 50 次请求，才有足够样本进行比较。
- 至少 5 次慢请求，慢请求比例比对照增加至少 5 个百分点，且达到对照的 3 倍，标记为明显变慢。该规则用于筛选，不等同于统计显著性检验。
- `single` 表示确认 1 个，`multiple` 表示确认多个。只有至少两个活跃接口、每个都达到判据，才显示 `all_observed`。`undetermined` 表示尚未定位。低样本路径不计作正常。百分比按各自路径在该 30 秒的总请求量计算。
- 若聚合超限、缺少路径、计数与分桶不一致或只读补查失败，保留服务级告警。追踪交集和更细的分桶统计可在 JSON 报告的 `burst.links`、`burst.peak` 中查看。群消息省略追踪数量和缺乏证据的猜测。

## 从接口定位到报错行

在 `--burst-config` 中设置 `"code_locations": true`，默认关闭。日志须提供相对路径形式的 `caller`，如 `handlers/orders.go:42`。无需预先指定代码文件或方法。未开启 `route_paths` 或前三名中没有获准的路径时，只报告同一时间段的日志位置，不能归到具体请求。

示例中 `/orders` 有 105 个慢请求，37 个与 `handlers/orders.go:42` 的超时匹配，其中 1 个同时出现数据库查询超时。该位置另有 3 个慢请求匹配其他错误。位置可重复出现，单个追踪可命中多个位置或信号，禁止把各组相加。仅统计有有效追踪编号且同一追踪只有一条慢入口记录的交集。分母仍为该路径的全部慢请求。未匹配可能源自缺失字段或采样。

- `burst.code.status` 区分已关联 `matched`、未匹配 `no_match`、缺少位置 `no_callers`、仅同窗 `window_only`、关联不完整 `partial` 和无法取证 `unavailable`。两个位置查询各最多接受 128 组，每行最多 1024 字节。文本和 Markdown 展示前六组，JSON 的 `burst.code.sites` 保留全部有效组。群通知及模型不接收位置、方法或源码。
- `logged_operation` 是日志中形如方法名的标记。`location.status=frame_only` 只说明日志记录了文件和行号。补充 `--deployments` 及 `--repo` 后，在事故版本提交中寻找唯一匹配的文件，再解析包围该行的 Go 函数。最多解析前 32 组，限时 5 秒。仅 `revision_matched` 表示镜像摘要、提交与源码位置核实成功。`tag_candidate` 仅为候选。版本缺失、冲突或路径歧义时不使用当前工作区版本猜测。
- 日志位置可能是上游捕获异常的地方。`change` 和 `verify` 提供针对匹配位置的计时改动与复测方法，不能据此直接确认耗时起点。程序不修改业务代码。

### 关联部署版本与同名文件

将事故末窗内的[部署记录](fleet-repair.md)传给 `--deployments`，用 `--repo` 指向对应的本地 Git 仓库根目录。不同服务可以使用同一仓库的不同提交。清单必须覆盖相同起止时间，使用 `schema: 1`、`start`、`end`、`deployments` 和 `builds`。若只有发布标签，在 `deployments` 填写服务及 `tag`，保留 `builds: []`。不得把标签对应的提交伪装为镜像构建证明。只有来自可信构建系统的摘要和提交记录才能填入 `builds`。同一服务同时出现多个版本时，不会选取其中一个。不同仓库的服务应按仓库分别提供部署记录。

默认对历史提交的路径做唯一后缀匹配。若仓库内多个模块有同名文件，或者日志器省略了中间目录，可在 `--burst-config` 中加入如下字段。示例使用虚构的订单服务。

```json
{
  "source_paths": [
    {"service":"api","logged":"handlers/orders.go","file":"cmd/api/handlers/orders.go"},
    {"service":"worker","logged":"store/read.go","file":"worker/store/sql/read.go"}
  ]
}
```

映射仅用于本地读取，按服务和日志路径精确匹配。最多 128 条，目标须为同名 Go 文件的仓库相对路径。未授权服务、重复键、绝对路径、目录穿越和改名都会被拒绝。映射目标在所选提交中不存在时，报告该位置不可用，不搜索同名替代文件。`caller` 保留日志原始位置，`location.file` 表示解析后的源码路径。路径映射本身不提高版本可信度。

```sh
go run ./cmd/opsagent fleet --file "$WINDOW" --burst-config "$ALLOWLIST" \
  --burst-file "$AGGREGATES" --deployments "$DEPLOYMENTS" --repo "$REPO" --format json
```

### 在函数名旁显示中文用途

可在本地 `--burst-config` 中加入 `function_purposes`。下面的订单服务、提交和说明均为虚构示例。

```json
{
  "function_purposes": [
    {
      "service": "api",
      "file": "orders/query.go",
      "revision": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      "function": "List",
      "purpose_zh": "查询用户的订单列表"
    }
  ]
}
```

开启 `code_locations`，将经过核实的用途绑定到服务、仓库相对路径、完整提交号和函数名。每条中文说明最多 96 个字符，最多 256 条。若同一文件中多个接收者有同名方法且职责不同，请不要为该名称配置说明。没有匹配时不猜测用途。标签候选显示为“候选函数 List（查询用户的订单列表）”，保留原有版本可信度。说明出现在本地文本、Markdown 和 JSON 的 `burst.code.sites[].purpose_zh` 中，群通知不带此字段。真实业务说明请保存在私有配置中。

## 连续超时的自主补查

`deadline_chain` 是可选的规则配置。它适用于两个已知串行调用共用一次请求截止时间的场景。先核对部署版本、两个报错位置的语义和执行顺序，以及入口预算、第一步 RPC 服务端方法与日志单位。上线新版本时重新核对。下面的配置片段来自虚构订单示例，须同时启用 `code_locations`，将路径列入 `route_paths`、服务列入 `dependencies`。

```json
{
  "deadline_chain": {
    "path": "/orders",
    "first_site": "handlers/orders.go:13",
    "second_site": "handlers/orders.go:42",
    "rpc_service": "worker",
    "rpc_method": "/shop.Inventory/Reserve",
    "budget_ms": 2000
  }
}
```

只有同一路径在两个配置位置都有超时匹配时才会进入以下流程。每次只能读取已识别的 30 秒区间。控制流程根据每步证据决定继续或停止，无需把生产数据交给模型。

1. `pair` 在日志平台按有效追踪编号关联唯一慢入口。分别统计两处均超时、各出现一次、两条报错相隔约 1 毫秒以内以及仅第二处超时的追踪数。用入口总耗时减去首次报错到完成日志之间的时间，估算首次报错是否在预算前后 10 毫秒内。日志时间精度、写入延迟、跨窗口缺失都可能影响估算。若没有每处各一条的匹配，返回 `no_unique_pair`。
2. `rpc` 要求同一追踪中该服务的完整方法名匹配，并恰有一条 `GRPC request` 和一条 `GRPC response`，响应的 `duration` 单位为毫秒。比较两处均超时与只在第二处报超时的请求。对照组也来自慢请求。无耗时返回 `no_rpc_timing`，没有样本达到预算减 10 毫秒则返回 `budget_not_reproduced`。
3. `database` 只有上一步发现接近或超过预算的样本时才执行。统计整个双超时且每处仅一次的追踪集合中，第一步服务的查询失败、耗时字段缺失、提交超时、慢查询、获取连接超时和锁错误。各类可重叠，不直接归因。`checked` 表示完成了聚合验证，仍缺第一步内部各阶段计时及第二步开始时的实际剩余预算。

结果在本地 `burst.deadline_chain` 和文本报告中展示，群消息不带这些明细。达到读数上限、出错或超时后不继续扩查。实时读取失败保留已有证据并标记 `partial`。离线响应只接受绑定来源、服务序列、时间与查询配置的步骤。采集器应原样保存请求里的 `kind`（含查询与配置的摘要），不能自行缩写。额外三次读取各只接收一行有换行结尾的聚合，最多 1024 字节。详见 [分支与回放测试](../internal/app/fleet_burst_chain_test.go)。

## 下一步定位业务环节

若连续超时核查完成，可配置[业务分段计时与对照](fleet-stages.md)。该功能按同一追踪比较业务环节，仅在本地报告中输出。选择最慢候选后，自动比较该环节在另一组慢请求中的耗时。没有完整分段时，若存在提交超时则追加查询提交错误语句的计时，不用它代替完整业务阶段。

## 采集器和边界

`--burst-file` 和 `--burst-collector` 二选一。仅配合 `--review off` 和本地业务分级，不能同时指定其他外部采集器。通知预览只接受离线文件，离线文件禁止真实投递。首次验证真实采集器时省略通知参数。

```sh
go run ./cmd/opsagent fleet --file "$WINDOW" --burst-config "$ALLOWLIST" \
  --burst-collector "$TRUSTED_COLLECTOR" --format json
```

可信采集器是用户指定的本机可执行普通文件，路径须为绝对路径。每次从标准输入接收一条 JSON，字段为 `source`、`kind`、`start`、`end`、`limit` 和 `query`。按获准来源绑定固定的只读 VictoriaLogs 实例，在 `/select/logsql/query` 执行生成的固定 LogsQL。仅允许已授权来源、范围和查询。时间区间左闭右开。禁止部分响应、重定向和原文投影。建议服务端查询超时 7 秒。响应须为完整、每行以换行符结束的 NDJSON，标准输出只含该响应，失败返回非零。单次最多 256 KiB，默认最多三次，启用接口范围后最多四次，同时启用接口和位置关联最多六次，共用 25 秒。可选连续超时补查另有 15 秒和三次上限，至此最多九次。开启业务分段后可再读两次，共用额外 12 秒，合计最多十一次。`limit` 多留一行用于识别截断，达到上限即拒绝。凭据由采集端独立管理。调用程序会限制传入的环境变量，不能隔离采集器的系统权限。

离线文件按[响应样例](../examples/fleet/burst/replay.json)顺序提供。`services` 按入口、依赖的配置顺序排列。起止时间、来源、步骤和完整标志必须匹配。离线文件仅供受信任的导出流程使用，无来源认证。不要提交实际导出。

`burst.status` 可为未触发 `not_triggered`、耗时数据不足 `unavailable`、未达到阈值 `no_burst`、只获得部分证据 `partial` 或已取得预期聚合 `complete`。缺桶不补零。实时补查失败保留原始告警逻辑，已确认的突增仍可标为紧急。完整聚合不代表下游链路全部可见。群消息按[共享限额](fleet-notify.md)执行，不会跳过冷却或重置旧状态。

## English

Use the first command for offline replay. With an approved source and up to four dependencies, a qualifying error window starts a five-second latency breakdown. A concentrated 30-second interval can trigger two bounded aggregate reads and an optional fourth read for per-path scope. With `code_locations` enabled, up to two more aggregate reads locate Go log sites and match them to slow requests on approved paths. With an explicitly reviewed `deadline_chain`, up to three additional queries compare paired errors, RPC timings and database signals. Missing evidence stops the investigation. Optional [stage analysis](fleet-stages.md) adds up to two aggregate reads. Trace keys stay inside VictoriaLogs. Only a matching build digest and unique committed source location can confirm a function. For shortened or ambiguous Go paths, `source_paths` binds a service and logged path to an exact file at the selected commit. Missing mapped files never fall back to suffix matching. A logged operation alone cannot identify the cause. Shared traces suggest where to investigate and do not establish causality. The probe uses local rules and no paid model. A live collector must implement the trusted stdin/stdout contract above. Preview accepts only offline data. Only urgent alerts can consume the sixth daily attempt.
