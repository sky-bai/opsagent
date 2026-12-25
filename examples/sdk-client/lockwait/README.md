# MySQL lock waits · MySQL 锁等待分析

Follow a transaction to the transactions it waits for. The offline example reads a small, pseudonymized InnoDB data-lock snapshot and suggests one read-only check. It has no database client, credentials, external model or remediation command.

Run from the source checkout.

```sh
cd examples/sdk-client
go run -mod=readonly ./lockwait -case chain
go run -mod=readonly ./lockwait -case multi
go run -mod=readonly ./lockwait -case cycle
go test -mod=readonly -count=1 ./lockwait
```

| `-case` | Key observation |
| --- | --- |
| `chain` | Five input rows collapse to four transaction pairs. Two transactions wait directly for T101 and four can reach it. |
| `multi` | Two paths reach T101 from T104. It counts once for T101. T105 is another candidate and its impact overlaps. |
| `cycle` | T102 and T103 wait for each other. T104 feeds into the cycle but is outside it. |
| `mixed` | A cycle and an independent terminal coexist. Preserve both and verify the cycle first. |
| `partial` | The export is incomplete. Keep observed edges and request a new sample without naming a terminal. |
| `quiet` | No waits observed in this sample. This does not exclude an earlier wait. |

## Local input

```sh
printf 'waiter,blocker\nT3,T2\nT2,T1\n' | go run ./lockwait -case stdin
printf 'waiter,blocker\nT3,T2\nT2,T1\n' | go run ./lockwait -case stdin -complete
```

- Use one server, one InnoDB capture and one consistent, one-to-one alias mapping. Supply only the exact CSV header and two aliases per row. Use `T1` through `T9999`, without leading zeros. Generate aliases before export. Prefixing a real identifier with T does not anonymize it.
- The [reader](main.go) rejects missing endpoints, self edges, extra columns, more than 64 KiB, 1024 pairs or 256 distinct transactions. Use fictional inputs in issues. Do not include SQL, account names, lock data or production identifiers.
- Stdin defaults to incomplete. Set `-complete` only when the capture covers the declared scope without filtering or truncation. The caller supplies this assertion. The tool cannot detect an omitted row, a reused alias or data from multiple capture times. Even a full export is a time-sensitive observation.
- [Analysis](graph.go) deduplicates pairs and reports one path per terminal. The reverse traversal visits each reachable waiter once per candidate. Cyclic groups are strongly connected components, listed by alias rather than traversal order. Candidate ordering uses the affected waiter count, then alias. Different candidates may share waiters. Impact estimates count transactions, not locks, requests, users or time saved.

## MySQL 8.4 字段与排查边界

下列只读查询说明输入字段如何对应 MySQL 8.4。程序不会执行 SQL。结果中的事务编号需在本地映射成别名。遇到缺失或无法唯一关联的编号，先核对来源并重新采样。

```sql
SELECT REQUESTING_ENGINE_TRANSACTION_ID AS waiter,
       BLOCKING_ENGINE_TRANSACTION_ID AS blocker
FROM performance_schema.data_lock_waits
WHERE ENGINE = 'INNODB';
```

[等待关系表](https://dev.mysql.com/doc/refman/8.4/en/performance-schema-data-lock-waits-table.html)记录请求方与阻塞方的多对多关系。一个事务对可以对应多条锁记录。保留原记录用于本地核查，图中只保留一条有向边。需要核对锁对象时分别用引擎名和请求方、阻塞方的锁标识关联 [data_locks](https://dev.mysql.com/doc/refman/8.4/en/performance-schema-data-locks-table.html)。

终点候选表示本次范围里有人等它，未观察到它继续等待另一笔事务。用 [INNODB_TRX](https://dev.mysql.com/doc/refman/8.4/en/information-schema-innodb-trx-table.html) 核对事务起点、状态和连接。当前语句可能看不到更早获取锁的语句。结合授权的事件历史及应用链路复核。若出现环，核对同一时段的死锁记录。MySQL 的[监控视图变化很快](https://dev.mysql.com/doc/refman/8.4/en/innodb-information-schema-internal-data.html)，默认开启的 [InnoDB 死锁检测](https://dev.mysql.com/doc/refman/8.4/en/innodb-deadlock-detection.html)也可能已消除环。

[Tests](main_test.go) · [Pool diagnostics](../pooldiag) · [OpsAgent](../../../README.md)
