# 请求结果识别 / Request outcomes

[English](#english)

有些接口即使业务失败也会返回 HTTP 200。`fleet --requests` 可以根据各服务显式声明的成功码，在本地逐条识别请求结果。一个服务的成功码不会套用到其他服务。

## 离线示例

把下面的虚构样本另存为 `requests.json`。样本覆盖[示例窗口](../examples/fleet/windows.json)最后五分钟。

```json
{
  "schema": 1,
  "start": "2026-01-01T00:10:00Z",
  "end": "2026-01-01T00:15:00Z",
  "policies": [
    {"service":"orders","success_codes":[0]},
    {"service":"catalog","success_codes":[1]}
  ],
  "requests": [
    {"service":"orders","id":"r1","start_ms":0,"end_ms":20,"http_status":200,"business_code":0},
    {"service":"orders","id":"r2","start_ms":25,"end_ms":50,"http_status":200,"business_code":7},
    {"service":"orders","id":"r3","start_ms":55,"end_ms":80,"http_status":204},
    {"service":"catalog","id":"r1","start_ms":0,"end_ms":30,"http_status":200,"business_code":0},
    {"service":"payments","id":"r1","start_ms":0,"end_ms":40,"http_status":502},
    {"service":"payments","id":"r2","start_ms":45,"end_ms":80,"http_status":200,"business_code":0}
  ],
  "events": []
}
```

在仓库根目录运行，查看 JSON 中的 `outcomes`。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json --requests requests.json
```

| 服务 / Service | 请求 / Requests | 成功 / Successful | 失败 / Failed | 未知 / Unknown | 细分 / Breakdown |
| --- | ---: | ---: | ---: | ---: | --- |
| catalog | 1 | 0 | 1 | 0 | `business_failures_2xx=1` |
| orders | 3 | 1 | 1 | 1 | `business_failures_2xx=1`, `missing_code=1` |
| payments | 2 | 0 | 1 | 1 | `http_failures=1`, `missing_policy=1` |

`catalog` 末窗没有 error 日志，业务码 0 仍然表明这次请求失败。它进入结果汇总，启用 `--repair` 时另列业务核查项。`orders` 的业务码 0 表示成功。`payments` 未配置策略，即使返回 200 和业务码 0，也无法确认成功。

## 判断规则

- `http_status` 是 100 到 599 的整数。4xx 和 5xx 一律判为 `failed` 并累计 `http_failures`。1xx 和 3xx 归为 `unknown`。
- 2xx 先找该服务的 `policies` 配置。未配置记 `unknown` 和 `missing_policy`。已配置但缺少 `business_code` 记 `unknown` 和 `missing_code`。两类缺失互斥。
- 每个服务最多一条策略，`success_codes` 包含 1 到 64 个互异的有符号 32 位整数。`business_code` 也是有符号 32 位整数。2xx 业务码命中列表为 `ok`，否则为 `failed` 并累计 `business_failures_2xx`。缺失字段直接省略，不填 `null`。
- 兼容原有的手填 `outcome`（`ok`、`failed`、`unknown`）。只手填结果的请求计入 `manual`，仅限末窗有错误日志的服务。同时提供 HTTP 状态时，手填结果必须与推导结果一致。业务码必须与 HTTP 状态一起提供。
- 自动判定和策略适用于末窗有日志的服务。只有末窗有错误日志的服务参与[请求与事件关联](fleet-repair.md)。成功、失败和未知之和等于 `requests`。细分计数已包含在这三个数里。

## 样本边界

请求文件上限 256 KiB。`requests`、`events` 都必须提供，可以为空，最多分别为 1,024 条和 2,048 条。相对末窗起点的区间 `[start_ms,end_ms)` 必须完全落在末窗内。仅 HTTP 样本允许起止相同，记录在 `zero_duration` 中，时间点必须早于末窗结束。此时只判定业务结果，不参与依赖归因。可选的 `precision_ms` 为 0 到 1,000 的整数。

用服务别名和临时请求编号去重。同一请求的区间、精度、HTTP 状态、业务码和判定结果必须一致，冲突时拒绝整个文件。汇总保留服务别名和计数，不含请求编号或业务码原值。只导出获准的字段。样本计数无法直接代表全部流量，也无法单独证明依赖故障。

## English

Save the fictional JSON above as `requests.json` and run the command from the repository root. The offline report groups `outcomes` by service alias. The table shows the expected counts. Code 0 means success for orders, failure for catalog and an unknown result for payments, which has no policy.

- Supply an integer `http_status` from 100 through 599. HTTP 4xx and 5xx always count as `failed` and `http_failures`. Informational responses and redirects remain `unknown`.
- For 2xx, an unconfigured service contributes to `unknown` and `missing_policy`. Only a configured service without a code contributes to `unknown` and `missing_code`. Omit missing fields instead of sending `null`.
- A service may declare one policy with 1–64 distinct signed 32-bit `success_codes`. A signed 32-bit `business_code` requires HTTP status. On 2xx, a listed code means `ok` and any other code means `failed` and increments `business_failures_2xx`.
- The legacy `outcome` field accepts `ok`, `failed` or `unknown`. A manual-only row increments `manual`. An explicit outcome alongside HTTP must match the derived result, even when it is unknown.
- Policies and HTTP samples require logs in the final window. Manual-only rows and [event correlation](fleet-repair.md) require error logs there. Catalog contributes to the outcome summary and can prompt a business check with `--repair`, even without logged errors.
- Match the final window exactly. Include both `requests` and `events`, even if empty. Limits are 256 KiB, 1,024 requests and 2,048 events. Use a positive half-open request interval `[start_ms,end_ms)` in milliseconds relative to the window start, entirely inside the window. Only HTTP observations may have zero duration inside the window. They increment `zero_duration` and do not participate in dependency correlation. Optional `precision_ms` ranges from 0 to 1,000.
- Repeated service and request ID pairs count once. Different intervals, precision, HTTP statuses, business codes or results reject the entire file. Use temporary IDs and approved fields only. Summaries contain aliases and counts, omitting IDs and raw codes. `successful + failed + unknown = requests`. Subcounts overlap these totals. Sample counts alone cannot establish population failure rates or dependency causality.
