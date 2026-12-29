# 拆分未分类错误 / Refine unclassified errors

[English](#english) · [VictoriaLogs 采集](fleet-investigate-victorialogs.md) · [事件调查](fleet-investigate.md)

## 离线查看计划

将以下虚构配置保存到 `clusters.json`，在仓库根目录执行 `go run ./cmd/opsagent fleet collect --config clusters.json --mode plan`。预览只生成 LogsQL 表达式和时间范围，不请求日志平台或模型。

```json
{
  "schema": 1,
  "end": "2026-01-01T00:15:00Z",
  "minutes": 5,
  "windows": 3,
  "sources": [
    {
      "source": "edge",
      "profile": "LAB",
      "services": ["api", "worker"],
      "classify_errors": true,
      "clusters": true
    }
  ]
}
```

`clusters` 只支持 `classify_errors: true`，不可再配置 `patterns` 或 `pattern_field`。每个服务占 14 个指纹组合。总上限为 1,024 个组合，因此一次最多覆盖 73 个全部开启扩展分类的服务与来源组合。服务别名和命名空间仍需事先批准。匹配开销和查询长度会增加，请先在小范围试用并核对网关的请求长度限制。查询失败、超时或被截断时不生成部分结果。

## 统计和解释

平台对每条错误日志按下表从上到下匹配，忽略大小写，仅归入首个命中的类别。原先的四类优先级不变，新增的九类仅拆分原来的 `other`。同一行中的多个线索不重复计数。匹配词仅用于解释条件，实际表达式见源码目录中的 `pkg/victorialogs/clusters.go`。

| 类别 | 示例线索 |
| --- | --- |
| `cancelled` | 上下文取消、客户端取消 |
| `timeout` | 超过期限、等待超时 |
| `connection` | 连接拒绝、连接重置、管道断开 |
| `panic` | 运行时错误 |
| `db_lock` | 死锁、等待锁 |
| `pool` | 连接池耗尽、连接数过多 |
| `cache` | Redis、Memcache、缓存 |
| `queue` | RabbitMQ、Kafka、AMQP、消息队列 |
| `resource` | 内存不足、磁盘空间不足、文件描述符耗尽 |
| `validation` | 参数错误、校验失败 |
| `not_found` | 没有记录、对象不存在 |
| `auth` | 访问拒绝、鉴权失败、无权限 |
| `upstream` | 网关、上游、RPC 错误 |
| `other` | 剩余未命中错误 |

例如 `Redis timeout` 归入 `timeout`，`redis: not found` 归入 `cache`。这套规则按固定文字特征聚合，不训练模型。某个错误行提到组件名称不能证明该组件发生故障，也不能据此静音、判断业务失败或确定根因。分类升级会改变 `other` 的含义，比较趋势前要用同一套规则回放两侧窗口，避免把口径变化误判为恢复。

每服务每窗口从平台只取服务别名、总行数、可识别等级行数、错误总行数与 `p0` 至 `p12` 十三个条件计数。`other` 在本地由错误总行数扣除这十三项得到。服务未返回时保留缺窗。不得将每个指纹复用的总行数累加。原始消息仅用于平台内部的条件匹配，响应解析拒绝未声明的字段、重复服务、缺失计数或超出错误总数的分项。

## SDK

- `PatternConfig.ClusterQuery` 与 `PatternConfig.ParseClusters` 供授权的离线导出工具配套使用。必须绑定同一配置、窗口与查询编号，在解析前确认响应成功且完整。`ReadClusters` 用于直接读取单个已结束的窗口。
- `ClusterFilter(alias)` 只生成一类消息的匹配条件，包含排除所有更高优先级类别的条件。调用方须另外限定同一来源、服务、命名空间、窗口和错误等级。该函数不接收自定义正则。
- `go test -count=1 ./pkg/victorialogs -run TestCluster` 运行合成分类与本地回环传输测试。

## English

Enable both `classify_errors` and `clusters` in a source. Omit custom patterns and the pattern field. Preview the sample locally with `go run ./cmd/opsagent fleet collect --config clusters.json --mode plan`. A source-service pair consumes fourteen slots, including the remainder. Check URI limits and query cost on small scopes.

The platform applies the first matching category in table order. The original four signals retain precedence. Nine additional categories refine the old remainder. Changing this definition can change apparent recovery, so replay comparable windows with the same rules. Counts show message clues only. They cannot establish a failed request or prove causality.

The grouped response contains an approved service alias, exposure counts, error total and thirteen disjoint counters. The client subtracts their sum from the error total to obtain `other`. Missing services stay unobserved. The query inspects messages on the server without returning message text. The strict parser rejects extra fields and inconsistent totals. Match `ClusterQuery` to `ParseClusters` with the exact same configuration and window. Verify transport completeness before parsing. Use `ReadClusters` for direct reads. When using `ClusterFilter` for a single category, apply the same time, service, namespace and severity constraints separately.
