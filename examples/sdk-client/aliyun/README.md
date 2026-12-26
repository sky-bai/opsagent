# Alibaba Cloud integration · 阿里云离线适配器

Run the existing OpsAgent SDK against two windows of **fictional** CloudMonitor (CMS) and Simple Log Service (SLS) responses. No cloud client, environment credentials, account, network, model, or Prometheus installation is needed. This is an adapter example with an embedded response archive, not a live collector.

From `examples/sdk-client` with Go 1.22+:

```sh
go run ./aliyun
go run ./aliyun -snapshot
go test -count=1 ./aliyun
```

To check the CLI against the same evidence from a Unix shell, still in `examples/sdk-client`:

```sh
snapshot=$(mktemp)
go run ./aliyun -snapshot > "$snapshot" && (cd ../.. && go run . -file "$snapshot" -json)
```

## Follow the data

[main.go](main.go) registers a [provider](provider.go) using `WithProvider`. At 12:07 UTC the SDK requests 12:00–12:05 and the previous five minutes to compute the P95 comparison. [fixture.go](fixture.go) matches exact archived requests only. [The responses](testdata) include deliberately abbreviated fields and a two-page current metric.

| Source | Evidence and checks |
| --- | --- |
| [CMS DescribeMetricList](https://help.aliyun.com/zh/cms/cloudmonitor-1-0/developer-reference/api-cms-2019-01-01-describemetriclist) | This API documents an open-left, closed-right interval with Unix milliseconds. For **minute-start labels in this fixture** a desired interval [a,b) selects timestamps in (a−1 ms,b−1 ms]. Confirm real bucket semantics and precision before adopting this conversion. Require a successful response, the same period, complete pagination, authorized dimensions and five distinct on-grid points. |
| [ECS bandwidth](https://help.aliyun.com/zh/ecs/user-guide/view-the-monitoring-information-of-an-ecs-instance) | `acs_ecs_dashboard` / `VPC_PublicIP_InternetOutRate`. The five equal-duration averages are 950, 960, 975, 990 and 1,000 Mbps after conversion from bit/s. The mean is 975 Mbps. The adapter accepts integer bit/s and requires an exact integer mean in Mbps. |
| [SLS GetLogs](https://help.aliyun.com/zh/sls/developer-reference/api-sls-2020-12-30-getlogs) | Use [from,to) in Unix seconds. Require complete progress and exactly one matching summary. Application P95, error counts, probe loss and RTT are **custom fields** in these synthetic summary records. No raw request, log line or query text enters the report. |
| Static fixture binding | One service, instance, IP and 1,000 Mbps effective cap. The cap does not come from the traffic metric. |

Expected output includes P95 moving from 120 to 1,800 ms and network signals for egress pressure and observed loss. The SDK reports `host`, `db` and `sql` as missing. No missing group is fabricated, and these signals alone cannot establish rate limiting as the root cause.

## Failure cases and scope

`go run ./aliyun -case partial` is expected to exit nonzero. Each negative example returns the SDK's generic provider error without a partial report or the underlying source message.

| Case | Rejected evidence |
| --- | --- |
| `foreign` | Another instance on page two |
| `gap` | Missing minute data |
| `partial` | Incomplete log result |
| `stale` | Previous log summary returned for the current window |
| `denied` | Simulated read denial |
| `baseline` | Missing previous log summary |

A separate private integration could implement `reader` using official clients and context deadlines. It must bind identity, region, resource IDs and authorized operations before fetching. Resolve real service dimensions, timestamps, statistic types, probe coverage and publication delays with that deployment. Use scoped temporary credentials. CMS documents `cms:QueryMetricList` with all-resource scope for this API, so application-side filtering alone is not an IAM boundary. Scope `log:GetLogStoreLogs` to the authorized Logstore. This example grants no permissions and does not load credentials.
