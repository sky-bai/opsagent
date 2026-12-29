# 从父子跨度还原服务调用 / Recover calls from spans

[事件调查](fleet-investigate.md) · [影响范围与传播候选](fleet-investigate-impact.md) · [English](#english)

## 哪些证据可以连成一条边

一次调用需要同一条追踪中的父、子两条跨度记录。跨度（Span）代表一次执行，父跨度编号指向发起这次执行的上级跨度。下表只用虚构代号说明内存里的关联过程，无须把这些编号写进事件导出。

| 追踪 | 跨度 | 父跨度 | 服务别名 | 执行结果 |
| --- | --- | --- | --- | --- |
| t1 | a | 空 | api | failed |
| t1 | b | a | worker | failed |
| t1 | c | b | store | failed |
| t2 | a | 空 | api | ok |
| t2 | b | a | cache | ok |

若两个入口请求均已独立确认，第一条请求提供 `api → worker → store` 的证据，第二条提供 `api → cache` 的证据。两条追踪中的 `a` 和 `b` 各自独立。调用信号取自子跨度，入口业务结果由入口记录单独判断。仅当第一条入口确实失败且传播链满足[候选条件](fleet-investigate-impact.md)时，才能把 `store` 列入待核查对象。若 t1 的 b 缺失，不能借用 t2 的 b 补齐链路，也不能将两条追踪拼成 `cache → store`。

## 数据边界与缺口

- 一次只处理同一事件内已匹配到入口的追踪。采集方须确认追踪键的作用域、唯一性、入口与根跨度的服务归属，区分真正没有父跨度和字段缺失。没有可信父子字段时保留缺口。时间重叠、共享追踪编号、日志行先后顺序都不足以单独证明调用关系。
- 同一追踪内的相同跨度重复上报只计一次。根必须唯一，所有跨度都须可从根抵达。冲突、缺父节点、多根、环路、跨服务重入或多次进入同一服务时，整条请求的调用证据留空，防止拼出虚假的单条失败路径。服务内部连续跨度可传递父子关系，但不会形成自调用边。
- 并行访问不同服务时，已证实的边仍然保留。相同调用方有多个失败子服务，或子跨度结果为 `unknown`，都要标记缺口。缺口按选定入口请求计数，一条请求最多计一次。未得到跨服务调用证据不等于没有下游调用。不得用缺口数量代替失败请求数。
- 单次关联最多接收 2,048 个入口映射和 8,192 行跨度，最多输出 2,048 条调用和 256 个服务。超限时放弃这批调用证据，不截取前缀推断根因。只输出入口临时整数、重新编号的调用、批准的服务别名和固定信号。原始追踪及跨度编号只用于本地内存关联。

从项目根目录执行离线回归。命令无需访问日志服务、模型或群机器人。

```sh
go test -count=1 -run '^Test(LinkSpans|LinkRequests|Blast)' ./internal/app
```

## English

Each edge requires an explicit parent and child within a single selected trace. In the fictional table above, t1 yields `api → worker → store` and t2 yields `api → cache`. Reused span keys across traces cannot connect the requests. The child supplies the call signal. The entry's business result requires independent evidence. A graph alone cannot establish a cause.

The collector must verify the scope and uniqueness of each trace, match the entry to the root service and distinguish an explicit root from missing parent data. Identical repeats are deduplicated. Conflicts, missing parents, cycles, multiple roots, retries into a service or converging branches invalidate that request's call evidence. Same-service spans do not create self-edges. Explicit parallel edges to distinct services are retained. Multiple failed children of one caller or unknown child outcomes flag uncertainty. Count each selected entry with incomplete evidence once. Missing call evidence cannot prove a request did not contact a dependency.

Limits per join are 2,048 selected entries, 8,192 span rows, 2,048 calls and 256 services. Excess input or output discards the whole call batch. The join emits temporary integer aliases, approved service names and fixed signals only. Keep raw keys in memory and never include them in reports or prompts.
