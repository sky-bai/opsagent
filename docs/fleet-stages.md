# 业务环节耗时分析

[连续超时补查](fleet-burst.md#连续超时的自主补查) · [English](#english)

当第一步远程调用耗时接近整个请求的超时预算时，哪个业务环节花的时间最长？配置分段计时后，OpsAgent 会在 `deadline_chain` 达到 `checked` 时，自动查询同一 30 秒窗口内的业务环节记录。

## 配置和日志

把以下片段合入 `--burst-config` 指定的文件，与已有的 `deadline_chain` 同级。示例沿用虚构订单服务的库存预留流程。配置 2 至 8 个不同环节，每个环节都要指定编号、中文用途、仓库相对 Go 路径、正整数行号和函数名。

```json
{
  "business_stages": [
    {"id":"pool",   "label":"获取数据库连接", "file":"inventory/reserve.go", "line":18, "function":"Reserve"},
    {"id":"begin",  "label":"开启事务",       "file":"inventory/reserve.go", "line":24, "function":"Reserve"},
    {"id":"lock",   "label":"锁定库存记录",   "file":"inventory/reserve.go", "line":30, "function":"Reserve"},
    {"id":"read",   "label":"读取可用库存",   "file":"inventory/reserve.go", "line":36, "function":"Reserve"},
    {"id":"write",  "label":"写入预留数量",   "file":"inventory/reserve.go", "line":42, "function":"Reserve"},
    {"id":"commit", "label":"提交事务",       "file":"inventory/reserve.go", "line":48, "function":"Reserve"}
  ]
}
```

在 `deadline_chain.rpc_service` 指定的服务中，沿用入口请求的 `traceid`，填写 `method` 为完整的 `deadline_chain.rpc_method`。每个请求的每个环节只记录一次非负的汇总耗时。下例表示某次请求获取数据库连接用了 18.5 毫秒。

```json
{"service":"worker","method":"/shop.Inventory/Reserve","traceid":"demo-order-001","business_stage":"pool","stage_ms":18.5}
```

只比较计时边界明确的环节。例如，若开启事务的调用内部会获取连接，应单独测量两段，避免重复计算。

编号可选 `pool`、`begin`、`lock`、`read`、`write`、`commit`、`rollback`、`other`，按执行顺序配置。版本变更时先复核行号和执行顺序。标签、文件、行号或方法来源有歧义时，不会给出确认版本的修改点。示例中的业务名和源码路径仅用于本机配置，不发送到日志平台。查询使用服务、已授权的路由、报错位置、RPC 方法和环节编号。日志原文、SQL、追踪编号和请求参数不返回。

## 如何判断

- 仅当同一请求的每个配置环节都恰好有一条有效计时记录时，才纳入比较。缺失值保留未知。
- 逐个请求找出唯一耗时最长的环节。并列最长时，任何环节都不得票。
- 至少有 5 个完整请求，且同一环节在超过半数的完整请求中唯一最长，才将其列为瓶颈候选。例如，10 个完整请求中需要至少 6 个。否则显示未定位。

不要用不同样本的中位数相减来估算缺失耗时。优先核对事故时部署的提交和对应源码位置。仅按 Git 标签匹配的版本仍属候选。定位耗时最长的环节后，还需验证具体原因。

## 补查与结果

在 `burst.deadline_chain.business_stages` 中查看结果。入口请求时间和第一步服务端时间按同一追踪对齐，要求第一步有唯一的收发记录。`rpc_at_least_90pct` 表示第一步耗时达到入口耗时九成的请求数，分母为 `rpc_pairs`。服务端完成可能晚于入口超时，该比值不用于推算剩余时间。环节计时内的零值以样本数为准，未知环节只有编号。

- `candidate` 表示已找到完整样本中的候选，若有仅第二步报超时的对照组，会额外查询这个环节在对照组中的独立计时。对照也是慢请求，不能当作健康基线。
- `insufficient`、`no_majority` 表示完整样本不足或没有多数。若先前发现提交超时，则单独查看恰有一次提交超时且包含有效耗时的请求。只报告样本数和最长语句耗时，不能拿它填充分段。
- `unavailable` 或 `follow_up: partial` 表示采集失败或返回值未通过核对。每种情况均保留原先的证据，不把未知值当零。实时无法取证时上层标为部分完成，离线回放则拒绝错误输入。

额外两步共用 12 秒。返回值为单行聚合，最多 4096 字节。采集器需原样保存程序传入的 `chain_stages_` 和 `chain_details_` 步骤标识（包括摘要）。公开测试只含虚构数据，可运行 `go test ./internal/app -run 'TestBurstStage' -count=1`。

## English

Add the fictional `business_stages` example above alongside `deadline_chain` in the file passed to `--burst-config`. Define 2–8 distinct stages with an ID, a short Chinese label, a repository-relative Go file, a positive line number and a function name. Once the chain reaches `checked`, OpsAgent checks the same 30-second window.

Have `deadline_chain.rpc_service` emit one nonnegative duration in milliseconds per request and stage. Reuse the entry request’s `traceid`, set `method` to the reviewed RPC method, and set `business_stage` to the configured ID. Measure separate intervals to avoid double counting.

Only requests with exactly one valid measurement for every configured stage qualify. A stage must be uniquely slowest in more than half of at least five complete requests. Ties count toward the denominator but give no stage a win. Otherwise the bottleneck remains undetermined.

Leave missing measurements unknown. Never subtract medians from different samples. Check source locations against the deployed commit. A tag alone identifies only a candidate version. The slowest stage still needs investigation to establish the root cause.
