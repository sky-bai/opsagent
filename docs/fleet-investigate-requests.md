# 异常请求关联 / Linking error signals to entry outcomes

[事件调查](fleet-investigate.md) · [影响范围](fleet-investigate-impact.md) · [English](#english)

## 如何读结果

错误日志、追踪编号、入口请求和失败业务请求有不同的计数口径。采集器先隔离一次事件的时间、来源和服务范围，再从错误行中提取可关联的编号。只有这些编号可以参加本轮匹配。相同编号在别的事件中出现时，不能复用本轮关联结果。

假设一个虚构的事件中有五行错误。

| 错误行 | 对应的入口观测 | 处理 |
| --- | --- | --- |
| 第一、二行属于同一请求 | 两条完全相同的入口失败观测 | 去重为一个失败请求 |
| 第三行 | 同一入口和接口先后出现失败、成功 | 保留一个结果未知的请求 |
| 第四行 | 找不到入口观测 | 记录一个缺口，不能推断请求结果 |
| 第五行 | 缺少有效的追踪编号 | 再记一个缺口 |

在这个例子里，如果被调查服务就是入口，能确定两个入口请求，其中一个明确失败、一个未知。关联阶段有三个缺口，已包括结果未知的那次请求。不要再把未知请求数加入缺口数，也不要把缺口数当作独立请求数。只有错误样本，无法计算整个服务的失败率。

## 关联规则

- 追踪编号区分大小写，长度为 1–128 个 ASCII 字符，首字符为字母或数字，后续允许字母、数字、点、下划线和短横线。全零及其带分隔符的形式、空字符串、常见占位符（例如 `unknown`、`null`、`none`）均不能关联。每行无效编号单独记一次缺口，避免把缺失值当成共享编号。
- 同一有效编号的多行错误只产生一次候选。不同入口服务或不同接口共用编号时，无法唯一选择入口，整个编号只记一次缺口。无效服务或接口别名也会阻止该编号参与关联。
- 只接收已批准的服务与接口别名。实际路径、查询串、原始日志和个人信息不得作为别名。入口结果来自可信的业务终态投影，明确结果为 `success` 或 `failure`。缺失、未知、冲突以及无法识别的值统一保留为 `unknown`，并计一次缺口。不能把下游 RPC 状态或 HTTP 200 当作入口业务成功。
- 同一编号、入口、接口和终态被重复观测时只计一次。缺少尝试级别的身份和时序证据时，无法区分完全相同的重试与重复打印。不挑选最后一次成功，也不按出现次数投票。
- 入口服务可能位于被调查服务的上游。其结果需由[同一请求的调用边](fleet-investigate-impact.md)证明入口可达被调查服务，无法关联时在影响分析中记为未知。
- 每次事件最多 2,048 个不同的有效候选编号，最多 256 个入口服务和调查中心的不同别名。超限时放弃整批关联，避免只保留一部分成功或失败结果。原始编号仅用于本地内存关联。输出按编号稳定排序并分配从 1 开始的临时整数，不能跨事件拼接。模型、通知和报告不得接收原始编号。

## 离线回归

```sh
go test -race -count=1 ./internal/app -run '^TestLinkRequests'
```

## English

Limit each join to one scoped incident. Only valid, case-sensitive trace keys from its error rows can select trusted entry observations. Drop placeholders. Count each untraceable error row separately and each unresolved valid key once. A missing entry or an ambiguous entry identity contributes a gap without inventing a request. For one known entry and route, retain unknown or conflicting outcomes as one unknown request and one gap. Gaps and unknown outcomes can overlap. Duplicate observations collapse. The available keys cannot distinguish identical retries from repeated logging.

An upstream result requires a same-request call path to the investigated service. An error-only sample has no independent population denominator. Use approved service and route aliases. Keep original keys in memory and assign temporary integer IDs per incident. Reject oversized joins rather than reporting a biased subset. See the offline regression command above.
