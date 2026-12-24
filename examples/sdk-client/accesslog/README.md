# Access log replay · 访问日志回放

Use one bounded, sanitized export from a single environment, service and observation point. This standalone SDK example reads stdin once, aggregates two 15-minute windows for `GET /orders/:id` on `orders-api` and prints counts and an offline report. Use Go 1.22 or later. No server or model is required.

From the repository root, run each fictional export separately.

```sh
cd examples/sdk-client/accesslog
GOWORK=off go run . -format app -end 2026-01-08T14:15:00+08:00 \
  -previous-count 20 -current-count 20 < testdata/app.jsonl
GOWORK=off go run . -format gateway -end 2026-01-08T06:15:00Z \
  -previous-count 20 -current-count 20 < testdata/gateway.txt
GOWORK=off go test -v -run 'TestEquivalentExports|TestRetryChangesTheDenominator' .
```

Both files represent the same 40 target requests plus four exclusions. Expect identical JSON with 44 lines, two other routes/methods, two out-of-window events, 20 previous and 20 current requests. P95 rises from 120 to 3200 ms. One current request returned 503. The report shows missing host, application error counters, database and SQL evidence. No raw URL, order ID, query string or log excerpt is printed.

## Input contract · 输入约定

The two formats below are explicit example projections. Map fields at the source before using the example. Only provide authorized, sanitized data. Keep actual logs and credentials outside the repository.

| Format | Record | Duration |
| --- | --- | --- |
| [app](testdata/app.jsonl) | One JSON object per line with exactly `at`, `method`, `route`, `status`, `elapsed_ms`. Use the route template `/orders/:id`. | Integer milliseconds |
| [gateway](testdata/gateway.txt) | Five whitespace-separated fields, e.g. `2026-01-08T06:03:00Z GET /orders/42?view=demo 200 3.200`. Only one segment of ASCII digits matches after removing the query string. | Decimal seconds, up to three fractional digits |

- Timestamps use an explicit RFC3339 offset or Z. Use an end time on a UTC quarter-hour boundary. The end is exclusive. Use one consistent definition of event time per export.
- Status is an integer from 100 through 599. Durations range from 0 through 24 hours. The SDK requires a positive previous P95. Each window needs a positive expected target count from a separate export manifest or counter.
- Limit input to 8 MiB and keep each line under 16 KiB. Supply a finite file. The example waits for EOF. A malformed record, even outside the target route, a read error or a count mismatch stops the replay. No partial report is written.
- The nearest-rank P95 uses all target requests including failures. Memory use grows with the number of matched durations. The example does not follow files, detect sampling or deduplicate requests.

## 结果解读

按环境、服务和观测位置分别导出。示例固定服务名，输入行本身无法证明服务归属。先按方法和路由筛选，再按事件时间分配到两个左闭右开区间。两份教学样例预先设计为等价，分别回放即可。条数匹配无法发现等量的漏采与重复。

生产中，网关可能重试。一次对外成功的请求，在应用侧可能留下两次尝试和一次 503。运行 [重试测试](main_test.go) 对照两个分母。请分别解释用户看到的结果和应用实际承担的工作量。需要核对同一请求时，在有权限的系统内按追踪标识关联。

[字段解析](parse.go) · [窗口聚合与 SDK 调用](main.go) · [返回主项目](../../../README.md)
