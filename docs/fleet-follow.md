# 跨服务递归补查 / Bounded cross-service follow-up

`--follow-depth` 取 1–4，配合 `--follow-file` 或 `--follow-collector` 其中一个使用。静态文件和采集器响应共用以下协议。对应[窗口样例](../examples/fleet/windows.json)、[失败请求](../examples/fleet/requests.json)和[追踪样例](fleet-trace.md)的首个 JSON。

```json
{
  "schema": 1,
  "start": "2026-01-01T00:10:00Z",
  "end": "2026-01-01T00:15:00Z",
  "rows": [
    {"service":"orders","errors":2,"related_services":["payments"]},
    {"service":"payments","errors":8,"related_services":["catalog"]},
    {"service":"catalog","errors":0}
  ]
}
```

`errors` 为该服务末窗报错行数。`related_services` 和 `observed_peers` 可选，分别限于 [`--traces`](fleet-trace.md) 中该服务已核实的关联服务和仅同编号观测。省略数组表示沿用对应的已有线索，空数组表示本轮不继续查这一类。不能从同编号观测提升为调用关系。缺少某服务的汇总时不返回该行。

采集器每轮接收一行 JSON，例如 `{"schema":1,"start":"2026-01-01T00:10:00Z","end":"2026-01-01T00:15:00Z","services":["orders"]}`。响应只能包含本轮指定的服务。

## 本地复现

把上述 JSON 保存为 `follow.json`，将[追踪样例](fleet-trace.md)中的第一份 JSON 保存为 `traces.json`。在项目根目录运行。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --requests examples/fleet/requests.json --traces traces.json \
  --follow-depth 3 --follow-file follow.json
```

示例分三层补查 `orders → payments → catalog`，末窗错误行分别为 2、8、0。`follow.steps` 内的 `from` 记录补查从何处展开，不代表直接调用或故障传播。`related_services` 可能包含多跳下游。路径经过任意一次 `observed_peers` 都会标记 `hint_only`，仅作为补查线索。两条路径在同一层汇合时优先使用明确关联。

- 入口为第 1 层。从未被其他节点指向的失败请求服务开始。剩余未覆盖的闭环按别名顺序选入口。每个服务最多查一次，最多 32 个服务，最多 4 层。`repeated` 统计重复到达，`cycle_edges` 统计已探索关系的回边。分支汇合不会自动计作循环。
- 静态文件只能包含失败请求服务和已授权的关联或观测服务，每个服务至多一行。响应最多 256 行、256 KiB。拒绝未知字段、重复键、无关服务、越权关系和错误时间窗。若计数与窗口不一致则标记 `mismatch`，缺行或原窗口缺失为 `missing`。这两类都停止该分支。明确的 0 表示零报错行，仍可核对业务失败。
- `stop` 可为 `no_failures`、`preview`、`exhausted`、`depth_limit` 或 `node_limit`。`exhausted` 表示没有下一批可查服务，仍需检查每行状态及 `unvisited_failure_services`。未查服务、缺失计数或仅同编号均不能作为恢复依据。
- 指定 `--follow-collector /absolute/path` 时，每层执行一次已审核的只读程序，不传参数，不经 shell。每次最多 20 秒，整轮最多 45 秒。`--review preview` 只展示第一批别名，不运行采集器。程序仅继承可用的 `PATH`、`HOME`、`SSH_AUTH_SOCK`，仍拥有当前用户的系统权限。仅选择可信且具备只读权限的程序。不要在响应中附加请求编号、凭据或原始日志。

## English

Save the first JSON example in [the trace guide](fleet-trace.md) as `traces.json` and the JSON above as `follow.json`. Run the command above to check `orders → payments → catalog` in three rounds. Their final-window error-line counts are 2, 8 and 0. The `from` field describes the search, not a direct call or proof of causality.

Use `--requests` and `--traces` with `--follow-depth 1` through `4` and exactly one of `--follow-file` or `--follow-collector`. The entry layer starts at 1 with failed request services that have no incoming links. Uncovered cycles get a deterministic entry. Every service is checked at most once, with a total budget of 32 services. Convergence counts as a repeat and need not be a cycle.

The file and collector responses use the same final window and schema. Return at most one row per service, up to 256 rows and 256 KiB. Each `errors` count must match the final window. Missing rows and count mismatches stop that branch. Zero is an observation. Only failed request services and existing trace targets are eligible. Optional `related_services` and `observed_peers` may narrow the corresponding lists for that service. Omit a list to keep it, or supply `[]` to stop following that category. Any path through a sighting remains `hint_only`. An exhausted queue may still have coverage gaps.

A collector receives a single JSON line with `schema`, `start`, `end` and `services` on stdin. Only requested services may be returned. Use an absolute path to a trusted read-only executable. It runs once per layer with no arguments, up to 20 seconds per invocation and 45 seconds overall. Only available `PATH`, `HOME` and `SSH_AUTH_SOCK` are inherited. The executable still has the user's OS permissions. Preview mode plans the first batch without running it. Keep request identifiers, credentials and raw logs out of all responses.
