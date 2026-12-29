# 按需只读补查 / On-demand evidence

[English](#english) · [错误分类](fleet-investigate-clusters.md) · [请求关联](fleet-investigate-requests.md) · [父子跨度](fleet-investigate-spans.md) · [调查预算](fleet-investigate-tools.md)

## 先试离线回放

下列测试仅用虚构数据和本机回环服务，覆盖成功链路、跨窗拒绝、缺失父字段、模型停止与无效选择。最后一行只输出聚合查询计划。

```sh
go test -count=1 ./internal/app -run 'Test(FleetProbe|ProbeConditionalPlanning|ProbeConfigurationBoundaries)'
go run ./cmd/opsagent fleet collect --mode plan --config examples/fleet/collect-clusters.json
```

## 在获准的环境中使用

以[虚构配置](../examples/fleet/collect-clusters.json)为起点。按[采集说明](fleet-investigate-victorialogs.md)配置本机环境中的端点及可选令牌，替换时间、来源和服务白名单。以下示例使用受保护的本地路径和已核实的输入。采集与规则补查会读取日志平台。模型预览不联网。

```sh
umask 077
go run ./cmd/opsagent fleet collect --mode read --config "$CONFIG" > "$EXPORT" &&
go run ./cmd/opsagent fleet investigate --file "$EXPORT"
# Select one ID from cases[].id and set CASE_ID locally.
go run ./cmd/opsagent fleet investigate --file "$EXPORT" --case "$CASE_ID" \
  --probe-config "$CONFIG" --review preview
go run ./cmd/opsagent fleet investigate --file "$EXPORT" --case "$CASE_ID" \
  --probe-config "$CONFIG" --review rules --format markdown
```

默认不启用补查。启用时要求同一采样间隔、同一导出结束时刻、范围内的目标服务和 `clusters: true`。只查选定事件**最近一个出现错误的窗口**，时长 1 至 5 分钟，范围为左闭右开。已有证据或人工标注的同一事件不接受补查，避免混合证据。补查和通知互斥。配置必须由可信操作者提供，保留同一套字段映射。时间和别名校验无法认证数据来源。

显式付费调查需将最后一行的 `--review rules` 换为 `--review ollama-cloud --review-dir "$CLAIMS" --budget 3`。先建立仅本人可用的登记目录，按[工具说明](fleet-investigate-tools.md)配置凭据。一次最多三轮选择、三次数据读取和 90 秒。模型只能看到固定说明、计数和候选名。它不能生成查询、修改参数或向钉钉发消息。只剩基线时本地执行，`local_baseline` 为 true 表示该步没有额外付费。已登记事件不因更换调查模式而再次付费。

## 工具可用性如何改变

1. 开始时可以选 `requests`、`baseline`、有记录时的 `history`，或停止。选择 `requests` 之后才读取目标服务该指纹下的错误行。最多抽取 32 行，第 33 行只用于截断检测。无可用追踪编号则停止外部查询。若行数与导出的预期不一致且不满足截断条件，拒绝用它补齐报告。
2. 在相同来源、服务和时间窗内，用第一步的编号核对入口结果。上限 128 行，超限整批拒绝。相同编号可能含多次尝试，冲突时保留未知或缺口。没有独立全量分母，失败率始终为空。
3. 有可信入口匹配后才开放 `dependencies`。当它被选中时，查询同一来源和命名空间内获准的服务，最多 256 行。只有显式根节点、同追踪编号且父子关系完整时才连边。模型可以提前停止。没有父子记录不代表没有下游调用。跨日志来源的拼接不在当前范围内。

`probe` 给出窗口结束时间、读取次数、样本行数、是否截断、独立追踪数、请求和调用链缺口。`not_selected` 表示没有执行，`no_trace` 表示未取得可用追踪编号，`no_entry` 表示没有可归属的入口，`requests` 表示已取得入口，`no_chain` 表示未能还原调用，`linked` 表示已还原至少一条边，`unavailable` 表示查询或校验失败。即使补查失败仍保留本地报告，自动化应检查此状态。样本不保证随机。不能把跨事件计数直接相加。

## 数据源字段与可信网关

直接模式采用 [VictoriaLogs 配置](fleet-investigate-victorialogs.md)中的来源范围。三种读取都只接收逐行 JSON，要求带时区的 `_time` 和字符串字段。`trace_id` 或 `traceid` 必须是长度 8–128 的有效标识，两者同时有值时必须一致。

| 读取 | 其他字段 | 约定 |
| --- | --- | --- |
| errors | 无 | 只投影时间和追踪字段 |
| requests | `entry_route`、`entry_outcome` | 仅限已批准的接口别名。结果为 `success`、`failure` 或 `unknown`，不能仅凭 HTTP 200 填成功 |
| dependencies | 服务字段、`span_id`、`parent_span_id`、`span_status` | 明确的根标为 `root`，缺父字段不算根。状态为 `ok`、`failed`、`unknown` |

如平台字段不同，可在命令中加入 `--probe-collector /absolute/path/to/trusted-program`。只接受操作者显式指定的可信可执行普通文件，按次执行，不使用 shell。进程只能继承 PATH、HOME 和 SSH_AUTH_SOCK，但仍有本机用户权限。请独立审查该程序。标准输入是一行 JSON，包含 `source`、`kind`、`start`、`end`、`limit` 和 `query`。网关必须把这些值与自己的来源白名单核对，只执行批准的只读投影，不能把输入拼成 shell 命令。直接查询或网关的后续查询会包含关联编号，须限制日志平台和代理访问日志对查询字符串的记录。

使用 `GET /select/logsql/query`，要求 `allow_partial_response=0`。传输失败、部分结果、超时或异常字段应非零退出。完整结果按上表写入标准输出，每行以换行符结束。空输出表示无记录。上限 256 KiB，每行不超过 4 KiB。单次网关上限 20 秒。查询和返回的关联编号仅在受控环境内存中处理，禁止写入文件、命令行、审计、模型或群消息。请在测试数据中用合成别名验证实际字段映射。

## English

Run the offline commands above for a loopback test and a query plan. With an approved endpoint, collect a clustered export and select one incident with no existing attachment. Use the same configuration and `--probe-config` for the investigation. Preview performs no reads. Rules may read the log platform. Explicit cloud mode requires a durable claim directory and a separate model budget. Never combine probing and notification.

Only the latest error window of the selected incident is eligible, at most five minutes. An entry check samples up to 32 error rows and reads up to 128 matching entry observations. Only a verified match unlocks up to 256 span rows from approved peers in that same source. The model can stop. It receives anonymous counts and fixed choices. The local program constructs queries and enforces a maximum of three reads, three decisions and a shared 90-second deadline. Inspect `probe.status` even on successful exit. Missing evidence stays unknown. A sample cannot establish a fleet-wide failure rate.

Direct reads expect the fields in the table. Explicit roots use the literal `root`. Missing parents cannot establish a root. A trusted absolute executable supplied via `--probe-collector` may adapt field names. It receives the fixed source, query kind, window, limit and LogsQL on stdin and returns complete, newline-terminated NDJSON on stdout. It must validate the scope and reject partial transport, oversize or failed results. Treat trace-bearing queries and responses as private in-memory data. Do not log request URLs or persist identifiers. An executable runs with the operator's permissions.
