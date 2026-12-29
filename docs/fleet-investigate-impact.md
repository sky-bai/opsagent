# 单次故障的影响范围与传播线索 / Incident impact and propagation

运行[完整虚构示例](../examples/fleet/investigate.json)可对照两个独立事件。第一项去重后有四个请求，三个失败、一个成功，六次调用指向同一个候选 `store`。第二项只有一个结果未知的请求，`worker` 只在时间上重叠，无法确认失败率。

```sh
go run ./cmd/opsagent fleet investigate --file examples/fleet/investigate.json --notify preview
```

`fleet investigate` 从 `cases[].evidence` 读入下列对象。一个对象只覆盖该次事件的服务、来源、指纹和起止窗口。事件的 `service` 是调查中心，未必是调用链入口。以下是 `api` 的虚构证据片段，不能单独当作输入文件。

```json
{
  "requests": [
    {"id":1,"entry":"api","route":"submit","outcome":"failure"},
    {"id":1,"entry":"api","route":"submit","outcome":"failure"},
    {"id":2,"entry":"api","route":"submit","outcome":"success"}
  ],
  "calls": [
    {"request":1,"id":1,"from":"api","to":"worker","signal":"failed"},
    {"request":1,"id":2,"from":"worker","to":"store","signal":"failed"}
  ],
  "coincident": ["billing"],
  "total": 2
}
```

样例中的三行入口观测合并为两个请求，成功和失败各一次。`impact` 的 `services` 为 3，`routes` 为 1，`failed_entries` 和 `failed_routes` 均为 1。两次调用的方向是 `api → worker → store`。`store` 是待查候选，`billing` 仅同窗出现，不计入链路。这个样例假定已独立确认总请求数是 2，因此 `failure_rate` 为 0.5。去掉 `total` 即为 `null`。

## 统计约定

- 入口请求 `id` 在单次事件内唯一。多个服务可以重复观测同一入口结果，必须保留入口服务和接口别名。`outcome` 只接受 `success`、`failure`、`unknown`。同一编号的结果不一致时算一项未知，另记一项冲突。不同入口或接口共用编号会拒绝整个输入。
- `calls` 必须来自已核实的调用关系。`request` 引用入口编号，调用 `id` 在该请求内唯一。`signal` 只接受 `failed`、`ok`、`unknown`。相同调用重复导出只计一次，冲突时拒绝输入。某个下游调用失败不能自动认定入口失败。
- 先按请求独立检查方向与可达性，再汇总 `edges`、`upstream` 和 `downstream`。切勿跨请求拼接边来推断传播。`services` 统计参与链路的服务，`routes` 统计入口服务和接口别名的组合。`failed_entries` 和 `failed_routes` 只统计有明确入口失败的服务与接口。`affected` 逐项列出有明确失败的入口别名、接口代号和失败请求数。`endpoint_key` 取入口别名、一个零字节和接口别名拼接后的 SHA-256 前 8 字节，转成十六进制便于本地核对。代号可被枚举，只能使用批准的别名。单凭同一时间出现的服务放入 `coincident`。
- 只有明确失败的入口、经过调查中心的连续失败链和唯一末端，才能产生待查候选。循环、多条失败分支、同一依赖的重试、未知调用或断链都会限制推断。`cycles`、`ambiguous` 和 `gaps` 按请求计数，`disconnected` 按被排除的调用计数。未能关联调查中心的请求归入未知。缺少调用证据不会抹掉已确认的本服务入口失败。
- `total` 可省略。只有可信采集方独立核定完整业务范围的总量时才填写，不得把筛过的错误样本数当分母。仅当总量与去重请求数相等、大于零且没有未知结果时计算失败率。分母小于样本数会拒绝输入。该工具不能检验采集方的覆盖声明。
- 每次事件最多 2,048 行请求、2,048 行调用和 256 个服务。编号使用 1 至 10 亿的临时整数。服务和接口仅用预先批准的英文或数字开头的别名，限 63 个 ASCII 字符，允许字母、数字、点、下划线和短横线。禁止实际请求编号、URL、原始日志及个人信息。输出不含请求和调用编号。

## English

Run the first command to compare two separate incidents. The first has three failures among four requests. The second has one unknown outcome and no failure rate. Embed the smaller synthetic object above in `cases[].evidence`. The case service is the investigation focus. Give each entry request a temporary integer ID unique within that occurrence. Repeat the same entry and route aliases across observations. Deduplicate calls by request and call ID. IDs range from 1 to one billion. Use approved aliases only, never raw identifiers or URLs. Limits per case are 2,048 request rows, 2,048 call rows and 256 services.

The example has two unique requests, one failed entry, three participating services and a candidate dependency `store`. `billing` only overlaps in time. Entry outcomes are `success`, `failure` or `unknown`. Conflicting outcomes are unknown. Calls use `failed`, `ok` or `unknown`. Only provide verified caller-to-callee edges. Paths are checked per request before aggregation. Never infer a path by joining edges across requests. Ambiguous branches, retries, missing links and cycles preclude a unique diagnosis. A candidate still requires independent confirmation. `gaps` counts requests with evidence gaps, while `disconnected` counts excluded calls.

`affected` groups confirmed failures by entry and endpoint. To look up `endpoint_key` locally, hash the entry alias, a zero byte and the route alias with SHA-256 and hex-encode the first eight bytes. Only use approved aliases, as short keys can be enumerated.

Provide `total` only for an independently verified population. A positive complete match and zero unknown outcomes are required to compute a rate. Omit the denominator for sampled errors. The sample yields 0.5 with its verified denominator and null without it.
