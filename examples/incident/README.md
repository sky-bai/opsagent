# 从接口变慢查到数据库线索 · Investigate a slow API

[English](#english) · [Nginx 日志格式](https://github.com/sky-bai/opsagent/tree/v0.4.0/examples/nginx)

下面的命令在 v0.4.0 原生安装包解压目录运行。也可以在源码根目录先执行 `go build -o ./opsagent ./cmd/opsagent`。全部示例使用虚构数据，不需要账号、模型或数据库。

## 先看入口，再补证据

```sh
./opsagent diagnose --file examples/nginx/timed.jsonl \
  --service orders-api --route '/orders/:id' --duration 30m

./opsagent diagnose --file examples/nginx/timed.jsonl \
  --service orders-api --route '/orders/:id' --duration 30m \
  --end 2026-01-08T10:00:00+08:00 \
  --app-log examples/incident/app.jsonl \
  --host-file examples/incident/host.json \
  --db-snapshot examples/incident/db.json
```

第一条命令显示 P95 从 120 ms 升至 3,200 ms，当前窗 3 个请求里有 1 次 5xx。此时主机、应用日志、连接池和 SQL 证据都缺失。第二条增加了三个文件，以下是这些证据能支持的判断。

| 来源 | 样例读数 | 可以继续验证什么 |
|---|---|---|
| Linux | 1 秒内 CPU 32%，采样末内存 56% | 在更长的区间核对有没有瞬时峰值 |
| 应用事件 | 3 条窗内记录，其中 2 条连接等待超时 | 重试可能重复记录，按请求核对等待耗时 |
| 连接池 | 98/100 个连接被占用，等待 P95 为 1,450 ms | 核对事务、连接持有时间和释放路径 |
| SQL | 慢查询从 3 条升至 156 条 | 对齐请求追踪和 SQL 指纹，确认是否位于慢请求路径 |

附加文件可以单独使用或组合。追加 `--json` 查看 `report.evidence`、`report.missing` 和 `report.findings`。规则根据已读证据选择后续检查。入口平静时，补充文件仍会校验，但不一定被规则查询。前窗 P95 为零时返回统计、`report: null` 和 `skip_reason`。

## 数据契约

- **范围**　每次提供同一服务、环境和观测点的一组固定导出。Nginx 文件本身没有服务标识，`--service` 是调用方的声明。其余文件必须匹配这个标签。请求过滤只应用于 Nginx，应用日志及数据库指标按服务关联。同窗不等于同一请求。
- **时间**　两个等长窗口均含起点、不含终点。`--duration` 默认为 30 分钟，允许 1 分钟到 24 小时的整分钟。`--end` 为带时区的 RFC3339 整秒。省略时取 Nginx 最新匹配请求所在秒的下一秒。推荐指定明确的截止时间，另行检查采样、轮转、时钟和完整性。
- **应用日志**　每行一个 JSON 对象。`time` 为带时区的 RFC3339 时间，可含纳秒。`service` 为非敏感服务别名。`event` 只能是 `pool_timeout`、`upstream_error`、`consumer_error`、`other`。在应用侧显式分类，例如 Go 的 `slog.JSONHandler` 记录 `service` 和 `event` 属性即可。自由文本不会触发规则。所有行均需通过校验，窗内没有事件会报错。单独统计时只用一个窗口，省略 `--end` 会按应用日志的最新事件确定。
- **主机快照**　`--host-file` 接受下述 Linux 命令的单个输出对象。采样起止点都必须位于当前窗内。时间跨度允许 100 ms 到 1 分钟，给调度延迟留出余量。macOS 可离线重放文件。
- **数据库快照**　`--db-snapshot` 接受示例 `db.json` 的格式。`entry` 固定为 `api`，`start` 和 `minutes` 与当前窗完全一致。`signals` 只允许完整的 `db` 和/或 `sql` 指标组，不允许覆盖其他来源。程序不连接数据库。
- **输入限制**　只读本地普通文件，拒绝末级符号链接。每份日志最多 8 MiB，每行小于 16 KiB。主机和数据库快照各不超过 64 KiB。输入无效或冲突时命令以非零状态退出，不输出部分诊断。缺少补充数据时省略对应参数。

```sh
./opsagent diagnose --source app --service orders-api \
  --file examples/incident/app.jsonl --end 2026-01-08T10:00:00+08:00 --json
```

## Linux 只读采样

仅在已获授权的 Linux 主机执行。选择新文件，避免覆盖。新采样不能与历史教学日志混用。

```sh
(umask 077; set -C; ./opsagent sample-linux --service orders-api --interval 1s > host-new.json)
```

采样间隔为 100 ms 至 30 秒。工具两次读取 `/proc/stat` 的总 CPU 计数，排除 idle 和 iowait，避免重复计算 guest。内存占用按 `(MemTotal - MemAvailable) / MemTotal` 计算。两个百分比四舍五入至整数。主机级观测不代表单个进程或容器的资源用量。容器可能看到宿主机计数。

## 在本机生成脱敏副本

```sh
(umask 077; set -C; ./opsagent redact --source nginx \
  --file examples/nginx/timed.txt --route '/orders/:id' > access-safe.jsonl)
(umask 077; set -C; ./opsagent redact --source app \
  --file examples/incident/app.jsonl --service orders-api > app-safe.jsonl)
```

请使用新的输出文件并检查退出码，失败时丢弃输出。不要把输出重定向到输入文件。Nginx 只保留 UTC 时间、常规方法、状态码、耗时和固定的 `/redacted` 路径。先筛选再脱敏，重放时使用自动格式且去掉原有路由条件。应用投影仅保留 UTC 时间、服务标签和事件类型。两种投影都丢弃自由文本及额外字段。时间、服务别名和事件模式仍可能敏感，分享前需复核。只使用已授权数据，把真实文件放在仓库之外。

## English

Run the first two commands from the unpacked native archive or build from the repository root with `go build -o ./opsagent ./cmd/opsagent`. The first run reports an API P95 increase from 120 to 3,200 ms and missing evidence. The second adds a short Linux observation, two pool timeout events and a database export. Slow queries rose from 3 to 156. Compare transaction and SQL timings on the affected requests before drawing a causal conclusion. Add `--json` for machine-readable results.

All supplementary files are optional. Use a single service and environment. Nginx supplies the reference windows. Its service label is caller-assigned. Route and method filters only affect Nginx. Window boundaries are inclusive at the start and exclusive at the end. Pin `--end` for reproducibility. Each window spans `--duration`, default 30 minutes. The database export must match the current window exactly and contain only complete `db` or `sql` groups with `entry` set to `api`. No database connection is made.

Application JSON Lines require an RFC3339 `time`, matching `service` and explicit `event` of `pool_timeout`, `upstream_error`, `consumer_error` or `other`. Use `diagnose --source app` to count a single window. Free text never determines a category. Linux `sample-linux` reads host CPU and memory from procfs over a short interval. Both timestamps must be inside the current window. Use a saved sample for offline replay on macOS. The host sample does not establish utilization throughout the window.

Supply fixed regular files. Each export is limited to 8 MiB with lines under 16 KiB. Each snapshot is limited to 64 KiB. Inconsistent inputs fail the entire command. Use `redact` before sharing, write to new files and check exit status. Application output retains UTC time, service and event. Access output retains time, standard method, status and latency, replacing every path with `/redacted`. Apply the original route filter before redaction only. Review retained metadata for sensitivity. Keep all real exports outside Git.
