# MCP client walkthrough · MCP 客户端离线演练

Inspect a single read-only tool call using the [2026-07-28 Model Context Protocol](https://modelcontextprotocol.io/specification/2026-07-28). The client and a fixed lab peer exchange serialized JSON-RPC 2.0 messages in one Go process. This example cannot accept external requests. It runs without a model, credentials, stdio server or network service.

From `examples/sdk-client`, use Go 1.22 or newer.

```sh
go run ./mcpwalk
go run ./mcpwalk -json
go run ./mcpwalk -case unknown
go run ./mcpwalk -case invalid
go run ./mcpwalk -case missing
go test ./mcpwalk
```

### Follow one call

1. [main.go](main.go) chooses to call `server/discover` first and checks the version and `tools` capability. Every request carries metadata. The [lifecycle](https://modelcontextprotocol.io/specification/2026-07-28/basic/lifecycle) differs from the older `initialize` handshake.
2. `tools/list` advertises `get_pool_metric` and its input schema. The client checks for the requested metric before calling. A missing capability, unexpected ID or missing definition stops the exercise.
3. `tools/call` asks for `wait_ms`. [lab.go](lab.go) restricts arguments to one enumerated metric. It uses the OpsAgent SDK to diagnose a fixed fictional snapshot and extracts only the requested pool value. In [slow.json](../../slow.json) the acquisition P95 is 1,450 ms. A client cannot supply a path, service or SQL statement.

`-json` prints a **transcript** of three separate requests and three replies in order. The array is for inspection, not a JSON-RPC batch. The lab supports a single page and complete results only. It checks selected fields for demonstration and is not a general-purpose MCP implementation.

### Failure fixtures

| Case | Reply | Client interpretation |
| --- | --- | --- |
| `ok` | `result.isError=false` | Read `wait_ms=1450` |
| `unknown` | Top-level `error.code=-32602` | Unknown tool. Recheck the tool catalog |
| `invalid` | `result.isError=true` | Correct the metric using the advertised enum |
| `missing` | `result.isError=true` | [The snapshot](../../missing.json) lacks the pool group. Preserve the gap |

The first two negative fixtures deliberately change an otherwise valid call after discovery. All four scenarios exit successfully when the expected exchange completes. Inspect the reply to determine tool success. See the [tool error rules](https://modelcontextprotocol.io/specification/2026-07-28/server/tools) and [message schemas](https://modelcontextprotocol.io/specification/2026-07-28/schema). [Tests](main_test.go) also cover early stops and unexpected fields.

**中文速读**　客户端先确认工具能力，再读工具名与参数约束，最后只请求一项连接池指标。`id` 关联请求和响应。先判断顶层 `error`，再检查 `result.isError`。只有成功的结果才能进入证据记录。这里演示进程内报文往返，未对外开放 MCP 服务。
