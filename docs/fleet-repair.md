# 从部署版本和请求样本生成修复建议

[English](#english) · [窗口格式](fleet.md) · [栈帧与多轮核查](fleet-loop.md) · [补证协议](fleet-investigation.md)

[业务结果 / Outcomes](fleet-outcomes.md) · [时间精度 / Precision](fleet-precision.md) · [日志覆盖 / Coverage](fleet-inventory.md)

## 本地复现

在源码仓库根目录执行。命令使用[虚构窗口](../examples/fleet/windows.json)、[部署清单](../examples/fleet/deployments.json)和[请求样本](../examples/fleet/requests.json)。默认离线，不改代码、不执行修复。去掉 `--format text` 可查看 JSON。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --deployments examples/fleet/deployments.json --repo . \
  --requests examples/fleet/requests.json --repair --format text
```

| 样本 | 失败请求关联 | 成功请求关联 | 如何阅读建议 |
|---|---|---|---|
| orders / Redis | 1/1 | 0/1 | 同一失败请求有一次依赖错误和一次慢调用，只算一个关联请求。建议状态为 `candidate`，先复现错误如何传播。 |
| payments / MySQL | 0/1 | 1/1 | 失败请求只有关键词，慢调用只出现在成功请求中。状态为 `collect_evidence`，先补充失败路径上的调用与返回结果。 |

这是小样本演示。两个服务都使用了 `r1`，各自独立计数。输出中的 `root_cause` 仍为 `unknown`。

## 匹配部署版本

所有附加输入使用 `schema: 1`，`start` 与 `end` 必须精确对应最后一个窗口，含起点、不含终点。示例为 UTC 00:10 至 00:15。只接受普通文件，每份最大 256 KiB。使用服务别名和脱敏数据，避免填写仓库地址、凭据、真实请求标识或日志原文。

`--deployments` 必须配合 `--repo`，每次指定一个可信本地 Git 工作树根目录。多仓库环境按仓库拆分清单和帧，分别运行。不要跨仓库按相同标签匹配。

- `deployments` 含 1–1,024 条记录。每条指定窗口中已有的 `service`，以及镜像 `tag`、`digest` 中至少一项。标签只填名称。摘要格式为 `sha256:` 加 64 位小写十六进制。
- 可选的 `builds` 最多 1,024 条。每个唯一摘要对应一个完整的 40 位小写 Git 提交号 `revision`。从可信构建记录导出，另行验证清单来源和部署时间。工具不会访问镜像仓库或验证构建签名。

| `versions[].status` | 证据与处理 |
|---|---|
| `digest_matched` | 摘要命中构建清单。示例 orders 的提交号为虚构值，命中清单仍可能在本地找不到源码。 |
| `tag_candidate` | 未取得摘要映射，本地同名 Git 标签可解析到提交。轻量标签和附注标签均可，须另查部署证明。 |
| `ambiguous` | 同服务存在不同部署记录，如示例 payments 的两个标签。按实例或时间拆分后再查。 |
| `conflict` | 本地标签和构建清单指向不同提交，暂停定位。 |
| `unknown` | 缺少可解析的映射，补充构建清单或核对仓库。 |

可追加 [`--frames` 文件](fleet-loop.md#在本机定位-go-栈帧)。只读已提交的 Go 文件，可定位到非 `HEAD` 版本，无需切换分支。未提供部署清单时仍按原有帧规则处理。提供清单后，缺少对应版本、发生冲突或遇到混合部署时不会改用当前分支。帧声明的提交不一致时为 `revision_mismatch`。本地缺少提交或文件时为 `source_unavailable`。成功定位时，摘要映射可得 `revision_matched`，标签仅得 `tag_candidate`。`locations[].commit` 记录该行最近变更，不能证明该次变更引入故障。

## 核对请求和依赖调用

`--requests` 可以单独使用。`requests` 和 `events` 都要提供，允许空数组，上限分别为 1,024 和 2,048。手填结果和事件仅收录末窗报错服务。末窗有日志的来源均可提供带 HTTP 状态的样本。两类记录均填写 `service`、该服务内的匿名 `id`、相对末窗起点的毫秒偏移 `start_ms` 和 `end_ms`。

- 参与关联的请求时长必须为正。`outcome` 取 `failed`、`ok` 或 `unknown`。同服务同编号的重复请求须完全一致，否则拒绝文件。
- 事件填写 `kind`（`mysql`、`redis`、`mq`）和 `signal`（`error`、`slow`、`keyword`）。使用已确认的信号类型。事件须完整落在同服务同编号的请求区间内。允许零时长事件，请求结束时刻的点不计入。
- 应用错误日志可用 `kind=application`、`signal=error` 记录。`in_request` 统计去重后落入对应请求区间的事件数，包括业务结果未知的请求。同一请求可以有多个事件。`at_request_end` 是 `time_mismatch` 的子集，单列时间戳恰好等于请求结束时刻的点事件。先核对时间精度与时间戳来源，不能把应用错误当成依赖错误。
- 在 `request_checks` 分别查看失败和成功请求的关联数量。完全重复的事件去重。同一请求同一类别的异常或慢调用只增加一次关联请求数。`errors` 和 `slow` 统计失败请求内的调用事件。各类别共享请求分母，不要跨类别相加。
- `unlinked`、`time_mismatch`、`unknown_events` 和 `keywords` 保留观测缺口。没有请求样本显示 `no_requests`，缺少成功对照时不能估算两组差异。

`--repair` 在本地生成 `repairs`，包含证据、核查前提、有条件的修改建议及回归测试。只在失败请求内确认依赖错误时给出该类候选。慢调用、关键词、历史案例或相同时间的堆栈帧都不能单独证明故障。审核前确认部署版本、请求调用点和异常传播路径。

## 云端数据边界

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --requests examples/fleet/requests.json --repair \
  --evidence examples/fleet/evidence.json --review preview
```

预览不调用模型。查看 `investigation.hypothesis.preview` 中的 `request_sample`。只有提供请求样本和补证源（`--evidence` 或 `--collector`）并显式开启 `--review ollama-cloud` 的假设选择，才可能发送这组统计。按依赖类别汇总失败、成功、未知请求数及失败和成功中的关联数。仅开启 `--repair` 不会发起模型调用。代码、标签、摘要、提交号、服务别名、请求编号及逐条时间区间均留在本地。完整本地报告可能含定位信息，分享前另行检查。云端请求可能计费，参见[轮次预算](fleet-loop.md#核查轮次)。

启用云端核查前，请先在同一份静态输入上预览。`observations` 可含预期拒绝、疑似故障、未分类、完整关联请求、仅同编号线索和缺口条数，另含可选的就绪和覆盖身份数、总样本数、未知数、2xx 业务失败数和精度受限事件数。它涵盖无错误日志的 HTTP 样本，`request_sample` 仅汇总有错误日志且可核对区间的请求。两者有重叠，不能相加。原始业务码、服务映射、时间戳和请求明细都不发送。即使模型停止核查，`--repair` 仍会为观察到的 2xx 业务失败生成核查项。

## English

Run the first command from the repository root with the fictional fixtures. Default execution is offline. Omit `--format text` for JSON. The orders sample has one failed request with both a Redis error and a slow call. It contributes one linked failure and produces a `candidate`. For payments, only the successful request has a slow MySQL call. The failed request has a keyword, so the result is `collect_evidence`. The two services reuse `r1` without sharing a request. Root cause stays unknown.

### Deployment and source evidence

Use regular files up to 256 KiB with schema 1 and the exact final window, start inclusive and end exclusive. Use aliases and remove sensitive identifiers. Pair `--deployments` with `--repo` pointing to a trusted local Git working tree root. Split different repositories into separate runs.

- [Deployments](../examples/fleet/deployments.json) contain 1–1,024 entries. Supply a known service and at least one image tag or digest. A digest uses `sha256:` and 64 lowercase hex digits. Optional `builds` map up to 1,024 distinct digests to 40-character lowercase Git commit IDs. Verify build provenance and time independently.
- Read `versions`. The fictional orders digest matches a manifest entry (`digest_matched`) even though the commit is synthetic. A local lightweight or annotated tag alone is a `tag_candidate`. Different deployment records for payments are `ambiguous`. A tag that disagrees with the manifest produces `conflict`. Missing mappings yield `unknown`.
- Add [Go frames](fleet-loop.md#english) with `--frames`. Committed objects can be read at a non-HEAD revision without checkout. An absent, ambiguous or conflicting mapping prevents fallback to HEAD. A frame revision mismatch blocks lookup. Missing objects give `source_unavailable`. A resolved function can be `revision_matched` for a digest mapping, or `tag_candidate` for a tag. Line history is a lead only.

### Request checks and human review

[Request samples](../examples/fleet/requests.json) require both arrays, with at most 1,024 requests and 2,048 events. Manual outcomes and events require final-window errors. HTTP samples only require observed logs. Match by service and anonymous ID, with millisecond offsets from the final window start. Correlated requests have positive duration. Manual samples specify outcome `failed`, `ok` or `unknown`. Conflicting duplicates fail validation. Events use `mysql`, `redis` or `mq` and signal `error`, `slow` or `keyword`. Require full containment. A point at request end falls outside.

An application error can be recorded as `kind=application` with `signal=error` only. `in_request` counts distinct events inside the matching interval even when the business outcome is unknown. `at_request_end` is the subset of `time_mismatch` consisting of point events exactly at the exclusive end. Check timestamp precision before interpreting those counts. These events stay local and never establish a dependency failure.

Read `request_checks` within each family. Deduplicated errors and slow calls link a request at most once per family. Shared denominators must not be added across families. Distinguish unlinked events, time mismatches, keywords and unknown outcomes from negative results. `--repair` generates local review checklists in `repairs`. Only a dependency error inside a failed request supports a candidate. Verify the deployed version and error path before applying any change. No patches or tests are executed.

The second command previews locally. When request samples and an evidence source are both present, only explicit cloud hypothesis selection can transmit `request_sample`. It contains per-family counts of failed, successful and unknown requests plus linked failures and successes. Service and request IDs, exact intervals, source and build metadata stay local. Check local output before sharing. Review [model costs and limits](fleet-loop.md#english) before opting in.

Preview the same static inputs before opting in. The optional `observations` object may also count rejections, suspected failures, unclassified results, linked requests, same-ID leads and gap items. It includes counts of ready and covered identities, samples, unknown outcomes, 2xx business failures and precision-limited events. It includes HTTP samples from quiet sources. Do not add it to the overlapping `request_sample` counts. Raw outcome codes, source mappings and intervals remain local. A model stop cannot suppress a local business check.
