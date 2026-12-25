# Transaction correlation · 事务与请求关联

Follow **one blocking event** to a specific application attempt in an offline example. The transaction pair also appears in the [lock wait graph](../lockwait/testdata/chain.csv). The new [fictional records](main.go) supply extra information that the two-column CSV cannot reconstruct. No database, logs, model, credentials or external inputs are used.

Run from a source checkout.

```sh
cd examples/sdk-client
go run -mod=readonly ./txcorr
go run -mod=readonly ./txcorr -case expired
go test -mod=readonly -count=1 ./txcorr
```

## Read the evidence

```text
wait edge T102 -> T101, blocking event (H42, E71)
                   |
                   +--> T101 -> connection C17 <-> thread H42
                                         |
                          (H42, E71) -> order_update at 120 ms
                                         |
                            unique operation tag + C17
                                         |
                          trace R8 / span S7 / attempt 2
                               POST /orders/{id}/pay
```

The [resolver](correlate.go) checks the server, server lifetime and capture before comparing aliases. A connection can be reused. An event number can appear on another thread. The current event can differ from the event referenced by a lock wait. The example attaches only the matched request, never the internal tag or raw SQL.

| `-case` | Observation | Expected status |
| --- | --- | --- |
| `matched` | The current event is E72. The blocking event is E71. | `matched` |
| `idle` | No current statement. The retained E71 still matches. | `matched` |
| `expired` | The exact historical event is gone. | `event_unavailable` |
| `untagged` | The statement lacks the application link. | `missing_link` |
| `ambiguous` | Two application calls have the same tag. | `ambiguous_link` |
| `reused` | The supplied link refers to an earlier use of C17. | `request_conflict` |
| `restarted` | An identical event key belongs to an earlier server lifetime. | `event_unavailable` |
| `mismatch` | The thread and transaction disagree on the connection. | `session_conflict` |

## 实际接入前要确认什么

- [data_lock_waits](https://dev.mysql.com/doc/refman/8.4/en/performance-schema-data-lock-waits-table.html) 的 `BLOCKING_THREAD_ID`、`BLOCKING_EVENT_ID` 属于一条具体的阻塞记录。同一事务可能出现在多条记录里。用 [INNODB_TRX](https://dev.mysql.com/doc/refman/8.4/en/information-schema-innodb-trx-table.html) 的 `TRX_MYSQL_THREAD_ID` 与 [threads](https://dev.mysql.com/doc/refman/8.4/en/performance-schema-threads-table.html) 的 `PROCESSLIST_ID` 核对连接和线程。
- 在相同采集范围内，用线程编号与事件编号共同核对[语句事件](https://dev.mysql.com/doc/refman/8.4/en/performance-schema-events-statements-current-table.html)。[历史表](https://dev.mysql.com/doc/refman/8.4/en/performance-schema-events-statements-history-table.html)只保留每个线程近期已结束的有限事件。锁所指事件未必能直接对应一条已保留的语句。[锁结构可能早于当前锁请求创建](https://dev.mysql.com/doc/refman/8.4/en/performance-schema-data-locks-table.html)。示例只处理能直接匹配的历史语句，不能从最近一条 SQL 猜测。
- `tag` 来自额外的可信埋点。示例假设已在事件侧和应用侧记录同一次执行的唯一标记，且时间已对齐。它不是 MySQL 系统表自带字段。真实部署需验证驱动、代理、预处理和日志链路能否保留对应信息。单凭时间接近、相同 SQL 模板或连接号不能生成这个标记。
- 事务区间与应用调用窗口使用同一个相对毫秒时钟。事件时刻必须在事务开始到采样时刻之间，且在对应调用的 `[from, until)` 内。MySQL 内部计时值与应用墙钟不能直接比较。无法可靠对齐时应保留未知。
- `request: null` 表示当前证据不足以定位应用调用。`matched` 仅说明在本样例中该阻塞事件能关联到一次调用。锁为何一直未释放，还需核对事务边界与应用链路。程序不会终止会话或执行 SQL。

[Tests](main_test.go) · [OpsAgent](../../../README.md)
