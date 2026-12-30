# 从 VictoriaLogs 聚合故障指纹 / VictoriaLogs pattern counts

[按需只读补查 / On-demand evidence](fleet-investigate-probe.md) · [错误分类 / Clustering](fleet-investigate-clusters.md)

[事件调查](fleet-investigate.md) · [指纹和恢复](fleet-investigate-episodes.md) · [English](#english)

## 从源码采集

先看[虚构配置](../examples/fleet/collect.json)，再运行离线查询计划。命令只输出限定范围的查询与窗口编号。无需密钥，样例时间固定。

```sh
go run ./cmd/opsagent fleet collect --mode plan --config examples/fleet/collect.json
```

授权环境可把配置复制到仓库以外，改成已结束的观察时间和许可范围内的服务。一个来源使用一个 `profile`，仅允许大写英文字母开头，后接大写字母、数字或下划线，总长 1–32。示例 `LAB` 只从进程环境读 `OPSAGENT_VL_LAB_URL` 和可选的 `OPSAGENT_VL_LAB_TOKEN`。CLI 配置不得指定端点或密钥。请保护配置和查询计划中的服务别名。以下命令直接查询，输出只供本地调查使用。

```sh
umask 077
go run ./cmd/opsagent fleet collect --mode read --config "$CONFIG" > "$EXPORT" &&
go run ./cmd/opsagent fleet investigate --file "$EXPORT" --notify preview --format markdown
```

每次限定 1–8 个唯一来源、1–12 窗、每窗 1–60 分钟。按来源和时间顺序串行读取，总计最多 24 次，整体上限 90 秒。最多 1,024 个来源、服务与指纹组合。任一请求失败、结果不完整或整批没有观测时退出，不输出部分事件文件。缺少某个服务时保留缺口，不补零。采集对象是日志窗口，可通过按需补查关联入口和调用，人工确认须另行提供。请保留固定起点和分类规则，在滚动窗口场景先拼接在途事件历史，再考虑通知或付费。

**没有模式字段时**，可像样例一样设置 `classify_errors: true`。这与显式模式字段互斥。固定条件只在日志平台内匹配错误行的消息，依次识别上下文或客户端取消、超时、连接异常、运行时异常，剩余归入 `other`。按首个命中计数，避免一行重复触发。分类只表示文字特征，不能据此自动静音或确定业务根因。此选项增加平台匹配工作量，请先用小窗口。原文和具体匹配内容不随响应返回。

## 已有受控只读入口时

按 `plan` 输出的顺序执行下述 GET 请求。对每项保留 `id` 和经检查的完整聚合响应体，组成 JSON 数组。每项格式为 `{"id":"计划中的完整编号","complete":true,"body":"逐行 JSON 的转义字符串"}`。只有成功完成且通过传输检查时才设为 true，完整空响应使用空字符串。计划编号绑定配置、查询和窗口，可以识别错序和过期结果。它不提供来源认证，必须信任导出程序并保护文件。离线导入不需要端点或令牌。

```sh
go run ./cmd/opsagent fleet collect --mode import --config "$CONFIG" --responses "$RESULTS" > "$EXPORT"
```

## 查询与字段语义

`victorialogs.PatternConfig` 描述一个来源。下例是虚构的 SDK 配置片段，使用日志平台已有的低基数字段。只允许使用事先批准的别名。

```json
{
  "source": "edge",
  "endpoint": "https://logs.example.invalid",
  "services": ["api", "worker"],
  "service_field": "service.name",
  "level_field": "severity",
  "namespace_field": "ns",
  "namespace": "lab",
  "pattern_field": "fault_class",
  "patterns": ["slow", "busy"]
}
```

- `source` 仅用于标识导出来源。服务字段默认 `service`，级别字段默认 `level`。每次限定 1 至 256 个服务别名。命名空间字段和取值可选，必须成对填写。服务与命名空间均精确匹配。
- `pattern_field` 与 `patterns` 一起省略，或指定一个模式字段和 1 至 32 个不同的模式别名。别名区分大小写。保留 `other` 汇总所有未命中的错误行。未配模式且没有启用固定分类时，全部错误归入 `other`，此时无法区分同服务的不同故障。采集端应预先生成互斥且稳定的分类，禁止在这里使用用户标识、请求编号、路径或自由文本。
- 每个来源每个窗口只查一次。查询先限定服务和命名空间，再按服务聚合。只返回服务字段、`lines`、`labeled`、`errors` 和按配置顺序编号的条件计数 `p0`、`p1` 等。示例中的 `p0` 是同时满足错误级别和 `fault_class=slow` 的行数。服务总行数与已识别级别的行数在各个模式间共享。不要把同一服务各模式的总行数相加。
- 级别按完整值匹配，忽略大小写。错误包括 `err`、`error`、`fatal`、`panic`、`dpanic`、`critical`。另识别 `trace`、`debug`、`info`、`notice`、`warn`、`warning`。其他级别只计入总行数，不提供恢复证据。错误行数无法推导业务失败请求数。
- `Read(ctx, start, end)` 读取已结束的整分钟窗口 `[start, end)`，跨度 1 至 60 分钟，结束时刻属于下一窗。一个服务未返回记录时保留缺口。一个服务已有记录且某模式计数为零时保留零值。别名及模式顺序应在各窗口间保持一致。
- 使用 HTTPS，仅字面回环 IP 可通过 HTTP 连接。凭据只通过 SDK 的 `Token` 字段在内存中传入。拒绝跳转、部分响应、重复服务、未知列、重复键和矛盾计数。整批失败时不使用已解析的前缀。请求超时 10 秒，响应上限 8 MiB，单行小于 16 KiB。

## 受控采集端

已获授权的采集端可在内存中使用 `Query(start, end)` 生成同一条 LogsQL，再用同一配置的 `Parse(body)` 验证完整的逐行 JSON 响应。两者允许省略端点。查询表达式本身不含时间范围。通过 `GET /select/logsql/query` 同时传入 `query`、UTC RFC3339 格式的 `start` 和 `end`、`timeout=10s`、`allow_partial_response=0` 和 `limit=服务数加一`。在解析前核对响应状态、部分响应标志、超时、字节限制与完整性。单独的响应体无法证明其时间范围、过滤条件或传输是否完整。

## English

Run `fleet collect --mode plan` with the linked example for an offline preview. The CLI reads the URL and optional bearer token together from `OPSAGENT_VL_<PROFILE>_URL` and `OPSAGENT_VL_<PROFILE>_TOKEN` only in explicit `read` mode. CLI files cannot supply endpoints. Serial reads cover up to eight sources, twelve completed windows and 24 total queries in 90 seconds. Feed the resulting schema 1 export to `fleet investigate`. Keep active incident history across rolling exports. Supply business evidence separately.

For a trusted gateway, `import` takes an ordered array of objects containing the exact plan `id`, `complete: true` and the complete NDJSON response as a string in `body`. IDs match query scopes and time bounds. They do not authenticate the exporter. No credentials are needed for plan or import.

Enable `classify_errors` instead of a pattern field to count the first matching message signal on the server, in order of cancellation, timeout, connection failure and runtime error. Only counters leave the server. These hints cannot establish cause or justify automatic suppression.

Set one source alias, an explicit list of 1–256 service aliases and optional namespace scope. Each completed 1–60 minute interval uses one service-grouped query with an inclusive start and exclusive end. The default fields are `service` and `level`. Provide a low-cardinality pattern field and 1–32 approved labels together. Conditional counts correspond to those labels in order. Unmatched errors go to `other`, including all errors when classification is disabled. Missing services remain unobserved. Unknown levels count only towards service volume. Error rows cannot establish business outcomes.

Use `Read` for direct access. For an authorized offline exporter, preserve the exact configuration, time bounds and label order between `Query` and `Parse`. Supply the time bounds separately as HTTP parameters and reject partial or failed responses before parsing. The adapter rejects unexpected data, duplicate keys, repeated services and inconsistent totals. Limit reads to 10 seconds and 8 MiB with rows under 16 KiB. Keep secrets out of files and queries. Never use raw identifiers as aliases.
