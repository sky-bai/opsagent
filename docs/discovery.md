# 接口自动发现与历史基线

[English](#english) · [诊断面板与升级演练](rca-acceptance.md) · [故障知识库验收](casebook-acceptance.md) · [窄屏截图](assets/discovery-mobile.png)

当接口从平时的 120 ms 变成 800 ms 时，即使没有达到统一的 1,500 ms 告警线，OpsAgent 也可以从请求日志发现这次变化。图中是虚构数据，显式启用了模板显示。

![自动发现订单接口变慢，另两个接口正常](assets/discovery.png)

## 先离线验证

使用 v0.10.0 原生包时，在解压目录执行 `python3 scripts/check-discovery.py ./opsagent`。从源码验证时，在仓库根目录执行下方命令，需要 Go 和 Python 3。两种方式都在临时目录生成虚构日志，用真实 CLI 连续启动两次，核对同期基线、近期基线、低样本、路径脱敏和重启去重。

```bash
work=$(mktemp -d)
go build -o "$work/opsagent" ./cmd/opsagent
python3 scripts/check-discovery.py "$work/opsagent"
```

## 两种接入方式任选其一

每组命令使用独立历史库。首次运行指定一个不存在的文件，后续复用它。目录应为当前用户私有。服务名会出现在通知里，请使用非敏感名称。

### 本地 CRI 文件

Linux 和 macOS 支持。保留原有增量游标、轮转顺序与单轮追平上限，所有接口共享一次读取。默认每轮结束后等 5 秒。与固定路由和 `--outcome-map` 互斥。使用下方的 `--discovery-policy` 配置发现模式的业务码。

```bash
./opsagent monitor --live --service orders-api \
  --cri-follow --cri-file /path/to/requests.log --archive-prefix rotated- \
  --cri-discover --cri-request-message request.done --window 5m \
  --history ./discovery.db --dashboard 8787
```

混合日志的示例行如下。时间戳必须落在所分析的窗口内。省略 `--cri-request-message` 时使用标准格式，字段为 `service`、`method`、`route`、`status` 和 `duration_ms`。

```text
2026-05-04T12:03:00Z stdout F {"message":"request.done","method":"GET","path":"/orders/42","duration":800,"status":200}
```

### VictoriaLogs

仅查询有权限的实例。通过环境注入 `OPSAGENT_VICTORIALOGS_URL`（HTTPS 基础地址，可带路径前缀，不含查询参数、用户信息和 API 后缀）和可选的 `OPSAGENT_VICTORIALOGS_TOKEN`（只读 Bearer 凭据）。明文 HTTP 仅允许本机回环 IP。客户端不跟随重定向，不使用系统代理。凭据不作为命令行参数。

```bash
./opsagent monitor --live --victorialogs --service orders-api \
  --cri-request-message request.done --window 5m \
  --history ./vl.db --once --vl-backfill-days 3
```

- 默认对 `service` 做精确匹配。可用 `--vl-service-field app` 换字段。同名服务建议加 `--vl-namespace-field namespace --vl-namespace demo`。字段名必须与实例一致。
- 事件名默认匹配 `message`。采集时若已重命名为 `_msg`，加 `--vl-message-field _msg`。混合日志读取 `_time, method, path, status, duration`。不指定事件名则要求服务筛选后的全部行符合标准请求格式，读取 `_time, method, route, status, duration_ms`。耗时须为整数毫秒。当 `_msg` 包含完整 JSON 时，加 `--vl-unpack-json`。这时筛选条件必须使用外层字段，不能把 `_msg` 同时当作事件名。
- 默认只查询一个已关闭窗口，预留 1 分钟入库时间。`--vl-delay` 可设为 0 至 1 小时。上例额外请求最近 3 天相同时段，最多 4 次 GET。回查最多 7 天，仅允许单次模式。连续监控去掉 `--once --vl-backfill-days 3`，可加 `--dashboard 8787`。默认每分钟检查一次。
- 成功查询的窗口（含空窗）按历史库缓存，重复检查不再请求。失败批次整体丢弃。迟于等待期入库的数据、进程停机期间未查询的时段不会自动补齐。调整等待期或筛选条件后使用新库。更换租户或凭据权限范围也应换库。
- 每窗最多 50,000 行，额外请求一行判断超限。原始响应和转换后的批次各限 8 MiB，单行小于 16 KiB，单次请求 10 秒超时。超限或服务端报告部分结果时不判健康。上游若未声明截断，客户端无法独立证明数据完整。排查时核对保留期、字段名和平台统计。
- 使用 [VictoriaLogs 查询 API](https://docs.victoriametrics.com/victorialogs/querying/#querying-logs) 的 `GET /select/logsql/query` 与 [LogsQL 精确过滤](https://docs.victoriametrics.com/victorialogs/logsql/#exact-filter)。开发验证使用隔离的本机 VictoriaLogs v1.57.0 和虚构事件，覆盖两种事件字段、命名空间过滤和重复启动。

## 配置与验证

两个数据源都可加 `--discovery-policy ./examples/cri/discovery-policy.json`。参考[虚构订单策略](../examples/cri/discovery-policy.json)。文件必须是普通 JSON 文件，最多 64 KiB，路由限 512 个。策略内容变更后使用新历史库。方法和归一化路径共同匹配，重复配置同一路由会被拒绝。按接口设置覆盖文件默认值，文件默认值覆盖命令行，未配置项继承。

```json
{
  "business_result": {"field": "response.code", "success_codes": [0]},
  "defaults": {"slow_ms": 1000, "slow_percent": 20, "extreme_ms": 5000, "business_percent": 1},
  "routes": [{"method": "POST", "route": "/checkout/:id", "min_requests": 10, "api_p95_ms": 1500, "extreme_ms": 4000}]
}
```

- 省略 `business_result` 即关闭业务检查。成功码为 1 至 64 个互不重复的 32 位有符号整数。只支持单层字段名或一层父对象加子字段，父对象也可以是 JSON 字符串。若同一服务各接口业务码语义不同，请分开监控，不能用同一规则推断所有接口。
- `--vl-unpack-json` 让日志平台先展开 `_msg` 的请求字段，按需再展开业务码。查询仅返回时间、方法、路径、状态、耗时与指定结果码。原始报文、业务码值均不写入历史库。业务码缺失或格式不符按未知处理，不视作成功。HTTP 200 业务失败单列 `business_failed_200`，不要与 HTTP 错误简单相加。
- `discovery.query_stats` 是单轮客户端统计，记录发起查询次数、缓存窗口数、已读行数、响应体字节数、查询总耗时（毫秒，含网络与解码）和失败次数。失败前读到的行仍计入开销，但不写入统计窗口。未读取的错误响应体不计入。不能由此推断服务端扫描量或 CPU、内存开销。
- 固定回放示例为 `--once --vl-end 2026-05-04T12:05:00Z --window 30m`。要求过去的 RFC3339 整分钟，回放区间为 11:35 至 12:05 UTC，不能加 `--notify`、`--vl-delay` 或 `--ai`。此模式使用独立历史库，重复执行会读缓存。普通持续监控仍按 UTC 对齐。
- 默认策略下，请求数 1–4 时遇到单次极慢（至少 5,000 ms）或业务失败率达标只进入 `watch`。5–19 次时，慢请求（至少 1,000 ms）至少 2 次且占比至少 20% 触发 `slow_fraction`。已确认业务失败至少 2 次且达到业务比例也会告警，只有 1 次达标时仅观察。达到 `min_requests` 后使用常规 P95、5xx 和业务比例规则。所有层级都会记录极慢请求，即使 P95 正常。仅观察不触发新通知。
- 业务告警按已确认失败数除以全部请求计算，默认阈值 1%。控制台另外展示已知业务码中的失败率。调整 `min_requests` 会移动常规规则的起点。置信度仅表示样本规模，低于 5 为低、5–19 为中、20 及以上为高，和自定义告警门槛独立，不代表故障概率。

## 接口初诊

在上面的 CRI 或 VictoriaLogs 命令中加 `--discovery-rca`，同时把 `--history` 换成一个尚不存在的私有文件。默认关闭，开关状态绑定历史库。单独开启初诊只用本轮已读取的请求，不额外查询日志平台，不调用模型。模板展示仍由 `--cri-show-templates` 单独控制。

例如，用已授权的本地 CRI 文件执行一次检查。把日志路径和事件名称替换为上面配置好的值。

```bash
go build -o ./opsagent ./cmd/opsagent
work=$(mktemp -d)
./opsagent monitor --live --once --service orders-api \
  --cri-follow --cri-file /path/to/requests.log --archive-prefix rotated- \
  --cri-discover --cri-request-message request.done --window 5m \
  --discovery-rca --api-p95-ms 1500 --history "$work/discovery.db"
```

- **取样范围**　开启后每个接口、每个窗口在本机历史库保留最多三条请求摘要，分别取最慢请求、最慢的 HTTP 5xx 和最慢的已知业务失败。每条只含耗时、HTTP 状态和业务分类。相同摘要合并。未配置业务规则或无法解析时，分类为 `unknown`。摘要不能用于还原请求身份或估算错误率。
- **阅读顺序**　从 `discovery.routes[].reasons` 查看触发条件，再看 `rca.findings` 的观察事实和 `next_check`。可选的 `sample_index` 从 0 开始，引用同一接口 `rca.samples` 中的一个例子。没有对应样本时不提供索引。辅助观察可能未达到告警线。不要把最慢请求和另一条请求的业务失败拼成同一个故障。
- **结论边界**　仅为完整窗口中排在前面的最多 8 个告警或观察接口生成初诊，优先告警。`discovery.rca_omitted` 非零时表示未生成初诊的告警和观察接口数，包含超出 64 行展示上限的接口。初诊不改变告警、恢复或外发内容。`root_cause` 保持 `unknown`，`missing` 列出确认根因所缺的关联证据。

### 关联应用事件

仅在 VictoriaLogs 使用。确认 `message` 能区分请求完成事件，且请求和应用事件都带有同一顶层关联字段。将以下选项加到 VictoriaLogs 命令中，替换原有的历史库路径。开始前确认有权读取该服务的应用事件。

```bash
--discovery-rca --vl-trace-field trace_id --history ./linked.db
```

- **字段与时间**　支持 `trace_id`、`traceid`、`request_id`。必须指定 `--cri-request-message`，不能将 `_msg` 用作事件名称字段。`--vl-unpack-json` 仍从嵌套数据中提取请求指标，关联字段只取顶层。按请求结束时间倒推请求起点，两端各容忍 1 秒偏差，仍严格限制在同一服务、同一已结束窗口和配置的命名空间内。若请求日志记录的是开始时间，请先核对采集语义。
- **开销**　默认仅当前窗存在可唯一选中的告警或观察样本时，额外发出一次只读查询，排除请求完成事件。仅投影时间、标识、级别和范围字段，最多 10,000 行、2 MiB、5 秒，另探测一行或一字节判断超限。请求查询沿用原上限。带标识的请求查询失败时丢弃该批，至多回退一次普通请求查询，此时不查应用事件。历史回填不关联。所有尝试计入 `query_stats`。
- **结果**　`rca.application_events` 与 `rca.samples` 同序。`matched` 表示存在符合范围和时间约束的同键事件。`events` 为去重后计数，`errors` 和 `warnings` 统计对应的级别。相同标识、时间戳和归一化级别的事件合并，可能低估实际条数，合并量见 `duplicates`。`outside` 为同键但时间不符的行数。错误事件本身不能证明故障原因。
- **缺口**　`missing_key` 表示请求标识缺失或无效，`duplicate_key` 表示多条请求复用标识，`ambiguous_sample` 表示多条请求的摘要相同。`no_match` 表示没有找到同键事件，`incomplete_keys` 表示未匹配且有应用事件缺键，`time_mismatch` 表示同键事件均在容差外。`scope_mismatch`、`capacity`、`unavailable` 分别表示范围校验失败、超限、查询不可用。不会用不完整结果归因或清除告警。
- **覆盖率与缓存**　仅应用事件查询成功时返回 `discovery.event_coverage`。`requests` 为整窗请求数，`unique_request_keys` 为只出现一次的有效请求标识数，`shared_keys` 为其中与应用事件同键的数量，`time_aligned_keys` 还要求时间符合。`unkeyed_events` 为缺少有效标识的事件行数。关联覆盖率可用 `time_aligned_keys / requests` 计算。该统计包含未进入样本列表的请求。缓存只保留汇总与状态，不存关联标识或事件正文。重放同一窗口不自动补查，即使上次关联失败。修改关联选项或需重查时使用新历史库。

### 按证据自主补查（v0.11.0）

`--vl-investigate` 在本地按规则选择只读工具，默认关闭。只在有权查询应用事件和依赖字段的实例上使用。配置方式见上文 VictoriaLogs 小节，启用时换用独立的私有历史库。以下示例没有启用云模型、通知或端口。

```bash
go run ./cmd/opsagent monitor --live --once --victorialogs --service orders-api \
  --cri-request-message request.done --discovery-rca --vl-trace-field trace_id \
  --vl-investigate --history ./investigation.db --window 5m --api-p95-ms 1500
```

一次请求返回 502，耗时 420 ms，未触及默认慢请求线。若关联事件只有普通信息，程序停止补查。若同一请求出现警告，它会再读取依赖字段。即使同窗 Redis 内存偏高，也要看到落在该请求区间内的操作耗时或等待记录，才能报告取得请求级证据。

| 已读证据 | 接下来的动作 |
| --- | --- |
| 没有初诊样本，或所有样本的关联键均不可用 | 停止，`no_samples` 或 `no_unique_key` |
| 有唯一关联键 | 读取同一服务和窗口的应用事件，失败时停在 `events_unavailable` |
| 未找到时间对齐的事件，或匹配样本既未达到慢请求线也没有警告、错误 | 停止，`no_aligned_event` 或 `no_dependency_signal` |
| 已对齐且样本达到 `slow_ms` 或已配置的 `api_p95_ms`，或关联事件含警告、错误 | 仅读取固定依赖类型。失败时保留第一步证据，标记 `dependencies_unavailable` |
| 读到依赖字段 | 有请求内耗时或等待则为 `request_timing_found`，否则为 `no_request_timing`。两者均停止，根因保持 `unknown` |

`discovery.investigation.steps` 记录每个工具的触发原因、入选样本数与匹配数。`stop_reason` 和 `next_check` 说明在哪里停下、还需核对什么。`slow_and_event_signals` 表示整批中两类信号都存在，不能据此判断是同一条请求。实际耗时见具体样本的 `application_events[].dependencies`。重启后复用同一窗口保存的决策，实际新查询次数看 `discovery.query_stats`。空窗口、超限或主查询失败时，先检查 `discovery.state`。

除原有请求窗口读取和显式回填外，每个新窗口至多追加两次顺序 GET，所有接口共享。两次各限 5 秒、10,000 行、2 MiB。仅在本地关联请求，URL 中没有跟踪标识。依赖读取单独筛选已知种类，可能再次读到第一步出现过的记录，但不会再次累计事件数。未入选样本不会得到依赖归因。若已确定每次都要取依赖字段，可使用下方一次性合并查询的 `--vl-dependencies`。两项互斥。

仅验证控制流时，运行 `go test -count=1 -v -run '^TestVictoriaInvestigation' ./internal/app`。测试使用回环 HTTP 服务和虚构输入，无需日志平台或模型密钥。

### 依赖耗时与资源压力

在上面的事件关联命令中加 `--vl-dependencies`，使用新的私有历史库。例如在已配置数据源的环境中，先确认有权读取应用事件，再执行以下命令。

```bash
./opsagent monitor --live --once --service orders-api --victorialogs \
  --cri-request-message request.done --discovery-rca --vl-trace-field trace_id \
  --vl-dependencies --history ./dependencies.db --window 5m --api-p95-ms 1500
```

开启后，若当前窗有初诊样本且带关联字段的请求查询成功，即使样本没有可用标识，也会查询一次同窗应用事件以检查资源压力。仍沿用 5 秒、10,000 行、2 MiB 限制，不连接数据库、缓存或队列。只读取下表约定的**顶层**依赖字段，`--vl-unpack-json` 只影响请求指标。事件的 `_time` 必须表示操作结束时间。不要从日志文本中的关键词推断依赖类型。

| `dependency`（小写） | 可用字段 | 提示条件 |
| --- | --- | --- |
| `mysql`、`sql`、`db` | `duration_ms`、`wait_ms` | 单次操作或等待达到 1,000 ms |
| `redis`、`cache` | `duration_ms`、`memory_pct` | 单次操作达到 1,000 ms，或内存占比达到 90% |
| `rabbitmq`、`mq` | `duration_ms`、同一事件中的 `previous_lag` 和 `lag` | 单次操作达到 1,000 ms，或积压增长 |

仅接受十进制非负整数或对应的数字字符串。毫秒数上限 86,400,000，内存百分比上限 100，积压条数上限 2,147,483,647。缺失或格式不符的值不参与计算，实测的零值会保留。`wait_ms` 表示有记录的数据库等待，锁等待和连接池等待仍需另行区分。

- `discovery.dependency_window` 汇总同一服务窗口内的最大值。`resource_state` 仅表示内存或积压信号，不能分摊到单个请求。`ready` 表示查询完成，`unavailable` 表示缺少完整的查询结果。没有初诊时不查询，省略此对象。
- `rca.application_events[i].dependencies` 只解释对应请求样本。操作必须有唯一关联键，起止时间均在该请求的实际区间内，不能使用普通事件的 1 秒容差。时间越界、等待大于操作总时长的行记入 `excluded`，不用于请求归因。缺失或复用标识时只看窗口信息。
- `by_kind` 分别给出三类依赖。`missing` 表示无有效指标，`within_limits` 表示已观测指标未触线，`elevated` 表示至少一个指标触线。`disagreement` 列出请求与窗口信号不一致的依赖。告警和恢复仍由原发现规则决定，不会自动执行修复。
- `covered_ms` 对操作区间取并集。例如数据库调用覆盖第 0–800 ms，Redis 调用覆盖第 600–900 ms，合计覆盖 900 ms。嵌套等待不重复计时，只有等待值时保留等待证据并省略覆盖时间。剩余时间的原因未知。

离线复现可执行 `go test -count=1 -run 'Test(Dependency|RequestDependency|ReadDependency)' ./internal/app ./pkg/victorialogs`，使用本机回环和虚构事件。

### AI 复核

同时启用初诊和业务码规则后，`routes[].overlap` 会统计同一请求上慢和失败的交集。参见[交叉分析、校验原因和本地质量评估](review-quality.md)。

发现模式默认不调用模型。确认有权外发汇总数据并了解[提供方和费用限制](monitor-ai.md)后，可在上面的 CRI 或 VictoriaLogs 初诊命令中加 `--ai --ai-provider ollama-cloud --ai-budget 1`。必须保留 `--discovery-rca`。固定回放（`--vl-end`）和非零的 `--vl-backfill-days` 不能与 `--ai` 同用。

- **何时调用**　窗口须为 `ready` 且有活动告警。告警集合发生变化或上次告警仍待发送时，需先通过通知冷却检查。处理完通知后，按报告顺序选第一个符合条件的新增告警接口（冷却结束补发时根据当前告警重新选择），每次告警变化最多复核一个接口。单纯排名变化、观察和恢复均不触发。
- **调用次数**　上例的 `--ai-budget 1` 限制整个进程只请求一次。常规复核的回答未通过[指定校验](review-quality.md#模型回答为何被拒绝)且预算有余时，可对同一接口再请求一次。两次分别计入 `ai_budget`，纠正结果见 `ai_repair`。
- **哪些接口符合条件**　请求数至少为 `max(5, min_requests)`，其中 `min_requests` 取该接口的生效策略。还须有初诊样本，且证据至少支持两个不同的排查方向。可选方向包括延迟、HTTP 5xx、业务失败、关联的应用错误和依赖耗时。MySQL、Redis、RabbitMQ 的慢操作或 MySQL 的长时间等待必须与请求关联，单凭同窗指标不能选中该依赖。
- **如何读复核结果**　默认复核只提供白名单内的计数、耗时汇总和固定词表，不含业务标识、模板、时间戳、用户文本或原始样本。提示词要求从给定候选中选择，并引用支持首选的证据。通过本地校验后，查看 `discovery.routes[].rca.review` 中的首选 `primary`、备选 `alternative`、证据引用 `evidence` 和本地映射的 `next_check`。首选依赖的请求与窗口证据冲突时必须引用反证 `counter`。复核不改变告警或通知，`root_cause` 仍为 `unknown`。

- **历史参考**　在 `--discovery-rca` 下同时配置 `--casebook` 和 `--casebook-env` 可启用本地检索。桌面面板在最新窗口和事件详情中单独展示 `case_recall` 的命中信号、编号、修订和只读核查。未启用、证据不足、无匹配和旧版未记录会分别提示。只有额外启用 `--ai-case-references` 才会给模型提供临时引用与历史信号。详见[模型边界](monitor-ai.md)。

- **案例统计**　事件历史只统计筛选后各事件中列出的接口，每个接口在同一事件内计一次，不另计最近检查。假设两个接口命中案例，一个未命中，另一个证据不足，面板显示命中 2/3。若只有一个命中接口的有效引用被 AI 采用，即使它引用了多个案例，仍显示采用 1/2。证据不足、未启用、空间省略和未记录都单列。分母为零时显示「不可计算」。这些统计只描述检索与引用情况，不能衡量根因判断是否正确。

在仓库根目录运行以下离线测试。测试使用虚构数据和模拟模型响应。

```sh
go test -count=1 -run '^Test(DiscoveryAI|Casebook)' ./internal/app
node --test internal/dashboard/stream.test.js
```

### 模型选择核查工具（v0.11.0）

实时监控时，为发现模式指定新的私有历史库，配置 `--discovery-rca --ai --ai-investigate --ai-budget 2`，不能同时使用 `--ai-case-references`。除常规条件外，还需要 P95 告警和至少一项可核查信号。默认最多核查一项，再由模型复核或停止。Go 只使用已采集的数据，不追加日志查询。

查看 `ai_probe.check.scope`。HTTP 5xx 和业务失败按整个接口窗口统计，应用错误和依赖耗时只看保留的关联样本。缺失证据计入未知。零匹配的方向不能成为最终建议，有匹配也无法证明因果。详见[模型核查流程](monitor-ai.md#model-led-investigation)。

要启用[多轮核查](monitor-ai.md#bounded-rounds)，将上例的 `--ai-budget 2` 换成 `--ai-max-checks 3 --ai-budget 4`。`--ai-max-checks` 允许 1–3，默认 1。模型可提前停止或改查未用过的工具，后续核查见 `ai_probe.additional`。三项核查加最终复核最多请求四次，每次都占用进程预算，不纠错重试。

### 自动故障分析报告（v0.11.0）

发现模式加 `--discovery-rca --incident-report` 即可[本地生成报告](incident-report.md)，无需模型。`--ai-max-checks` 大于 1 时自动开启，可用 `--incident-report=false` 关闭。`ready` 窗口有告警时，顶层 `incident_report` 汇总影响、证据、局限和下一步。`route_index` 从 0 开始，对应同一记录的 `discovery.routes`。

## 如何读结果

| 检查项 | 约定 |
| --- | --- |
| 窗口 | 默认 5 分钟，支持 5、6、10、12、15、20、30、60 分钟。UTC 对齐，含起点、不含终点。每轮判断最近一个已结束的固定窗口。 |
| 归组 | 方法和规范化路径共同标识一个接口。去掉查询参数，将数字、命名参数、UUID、长十六进制和部分疑似令牌段折叠为 `:id`。启发式规则可能合并长字面量或遗漏短标识。 |
| 最低请求量 | 当前和历史窗口分别要求至少 20 条，可用 `--cri-min-requests` 调整。低于门槛时不按 P95 或 5xx 告警，改用分级规则。 |
| 历史基线 | 先取前 7 天同一 UTC 时段中至少 3 个合格窗口的 P95 中位数，否则尝试紧邻的前 7 个固定窗口。两组不混合，不纳入当前窗。缺少历史时显示 `learning`。 |
| 告警条件 | 正基线下，达到基线 2 倍且增加至少 100 ms。也可独立触发 `--api-p95-ms` 的绝对阈值或 HTTP 5xx 占比达到 1%。后两项在学习期同样有效。 |
| 持续与恢复 | 相对告警保留触发时的基线，防止长期故障拉高参照值。接口消失、仅观察、返回码未知或样本不足且未再次告警时，历史告警仍列入 `unresolved`。只有所有已告警接口都有充分恢复证据才发整体恢复。 |
| 展示与通知 | `discovery.routes` 告警优先，其次是观察列表，同组按当前 P95 降序，最多展示 64 条。`route_count` 和 `alert_count` 统计整个窗口。可选 `--notify` 和 `--cooldown`，按整组去重，外发只含服务标签、匿名 ID、汇总和时间，不含路径。 |
| 容量 | 每窗最多 512 个接口、16,384 个不同的接口与耗时组合，每接口最多 2,000 万次请求。超限显示 `capacity`，不使用残缺窗口建立基线。保留最近 7 天的对照窗口以及当前和进行中的窗口。库文件可复用空页，不保证缩小。 |

`--once` 输出一行 JSON。`discovery.state` 为 `empty`、`partial`、`catching_up`、`history_gap`、`capacity` 或 `unavailable` 时，不解除已有告警。检查 `missing`、数据源、采集延迟与日志轮转。历史缺口需要保留归档、核对完整性并启用新的历史库。服务层 `ok` 表示未触发告警，仍要看各接口是否处于学习期或低流量。控制台在本机 `http://127.0.0.1:8787` 展示最新检查和事件变更。

默认用 `r-` 加方法、空格和规范化路径的 SHA-256 前 16 个十六进制字符标识路由。ID 可被猜测。仅在确认全部路径字段均可展示时才加 `--cri-show-templates`，这会在控制台、标准输出和历史库中保留不超过 80 字节的规范化模板。不得把该开关当作通用脱敏器。

## English

[Diagnosis panel, offline tests and upgrades](rca-acceptance.md#english)

From an unpacked v0.10.0 native archive, run `python3 scripts/check-discovery.py ./opsagent` offline. For a source checkout, use the build commands above. Choose **one** source per private history file. For growing CRI logs use `--cri-follow --cri-discover`. For VictoriaLogs set `OPSAGENT_VICTORIALOGS_URL` to an authorized HTTPS base URL and optionally inject `OPSAGENT_VICTORIALOGS_TOKEN` through the environment. Use `--victorialogs` in place of all file options. Only literal loopback IPs may use HTTP. Scope by service and, if needed, an exact namespace field/value pair. Specify `--cri-request-message` for integer millisecond `duration` and `path`. Use `--vl-message-field _msg` when ingestion renamed `message`. Otherwise provide structured requests with `duration_ms` and `route`.

Each successful remote window is cached once, even when empty. Allow for ingestion delay before closing a window (default 1 minute). Late arrivals are not automatically replayed. Explicit `--once --vl-backfill-days 3` requests up to three prior daily slots in addition to the latest closed slot. Each GET is limited to 10 seconds, 50,000 rows and 8 MiB. Server-side omissions cannot always be detected.

The default 5-minute UTC windows require 20 requests per route. Compare against the median of at least three qualifying P95s in the last seven daily slots, falling back to the preceding seven windows. A relative alert requires both 2× and +100 ms. An optional absolute threshold or 1% HTTP 5xx can trigger during learning. Missing or sparse traffic cannot clear an open alert. Reports show up to 64 rows out of 512 routes per window, alerts first. Hash IDs are guessable. Enable `--cri-show-templates` only for reviewed, non-sensitive paths. Discovery makes no model calls by default.

### Local triage

Add `--discovery-rca` to either discovery command with a new private history file. This opt-in stores up to three distinct projections per route and window, selected by maximum latency overall, among 5xx responses and among confirmed business failures. Each projection holds only duration, HTTP status and business classification. Sampling adds no queries. Keep template display disabled for sensitive paths.

Up to eight current alerts or watches receive `rca` in priority order. `discovery.rca_omitted` counts active rows without a diagnosis, including those beyond the visible list. Look at `reasons` for alert triggers. Each finding explains a measurement and suggests a read-only check. Its optional zero-based `sample_index` points into that route's `rca.samples`. Counts and P95 come from the full window. `root_cause` stays `unknown`. Notification content is unchanged.

### Application event correlation

For authorized VictoriaLogs inputs with a top-level `message` request marker, add `--discovery-rca --vl-trace-field trace_id` and use a fresh private history. The join field must be a top-level `trace_id`, `traceid` or `request_id`, even when using nested JSON. The request timestamp must mark completion. A unique key must match within the request duration plus 1 second on either side, inside the same service, configured namespace and closed window.

By default, only selected, unambiguous samples trigger a single event query (5 seconds, 10,000 rows, 2 MiB). A failed tracked request read falls back to one ordinary request read without event lookup. Backfill and cached windows skip event queries. Identifiers and event bodies stay out of history, notifications and reports. Use a new history to retry a cached gap.

`rca.application_events` follows sample order. Check its state before reading counts. Repeated keys and indistinguishable samples are ambiguous. Events sharing a key, timestamp and normalized level count once. A matching error alone cannot establish the cause. Successful event reads include window-wide `discovery.event_coverage`, including requests outside the displayed samples. Divide `time_aligned_keys` by `requests` to measure coverage. Missing evidence leaves the original alert intact.

<a id="adaptive-read-only-investigation-source-builds-after-v0100"></a>

### Adaptive read-only investigation (v0.11.0)

Add `--vl-investigate` to a scoped VictoriaLogs monitor with `--discovery-rca --cri-request-message request.done --vl-trace-field trace_id` and a new private history. This opt-in rule policy is mutually exclusive with `--vl-dependencies`. It needs no model. Only use it with permission to read application events and dependency fields.

The monitor first requires an unambiguous request key on a triage sample. An aligned event unlocks a second, dependency-only projection if that sample reached either its slow threshold or a configured absolute P95 threshold, or its events contained a warning or error. Each additional GET is shared across routes and limited to 5 seconds, 10,000 rows and 2 MiB. At most two follow-ups run per new window. The second projection never increments first-stage counts. A failed second read preserves earlier evidence. Only timings within the exact request span qualify. Resource pressure alone cannot establish request timing or a root cause.

Read `discovery.investigation.steps` for trigger and sample counts, `stop_reason` for the terminal decision, and `next_check` for guidance. A combined trigger may describe different samples. On cache hits the saved decision is replayed, while `query_stats` counts actual reads. Check the window state first if the primary read failed or was empty. Run `go test -count=1 -v -run '^TestVictoriaInvestigation' ./internal/app` for the local loopback scenarios.

### Dependency evidence

Add `--vl-dependencies` to the VictoriaLogs correlation command and use a fresh private history. With triage samples and a successful tracked read, a single event query also covers windows without usable sample keys. The same time, row and byte limits apply. No direct database, cache or broker connections are opened.

Use top-level `dependency` and `duration_ms` with operation completion timestamps. Supported groups are MySQL (`mysql`, `sql`, `db`, optional `wait_ms`), Redis (`redis`, `cache`, optional `memory_pct`) and RabbitMQ (`rabbitmq`, `mq`, paired `previous_lag` and `lag`). A duration or wait of at least 1,000 ms, memory at or above 90%, or positive backlog growth signals elevated evidence. A missing measurement stays unknown.

Compare `discovery.dependency_window` with per-sample `rca.application_events[i].dependencies`. Resource readings stay window-scoped. A unique key and full containment within the actual request interval are required for timing attribution. `covered_ms` measures the union of operation intervals. A wait alone does not establish its placement. `disagreement` preserves conflicting signals. The root cause stays unconfirmed, and alerts and notifications are unchanged.

### Optional AI review

Triage with a business policy includes `routes[].overlap` when available. See [overlap, validation codes and review assessment](review-quality.md#english).

After checking [provider access and costs](monitor-ai.md#english), add `--ai` to either discovery command with `--discovery-rca`. Fixed replay (`--vl-end`) and nonzero `--vl-backfill-days` are incompatible with AI.

A `ready` window must have active alerts and a changed or pending alert set that passes notification cooldown. After handling notifications, the monitor reviews at most the first eligible newly opened alert in report order. A deferred notification uses the current active alerts when cooldown expires. It needs at least `max(5, min_requests)` requests under the effective route policy, triage samples and at least two distinct leads. These can include latency, HTTP 5xx, business failures, matched application errors, slow matched MySQL, Redis or RabbitMQ operations and slow MySQL waits. Window evidence alone cannot support a dependency lead.

Only one route is reviewed per eligible change. In standard review, an [eligible rejection](review-quality.md#english) can trigger one more call for that same route if budget remains. Both calls count toward `ai_budget`. Check `ai_repair` for the outcome. Use `--ai-budget 1` for one call per process.

With `--casebook` and `--casebook-env`, the desktop evidence panel separates historical matches from current observations and gaps. Only approved counts, timing aggregates and fixed terms reach the model by default. The extra `--ai-case-references` opt-in adds historical signal names and temporary handles for matching routes only. The prompt asks the model to choose from supplied leads and cite evidence for its primary choice. Stable identifiers, templates, timestamps, user text and raw samples stay out. Validated `discovery.routes[].rca.review` includes `primary`, `alternative`, `evidence` and a locally mapped `next_check`. Conflicting request and window signals for the primary dependency require a `counter` reference. Alerts and notifications stay unchanged and `root_cause` remains `unknown`. Run `go test -count=1 -run '^TestDiscoveryAI' ./internal/app` offline with synthetic data and mock responses.

The dashboard counts each listed route once per filtered incident, without adding the latest check. Hits are divided by completed searches (`matched` plus `no_match`). AI adoption counts hits with at least one valid citation supporting the primary choice, divided by all hits. Insufficient evidence, disabled retrieval, omitted data and missing results are shown separately. A zero denominator leaves the ratio undefined. These figures describe usage only.

<a id="model-led-checks-source-builds-after-v0100"></a>

### Model-led checks (v0.11.0)

For live discovery, use a fresh private history and add `--discovery-rca --ai --ai-investigate --ai-budget 2`. Omit `--ai-case-references`. A P95 alert and at least one checkable signal are required. By default the model can run up to one check and reassess or stop. Go uses existing observations without further source queries.

Inspect `ai_probe.check.scope`. HTTP 5xx and business failures cover the route window. Application errors and dependency timings cover only retained samples. Missing evidence stays unknown. A check with zero matches cannot support a final lead. A match cannot establish cause. See [model-led investigation](monitor-ai.md#model-led-investigation).

For [multiple checks](monitor-ai.md#bounded-rounds), replace `--ai-budget 2` above with `--ai-max-checks 3 --ai-budget 4`. The check limit accepts 1–3 and defaults to 1. The model may stop early or choose a previously unused tool. See `ai_probe.additional` for subsequent checks. Three checks plus final review use up to four calls, each consuming one process slot. No correction retries apply.

<a id="automatic-incident-reports-source-builds-after-v0100"></a>

### Automatic incident reports (v0.11.0)

Add `--discovery-rca --incident-report` to discovery for a [local report](incident-report.md) without requiring a model. A check limit above one enables reports automatically. Use `--incident-report=false` to opt out. For a `ready` window with alerts, the top-level `incident_report` summarizes impact, evidence, limits and the next check. Its zero-based `route_index` points into `discovery.routes` in the same record.

### Sparse traffic and nested logs

Use `--vl-unpack-json` to project request fields from a JSON string in `_msg`. Filter on outer fields. Add `--discovery-policy ./examples/cri/discovery-policy.json` to either input to enable integer business codes and method/template overrides. A missing code stays unknown. The failure threshold uses confirmed failures divided by all requests. The UI also shows the fraction among known codes. HTTP 200 failures are tracked separately.

Below the default 20 requests, five or more requests with at least two slow calls (≥1 s) and a slow share ≥20% can trigger an alert. Business failures require at least two confirmed failures and the configured share in this tier. Smaller samples and isolated extreme requests (≥5 s) can enter the watch list without notifying. Confidence describes volume, not probability. `query_stats` measures client costs only. Use `--once --vl-end` with an RFC3339 minute for fixed replay without notifications.
