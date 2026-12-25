# Connection pool diagnostics · 连接池诊断

What does a full Go connection pool actually tell you? This standalone experiment compares seven short runs using real `database/sql` pools, transactions, contention and cancellation. The [in-memory driver](driver.go) accepts one fixed operation. No credentials, network, external database or model are used.

From the source checkout:

```sh
cd examples/sdk-client
go run -mod=readonly ./pooldiag
go run -mod=readonly ./pooldiag -case lock
go run -mod=readonly ./pooldiag -case wide
go test -mod=readonly -count=1 ./pooldiag
```

Each JSON line describes one fresh pool. The [harness](main.go) pins two connections before admitting the remaining borrowers. After the expected workers have entered the driver or queued, a 50 ms hold gives the experiment a common observation point. A three-second context bounds each run. The final request slot is a designated probe, independent of queue order.

| `-case` | Setup | What to inspect |
| --- | --- | --- |
| `full` | Two requests fill two slots. | No additional borrower queues. |
| `burst` | Four more requests arrive. | Four pool waits, then full recovery. Compare arrival and hold times. |
| `tx` | Two transactions remain open until rollback. | Check transaction lifetimes and work inside the transaction. |
| `retained` | Two simulated handlers return without releasing their reserved connections. | Four queued borrowers are canceled. Two handles remain in use until explicit harness cleanup. |
| `lock` | Two driver calls wait behind a simulated blocker. | Look for the blocking sessions before proposing a pool change. |
| `wide` | Same six requests and blocker as `lock`, with six slots. | Pool waits fall to zero while six driver calls are blocked. |
| `unknown` | Same setup as `lock`, with the lock signal withheld. | A missing value must not be treated as a measured zero. |

## 怎样解读报告

- `pressure` 和 `after_workers` 分别在放行前和所有借用任务结束后读取。两次快照都从同一个基线计算增量。`in_use`、`idle` 和 `limit` 是采样时刻的状态。
- `wait_count_delta` 是新增排队事件数。`wait_duration_delta_us` 统计已经记账的等待微秒。在当前 Go 实现中，排队开始时计数加一，等待结束或被取消才累计时间。因此同一窗口里的两个增量可能来自不同请求。并行等待的时间可以相加到超过整轮耗时。详见 [Go 源码](https://go.dev/src/database/sql/sql.go) 与 [DBStats](https://pkg.go.dev/database/sql#DBStats)。
- `observed_at_pressure` 提供独立于连接池的观测。活跃事务来自驱动计数，处理流程结束后仍持有的连接由实验记录，锁等待由驱动的通道阻塞模拟。`null` 表示未提供这条证据。
- `probe_acquire_us` 记录指定借用者获取连接或取消前的耗时。`probe_work_us` 从获得连接后计到驱动调用返回。没有进入这一步时为 `null`。`elapsed_us` 是这轮实验从开始安排请求到所有借用任务结束的实际时间。每次调度不同，比较观察结果时无需匹配具体微秒数。
- `in_use_after_cleanup` 验证实验清理完毕。`retained` 特意保留句柄直到第二次采样，再归还所有连接。
- `next_check` 由[只读规则](diagnose.go)根据快照和附加证据选择。它看不到场景名。发现计数回退或连接上限改变时，先重新采样。实际接入还要检查实例、连接池身份和重启边界。

The blocker is a controlled channel, not a MySQL lock manager. The comparison illustrates how queuing can move downstream. It cannot predict production throughput, infer a leak from utilization alone or recommend a pool size. No settings are changed outside the isolated experiment.

[Tests](main_test.go) · [Single-read timing](../dbtiming) · [Go connection management](https://go.dev/doc/database/manage-connections) · [OpsAgent](../../../README.md)
