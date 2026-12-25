# Database timing · 数据库耗时拆解

Which part of one read was slow? This standalone example uses the real Go `database/sql` pool and an in-memory [driver](driver.go) with controlled delays. No database, credentials, network, external SQL or model is required. Run from the source checkout.

```sh
cd examples/sdk-client
go run -mod=readonly ./dbtiming
go run -mod=readonly ./dbtiming -case rows
go test -mod=readonly -count=1 ./dbtiming
```

## How to reproduce

Each JSON line represents one attempt in a fresh, isolated pool limited to one connection. The driver accepts one fixed read and returns one integer. Each scenario introduces an 80 ms delay or deadline. Compare the delayed phase and event counts across runs. Exact timings vary with scheduling.

| `-case` | Controlled input | Expected observation |
| --- | --- | --- |
| `pool` | Hold the only connection until a waiter appears, then delay its return. | Long acquisition, one new wait and no new connection. |
| `connect` | Delay opening a fresh connection. | Long acquisition, no pool wait and one driver open. |
| `query` | Delay the driver's query response. | Long interval before the caller receives `*sql.Rows`. |
| `rows` | Delay the first driver row. | Fast query return, long consumption. |
| `timeout` | Keep the only connection occupied beyond the borrower's deadline. | `failed_at=acquire`, `outcome=deadline_exceeded` and null subsequent phases. This is an expected outcome. |

## 读懂输出

[计时实现](measure.go)从同一单调时钟起点取累计微秒，再按相邻边界相减。一次成功读取满足下面的等式。

```text
total_us = acquire_us + query_return_us + consume_us + release_us
```

| 字段 | 测量范围 | 可以继续核对 |
| --- | --- | --- |
| `acquire_us` | 开始到 `db.Conn(ctx)` 返回 | 池上限、连接持有时间、建连过程 |
| `query_return_us` | 在已取得的连接上调用 `conn.QueryContext` 直到返回 | 驱动行为、网络往返、同次服务端语句记录 |
| `consume_us` | 遍历 `Next`、`Scan`、检查 `Err` 与关闭结果集 | 行数、传输、数据转换、循环内工作 |
| `release_us` | 结束读取或查询失败后，到 `conn.Close` 返回 | 释放专用连接的收尾工作 |
| `rows_read` | 已成功扫描的行数 | 出错前可能已读到部分结果 |

未进入的阶段输出 `null`。已测量但小于显示精度的阶段可能为 `0`。`failed_at` 标出首先失败的阶段。即使查询失败，已经取得的连接也会被归还。驱动可能预读或流式传输结果，网络开销可以分布在多个阶段。单靠这些边界无法计算服务端执行时间。

本例用 `db.Conn` 显式保留一条连接直到关闭。普通 `db.QueryContext` 在内部获取连接，遇到坏连接时的重试行为也可能不同。不要为了取数而在已有事务里再借一条连接。

[实验代码](main.go)只在隔离池中对比 `pool_wait_count_delta` 和 `driver_opens_delta`。前者来自连接池累计计数，后者由模拟驱动单独记录。并发进程里的连接池统计只能提供背景信息，无法直接分配给一笔请求。

[trace-loop](../../../internal/app/trace_loop.go) 使用独立的虚构分段记录。这里保持两组数据分离。`acquire_us` 直接换算成 `pool_wait_ms` 会混入建连时间，`query_return_us` 也不能直接替代 `statement_ms`。实际接入时需关联同一请求、同一片段与同一次尝试，并核对计时范围。

[Tests](measure_test.go) · [Go connection management](https://go.dev/doc/database/manage-connections) · [Reading rows](https://go.dev/doc/database/querying) · [OpsAgent](../../../README.md)
