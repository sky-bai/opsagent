# Slow SQL analysis · 慢查询分析

A fictional order update took **3,000 ms**. Was the statement waiting on another transaction, examining many rows, or both? Run from `examples/sdk-client` with Go 1.22+. The program uses only bundled observations and never executes SQL.

```sh
go run ./slowsql -case lock -input
go run ./slowsql -case lock
go run ./slowsql -case scan
go run ./slowsql -case wide
go run ./slowsql -case mixed
go test -count=1 ./slowsql
```

The [lock graph](../lockwait) includes the edge T102 → T101. [Transaction correlation](../txcorr) and [code correlation](../codecorr) follow the blocker. Here the lock example models **the waiter T102** with additional, synthetic statement data. Each case is an independent alternative, not another measurement of the same event. Use `-input` to inspect the records.

| Case | Plan / chosen key | Examined | Observed row wait | Finding |
| --- | --- | ---: | ---: | --- |
| `lock` | range / uk_tenant_order | 1 | 2,900 ms | `wait_dominant` |
| `scan` | ALL / none | 820,000 | 0 ms | `full_scan_candidate` |
| `wide` | range / idx_tenant | 180,000 | 0 ms | `wide_index_candidate` |
| `mixed` | ALL / none | 820,000 | 1,800 ms | `scan_and_wait` |
| `partial` | ALL / none | 820,000 | partial, no intervals | `many_rows_wait_unknown` |
| `estimate` | ALL / none | unknown | 0 ms | `missing_counter` |
| `foreign` | conflicting thread | 1 | rejected | `scope_mismatch` |
| `tiny` | ALL / none | 12 | 0 ms | `unexplained` |
| `unknown` | range / uk_tenant_order | 1 | no capture | `wait_unknown` |

## Reading the report

- [The fixtures](main.go) describe single-table updates targeting one order. [The analyzer](analyze.go) matches instance, server boot, thread and statement event before combining evidence. Plan and wait records are already mapped to the target by the fictional collector. A later plan or a shared statement digest cannot establish that mapping.
- [MySQL 8.4 EXPLAIN](https://dev.mysql.com/doc/refman/8.4/en/explain-output.html) supplies a plan shape. `possible_keys` lists candidates, `key` identifies the chosen index and `rows` is an estimate. [Statement events](https://dev.mysql.com/doc/refman/8.4/en/performance-schema-events-statements-current-table.html) supply server-level `ROWS_EXAMINED`. It excludes work internal to storage engines. An estimate cannot replace a missing counter.
- `elapsed_ms` spans one completed statement. Waits are independent normalized intervals on that same clock. The statement event's `LOCK_TIME` covers table locks. A [data_lock_waits snapshot](https://dev.mysql.com/doc/refman/8.4/en/performance-schema-data-lock-waits-table.html) shows blocking relationships. Neither supplies the complete row-wait intervals used here.
- Combine half-open intervals before adding durations. `[20,1600)` and `[1000,2920)` cover 2,900 ms. The remaining 100 ms could include other waits. With partial coverage the observed union is a lower bound. Only a complete, empty capture yields a confirmed zero. Coverage is a fixture assertion.
- For this exercise, at least 10,000 rows triggers a volume check and at least half the elapsed time triggers a wait priority. Both signals are preserved when many rows and any observed row wait coexist. These thresholds are illustrative. A finding suggests what to check next without assigning cost to a particular index, prescribing a schema change or inferring CPU time.

No raw SQL, account identifiers, connection settings, network access, SDK changes or production collection are involved.
