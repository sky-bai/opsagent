# 自动补查业务结果 / Automatic terminal evidence collection

[English](#english) · [窗口样例](../examples/fleet/notice-batch-windows.json) · [演示脚本](../examples/fleet/terminal-collector.sh) · [返回格式](fleet-terminal-evidence.md)

## 本机演示

在支持 POSIX shell 的系统上，从源码根目录运行。先检查脚本内容。此例使用虚构数据，只开启本地规则复核，无需凭据，不访问网络或发送通知。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/notice-batch-windows.json \
  --terminal-collector "$PWD/examples/fleet/terminal-collector.sh"
```

检查输出中的 `terminal_collection`。一次调用请求两个服务，只有 `api` 返回数据，所以 `status` 为 `partial`、`requested` 为 2、`returned` 为 1。`coverage` 中 `api` 标为 `returned`，`worker` 标为 `missing`。仅对 `api` 的一行样本确认了系统异常类返回码，其余错误的业务结果仍未知。

## 接口和权限

- 仅选择末窗至少一行错误且级别标注完整的服务。按错误行数降序、同数时按服务名升序取前 11 个。一次批量执行，不重试。未触发时为 `idle`。标注不全或超出预算的错误服务记为 `skipped`。
- 标准输入是一行 JSON。示例请求如下，UTC 时间表示左闭右开的末窗。脚本只接受此固定请求。正式适配器应解析并核对字段，不依赖键顺序。

```json
{"schema":1,"start":"2026-01-01T00:10:00Z","end":"2026-01-01T00:15:00Z","services":[{"service":"api","source":"app","lines":300000,"errors":7},{"service":"worker","source":"jobs","lines":300000,"errors":7}]}
```

- 标准输出只返回一个[业务结果文档](fleet-terminal-evidence.md)，时间与请求一致，只包含请求内的服务和来源。使用临时编号，不提供真实标识、日志或密钥。多条流按服务去重统计。错窗、额外服务或格式错误使整批结果无效，标为 `invalid`。进程失败、超时或超量输出记为 `unavailable`。缺失证据不能证明成功或恢复。
- 必须指定已审核、可执行的普通文件绝对路径，不能使用符号链接。程序直接执行，无命令行参数，最多 20 秒，标准输出最多 256 KiB，标准错误丢弃。只传递已设置的 `PATH`、`HOME`、`SSH_AUTH_SOCK`。子进程拥有执行账号的系统权限，使用专用只读账号并限制网络和凭据访问。
- 省略 `--incident-review` 时自动采用 `rules`。`--incident-review preview` 仅预览复核，**仍会执行显式指定的采集器**。采集器与 `--notify preview`、`--review preview`、`--terminal-evidence`、`--terminal-history` 互斥。需要完全离线时使用固定证据文件并省略采集器。

## English

From the source root on a POSIX system, inspect the fixture and run the command above. It performs one local rules-only review. Expect `terminal_collection.status=partial`, two services requested and one returned. The single sampled RPC for `api` has a fault result. No outcome is available for `worker`.

Only fully labeled final windows with errors qualify. The top 11 services by error count, breaking ties by ascending alias, share one call without retries. No eligible target means `idle`. Skipped services and missing responses remain visible in coverage.

Read one JSON line as shown above. The fixture matches those exact bytes. Real adapters should parse the fields. Return one [terminal evidence document](fleet-terminal-evidence.md#english) on stdout, using the same UTC half-open window and requested service/source pairs only. Replace identifiers with temporary aliases. Never include logs or credentials. Invalid output rejects the batch. Failure, timeout and oversized output mean evidence is unavailable.

Use a reviewed executable at an absolute path, without symlinks. The runner passes no arguments, allows 20 seconds and 256 KiB of stdout, and discards stderr. Only configured `PATH`, `HOME` and `SSH_AUTH_SOCK` are forwarded. The child retains the account’s OS permissions. Apply least privilege and restrict network and credential access.

The default incident review is `rules`. **An explicit collector still runs with `--incident-review preview`.** Do not combine it with `--review preview`, `--notify preview`, `--terminal-evidence` or `--terminal-history`. For offline playback omit the collector and use a fixed evidence file.
