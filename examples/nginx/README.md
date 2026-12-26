# Nginx 访问日志 · Nginx access logs

[English](#english) · [解析器与边界测试](../../pkg/nginxlog) · [命令入口](../../internal/app/diagnose_nginx.go)

v0.3.0 原生安装包已包含 `diagnose` 和示例。解压后跳过构建命令，或用 Go 1.22+ 从源码构建。[可继续关联应用事件与主机快照](../incident)。两个文件是同一组虚构请求的不同表示，请分开运行。

```sh
go build -o ./opsagent ./cmd/opsagent
./opsagent diagnose --source nginx --file examples/nginx/timed.jsonl \
  --service orders-api --method GET --route '/orders/:id' --duration 30m

./opsagent diagnose --source nginx --file examples/nginx/timed.txt \
  --service orders-api --method GET --route '/orders/:id' --duration 30m \
  --end 2026-01-08T10:00:00+08:00 --json
```

7 行中排除 1 条健康检查和 1 条窗外记录。两种格式会得到相同的汇总。时间统一为 UTC，示例表格用原始时区展示。

| 窗口（UTC+8） | 请求 | 5xx | P95 |
|---|---:|---:|---:|
| [09:00, 09:30) | 2 | 0 | 120 ms |
| [09:30, 10:00) | 3 | 1 | 3,200 ms |

当前窗口的错误率是 1/3。每个窗口只有几条请求，P95 恰好为最大值，样例只用于验证计算。访问日志可以说明入口延迟和错误率的变化，不能确认数据库、主机或上游服务导致了故障。`report.missing` 列出排查路径还缺哪些证据。

## 选择导出格式

只读取已获授权的本地固定副本。单个文件只包含同一服务、环境和观测点的数据。请先移除敏感字段，在仓库外保存，勿把原始日志粘贴到 Issue。此命令只读文件，不跟踪新增记录，不连接模型或后端。报告显示用户指定的服务名和聚合指标，不输出文件名、请求路径、查询参数或原始记录。

优先选择第一种投影。以下是可放在 Nginx `http` 上下文的格式定义示例，供日志维护人核对。通过 `access_log` 指定其中一个格式名。工具不会修改服务器配置。

```nginx
log_format ops escape=json '{"time_iso8601":"$time_iso8601","request_method":"$request_method","uri":"$uri","status":$status,"request_time":$request_time}';
log_format timed '$remote_addr - $remote_user [$time_local] "$request" $status $body_bytes_sent "$http_referer" "$http_user_agent" $request_time';
```

- `--format auto` 按首行选择 `json` 或 `combined`，整份导出使用同一种格式。默认 combined 缺少耗时，需在末尾追加以秒为单位的 `$request_time`。上游耗时和整个请求耗时含义不同。参见 [Nginx 日志模块](https://nginx.org/en/docs/http/ngx_http_log_module.html#log_format)。
- JSON 每行一个扁平对象。`status` 和 `request_time` 接受数值或十进制字符串。耗时为 0 至 86,400 秒，最多三位小数。`$uri` 是当前规范化路径，重写时可能与 `$request` 中的原始路径不同。请确认两窗使用相同口径。文本格式可能包含 IP、查询参数、来源页和客户端标识。
- `--service` 是报告标签，默认 `nginx`，不用于筛选服务。`--method` 为大写方法。`--route` 按完整路径匹配，`:id` 匹配任意单个非空段，忽略查询串。不指定过滤条件时统计所有请求。避免混合延迟特征不同的接口。
- `--duration` 指每个窗口的宽度，默认为 30 分钟，接受 1 分钟至 24 小时的整分钟。`--end` 为带时区的 RFC3339 整秒，默认取最新匹配请求所在秒的下一秒。两窗口均含起点、不含终点。乱序记录也会按时间归入对应窗口。P95 取升序第 `ceil(0.95 × n)` 项。
- 使用不超过 8 MiB 的普通文件，每行小于 16 KiB。拒绝符号链接、损坏记录、格式混用、任一窗口无匹配请求等。过滤前先校验记录。前窗 P95 为 0 时只返回两窗统计，`report` 为 `null` 并带 `skip_reason`。程序无法判断导出有无采样、轮转丢失或重复，请对照独立计数核实完整性。

## English

Build from source with Go 1.22+ or skip the build step in an unpacked v0.3.0 native archive. See the [multi-source example](../incident#english). Use one authorized, sanitized, frozen export per service and observation point. Keep exports out of Git. No tailing, model calls or remote collection. The service label appears in the report. Raw lines and paths do not.

Use either JSON Lines or Nginx combined **with a trailing request time in seconds**. The two `log_format` definitions above describe the accepted projections. Standard combined lacks timing. With rewrites, `$uri` and the original requested path can differ. Check that both windows use the same convention. `--service` only labels the report. `--method` and `--route` select requests. A placeholder such as `:id` matches one nonempty segment. Without filters all routes and methods are aggregated.

Each window spans `--duration` (default 30m, whole minutes from 1m to 24h). The exclusive end defaults to one second after the latest matching timestamp. Set `--end` explicitly for repeatable cutoffs. The samples yield 2 then 3 requests, 0 then 1 server error, and a nearest-rank P95 of 120 then 3,200 ms. These tiny samples demonstrate arithmetic only. Check sampling, rotation, duplicates and independent counts before interpreting changes.

Use a regular file up to 8 MiB with lines under 16 KiB. Bad records or empty windows fail the entire run. When the previous P95 is zero, inspect the aggregates and `skip_reason`. The report is null. Missing host, application log, database and SQL evidence must be collected separately before attributing a cause.
