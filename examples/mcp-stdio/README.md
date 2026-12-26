# Read-only MCP server · 只读 MCP 服务端

This example runs a **real stdio subprocess** against fictional metrics only. A separate Go client starts the trusted executable, discovers the tools, calls one and closes the session. No port, account, local model, cloud access or client configuration is needed. The only inputs are built-in fixtures.

## Run

Use Go 1.25+ for this independent module. The [official MCP Go SDK v1.9.1](https://github.com/modelcontextprotocol/go-sdk/tree/v1.9.1) has a [higher minimum Go version](https://github.com/modelcontextprotocol/go-sdk/blob/v1.9.1/go.mod) than the OpsAgent core. The first build downloads module dependencies. From the repository root on macOS or Linux run

```sh
cd examples/mcp-stdio
go build -o ./opsagent-mcp ./server
go run ./client
go run ./client -tool get_api_metric -metric p95_ms
go run ./client -tool get_slow_sql_metric -metric count
go run ./client -probe
go test ./...
```

The default client starts `./opsagent-mcp -case slow`. Only point `-server` at an executable you trust. For a separate MCP host, select the **absolute path** to the compiled server and pass `-case slow` as two arguments. The server waits for newline-delimited messages on stdin. Only protocol output goes to stdout. See [stdio transport](https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/stdio).

## What is exposed

At startup [server/main.go](server/main.go) uses the OpsAgent SDK to validate and diagnose [slow.json](../slow.json) or [missing.json](../missing.json) once. All calls in that process see the same immutable report. Each valid call takes one `metric` string. A single allowlist supplies both the schema and the handler.

| Tool | Allowed metrics | Sample from slow |
| --- | --- | --- |
| `get_api_metric` | `requests`, `errors_5xx`, `p95_ms` | Request P95 3,200 ms |
| `get_pool_metric` | `in_use`, `capacity`, `wait_ms` | Acquisition P95 1,450 ms |
| `get_slow_sql_metric` | `count`, `max_ms` | 156 slow queries |

Success returns the service, display window, metric, integer value and unit in `structuredContent`, with equivalent JSON text for other clients. The client prints the negotiated version and tool list before the observation. It never chooses a database or executes SQL. There is no ability to select a file, service, tenant or time window in tool arguments.

## Verify the boundary

- `go run ./client -probe` first makes a valid call, then adds a fictional service override in the same session. Exit zero means the valid call succeeded and the second call was refused without structured data.
- `go run ./client -case missing` and `go run ./client -metric requests` deliberately fail with nonzero exit codes. A missing observation cannot be reported as zero.
- [Client tests](client/main_test.go) build and launch a real child process. They check all eight metrics, unknown tools, wrong types, repeated keys, extra scope, and recovery after rejected calls. [Handler tests](server/main_test.go) distinguish zero, absence and cancellation.

This is a fixture-only teaching example with a 64 KiB line bound. `readOnlyHint` advertises intent. The actual constraints come from the fixed data source, strict input validation and single-metric projection. Production identity, authorization and live collection are outside this example. The module's dependencies and binaries are separate from the core CLI release.

**中文速读**　先编译服务端，再启动示例客户端。客户端负责拉起子进程和关闭会话。启动时绑定一份虚构快照，工具调用只能选择一个允许的指标。`-probe` 用前后两次调用检查能否越过服务范围。可对照[进程内协议演练](../sdk-client/mcpwalk)阅读真实传输过程。
