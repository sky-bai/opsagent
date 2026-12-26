# 只读短采样 · Read-only samples

[English](#english)

## 离线试用

以下操作从仓库根目录执行。开发版需从源码构建，v0.3.0 尚无这些选项。若原生包已含本目录和可执行文件，从解压根目录跳过构建即可。示例数据均为虚构。

```sh
go build -o ./opsagent ./cmd/opsagent
./opsagent diagnose --source rabbitmq --service billing-consumer --file examples/sources/rabbitmq.json
./opsagent diagnose --source mysql --service orders-api --file examples/sources/mysql.json
./opsagent diagnose --source redis --service orders-api --file examples/sources/redis.json
```

队列积压从 50 增至 350 条，生产 80 条/秒，确认 50 条/秒。单项报告只分析该来源。下面把另外两份短采样与访问日志、连接池和慢查询快照放在一起。

```sh
./opsagent diagnose --file examples/nginx/timed.jsonl --service orders-api \
  --route '/orders/:id' --end 2026-01-08T10:00:00+08:00 \
  --app-log examples/incident/app.jsonl --host-file examples/incident/host.json \
  --db-snapshot examples/incident/db.json --mysql-file examples/sources/mysql.json \
  --redis-file examples/sources/redis.json --json
```

- 查看 `samples` 的原始采样起止时间和 `report.evidence` 的实际排查顺序。接口 P95 从 120 ms 升到 3200 ms。采样时有 7 个等锁事务，最长等待 4 秒。Redis 在两次读取之间命中率为 67%。需要沿同一请求核实等锁或缓存回源耗时，不能仅凭时间重合确认根因。
- 短采样可单独回放。联合排查仅接收同服务且起止都落在当前窗 `[start,end)` 内的 MySQL、Redis 文件。MySQL 事务组独立于应用连接池 `db` 和慢查询 `sql`。规则根据已有线索选择是否继续读可选组。RabbitMQ 以独立队列入口排查。
- 文件为单个 JSON 对象，至多 64 KiB，保留来源、服务标签、实际读取起止时间和整组整数指标。跨度大于 1 分钟、缺字段、重复字段、来源冲突或指定文件损坏都将报错。回放不联网，不需要密钥。标签由操作者指定，不能证明该服务独占实例。

## 明确授权后采样

仅连接已获授权的测试实例。使用原生程序和独立只读账号，通过密钥管理工具向进程注入对应环境变量，不要把密钥写进参数、仓库或报告。地址填 `host:port`，不接受连接串或 URL。默认启用 TLS 并校验服务端证书及主机名，使用系统信任库。`--plain-loopback` 仅供回环 IP 字面量的隔离试验。无系统根证书的精简镜像无法直接验证远程证书。

| 数据源 | 环境变量 | 采集边界 |
| --- | --- | --- |
| MySQL | `OPSAGENT_MYSQL_ADDR`、`OPSAGENT_MYSQL_USER`、`OPSAGENT_MYSQL_PASSWORD` | 一条固定 SELECT 汇总 [INNODB_TRX](https://dev.mysql.com/doc/refman/8.0/en/information-schema-innodb-trx-table.html)。全局 PROCESS 权限允许查看其他会话，需事先评估。基于服务器时间，秒级精度换算为毫秒。 |
| Redis | `OPSAGENT_REDIS_ADDR`，按认证方式提供 `OPSAGENT_REDIS_USER`、`OPSAGENT_REDIS_PASSWORD` | 可选 AUTH，随后两次 [INFO](https://redis.io/docs/latest/commands/info/)，默认间隔 1 秒。命中率按增量计算，零访问无结果。maxmemory 为 0 时需指定 `--memory-limit-bytes`。内存比例封顶 100%，连接数含采集连接。 |
| RabbitMQ | `OPSAGENT_RABBITMQ_ADDR`、`OPSAGENT_RABBITMQ_USER`、`OPSAGENT_RABBITMQ_PASSWORD`、`OPSAGENT_RABBITMQ_QUEUE`、可选 `OPSAGENT_RABBITMQ_VHOST`（默认 `/`） | 使用[管理 HTTP API](https://www.rabbitmq.com/docs/http-api-reference) 端口，两次 GET 同一队列，默认间隔 10 秒。仅适用于手动确认，必须都有 publish 和 ack 计数。积压含待投递与未确认消息。按实际间隔将速率四舍五入到整数。 |

下列命令按需要选一条，使用新的输出文件。命令失败请丢弃空文件。服务标签、时间和统计数字可能敏感。

```sh
umask 077
./opsagent sample --live --source mysql --service orders-api > mysql-sample.json
./opsagent sample --live --source redis --service orders-api --interval 2s > redis-sample.json
./opsagent sample --live --source rabbitmq --service billing-consumer --interval 10s > queue-sample.json
```

将文件交给上面的 `diagnose --source` 命令即可回放。请勿将今天的采样拼入历史教学日志。Redis 和 RabbitMQ 的间隔范围为 100ms 至 30s，RabbitMQ 应长于[统计刷新周期](https://www.rabbitmq.com/docs/monitoring)。缺少所需计数、计数回退或读取失败时不输出部分指标。消息过期、重新入队和非手动确认都会影响解释。两个采样点之间发生的重置不一定能检测到。

## English

Build the development CLI from the repository root and run the [offline examples](#离线试用) above. Skip the build if the archive already includes these files. The released v0.3.0 CLI predates these options. All fixtures are fictional. Standalone reports read just one file. The queue grows from 50 to 350 messages. In the joined example, API P95 rises from 120 to 3200 ms. The MySQL sample shows seven waiters and a four-second maximum wait. Redis hit rate is 67%. Verify the affected requests before assigning a cause.

`diagnose` never contacts these services. A short sample is a single JSON object up to 64 KiB with the declared service, source, actual read bounds and complete integer metrics. Both endpoints must fall in the current access-log window, including its start and excluding its end. The `samples` field preserves each interval, while `report.evidence` lists only the checks selected by the rules. Instance-wide measurements may include other applications. MySQL transaction data is separate from application pool and SQL statistics. RabbitMQ uses a standalone queue report.

For authorized tests only, use the native CLI and inject the variables in the table above via a secret manager. Use a dedicated least-privilege account, a `host:port` address and trusted server certificates. TLS verification uses system roots. Only literal loopback IPs accept `--plain-loopback`. Choose one `sample --live` command above and use a fresh, private output file. Discard it on failure. Labels, timestamps and aggregates may be sensitive. No model is involved.

- MySQL runs one aggregate query over INNODB_TRX. The required global PROCESS privilege exposes other sessions. Durations have second resolution, expressed in milliseconds.
- Redis uses optional AUTH and two INFO replies one second apart by default. No lookups means no sample. Supply `--memory-limit-bytes` if maxmemory is zero. Memory is capped at 100%. Client count includes the sampler.
- RabbitMQ uses two management API GETs ten seconds apart by default. Use manual acknowledgement queues with both publish and ack counters present. Lag includes ready and unacknowledged deliveries. Rates are rounded to whole messages per second. Expiry and requeues affect interpretation.
- Both two-read intervals accept 100ms–30s. Allow more than the broker's statistics refresh period. Missing counters and observed rollbacks fail the sample. Two observations cannot detect every reset.
