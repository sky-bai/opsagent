# 案例 001 · 标签打印成功了，接口为什么还在等？

[English](#english) · [返回 OpsAgent](../../../README.md)

仓库员工点击「打印标签」，接口用了 **1,680 毫秒**才返回成功。两次 Redis 查询各用 5 毫秒，库存服务也只用了 20 毫秒。剩下的时间去了哪里？

本例从实际排障中提炼出一个常见问题。业务、标识符、代码和时间均为虚构。所有时刻使用同一时钟，从网关收到请求开始计时。回放只读取仓库内的样例，无需连接打印机、Redis 或模型。

## 一次跑完

在源码仓库根目录执行，需 Go 1.22+ 和项目依赖。首次下载依赖可能需要网络。

```sh
go test -count=1 -v ./examples/incidents/device-command-polling
```

[测试](diagnosis_test.go)依次调用公开的 Go SDK 和请求关联库，再用本例的轮询模型检验假设。也可以按下面两步单独检查工具输出。

## 1. 为什么没有告警？

```sh
go run ./cmd/opsagent -file examples/incidents/device-command-polling/incident.json -json
```

[五分钟快照](incident.json)里有 400 个请求，5xx 为零。P95（第 95 百分位耗时）从 1,700 升到 1,710 毫秒。[入口规则](../../../internal/app/tools.go)要求当前 P95 至少 500 毫秒且达到前一窗口的两倍，才标记延迟升高。[实际输出](expected-report.json)只检查了 `api`，未触发阈值。持续偏慢的接口仍需对照业务时延目标。

## 2. 单次请求的时间花在哪里？

```sh
(cd examples/sdk-client && go run ./correlation -trace aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa < ../incidents/device-command-polling/spans.jsonl)
```

[调用记录](spans.jsonl)选取其中一个请求。它的 1,680 毫秒与整个窗口的 P95 是两个不同的量。[请求关联库](../../../pkg/correlation)将直接子调用覆盖的时间取并集，避免重复计算。

| 调用 | 起止时刻（毫秒） | 耗时（毫秒） |
| --- | --- | ---: |
| 网关 `gateway` | 0–1,680 | 1,680 |
| 订单服务 `orders` | 20–1,660 | 1,640 |
| 库存服务受理打印任务 `inventory` | 20–40 | 20 |
| 第一次读结果 `redis` | 840–845 | 5 |
| 第二次读结果 `redis` | 1,640–1,645 | 5 |

订单服务的 `uncovered_ms` 为 **1,610**，即 1,640 − 20 − 5 − 5。`gaps` 中有两段接近 800 毫秒的空白。单凭这些空白，还无法区分等待任务、轮询、调度延迟或遗漏的调用。

## 3. 用独立证据验证轮询

[异步任务时间线](event-timeline.json)用 `trace_id` 关联同一个请求，记录一项打印任务。示例假定受理后每隔 800 毫秒开始一次查询，结果在查询开始时可读即算命中。

```text
  40 ms   任务受理，开始计时
 840 ms   第一次查询，未命中
 930 ms   消费者收到完成事件
 990 ms   结果对查询方可读
1640 ms   第二次查询，命中
1645 ms   读完结果
1680 ms   网关返回成功
```

从收到事件到返回共 750 毫秒，其中写入并变为可读用了 60 毫秒，**等待下一次查询用了 650 毫秒**，实际读取用了 5 毫秒，随后处理和返回用了 35 毫秒。650 毫秒已经包含在上述 1,610 毫秒内。

若只有事件接收日志，缺少结果可读时间，就无法算出这 650 毫秒。实际排查时要核对同一任务的受理、结果可见、查询开始与命中记录，确认时钟可比，并分开统计成功和取消的请求。客户端取消等待后，后台任务仍可能完成。

**换个间隔试试。** 保持其他时间不变，模拟每 200 毫秒查一次。第 5 次查询在 1,040 毫秒命中，可读后的等待降为 50 毫秒，读次数从 2 增至 5。这只是固定节拍下的推算。如果每次读完再休眠，下一次查询还会受读取耗时影响。先评估并发下的读负载，也可以考虑完成通知配合可查询的任务状态。

OpsAgent 提供入口报告和调用空白。轮询结论由本例的额外证据和测试得出，命令行不会自动推断这个原因。

## English

**Case 001 · Why did a successful label print take 1,680 ms?** This fictional reconstruction uses synthetic identifiers, code and timings. Run the three commands above from a source checkout with Go 1.22+ and dependencies available. The first runs the entire case. The other two show the CLI and correlation reports separately. No external service or model is needed for replay.

1. **Check the window.** The [snapshot](incident.json) contains 400 requests and no 5xx responses. P95 rose from 1,700 to 1,710 ms. The [API rule](../../../internal/app/tools.go) requires at least 500 ms and a doubling. The [CLI output](expected-report.json) stops at the API. Check persistent latency against a service objective separately.
2. **Inspect one request.** In the [spans](spans.jsonl), the gateway took 1,680 ms. Inside it, orders took 1,640 ms. Dispatch took 20 ms and two Redis reads took 5 ms each. This leaves **1,610 ms** without recorded direct children in orders. Gaps alone cannot identify the cause.
3. **Check when the result became readable.** The [job timeline](event-timeline.json) shares the trace ID and uses milliseconds since gateway entry. Dispatch was acknowledged at 40. The first poll at 840 missed. The event arrived at 930, but the result became readable at 990. The next poll started at 1,640, took 5 ms and left 35 ms for the response. The **650 ms** wait from visibility to the next read is already part of the uncovered time. Without a visibility timestamp that wait is unknown.

The [case test](diagnosis_test.go) models fixed ticks after dispatch, with visibility at a tick counting as a hit. A simulated 200 ms interval gives a hit at 1,040 ms and a 50 ms wait, with five reads instead of two. Sleeping after each completed read would change the schedule. Check read load before tuning. In real investigations, verify clock alignment, correlate the same job and separate cancellations from successes. The CLI does not infer polling automatically.
