# OpsAgent 使用手册

[定时采集、告警、云端分析、群通知与本机控制台](monitor.md) · v0.4.0

[返回首页](../README.md) · [English quick start](guide.en.md) · [架构与扩展](../ARCHITECTURE.md) · [设计说明](../DESIGN.md) · [贡献指南](../CONTRIBUTING.md)

OpsAgent 通过只读工具检查接口延迟、连接池、慢 SQL、消息积压、网络与主机指标。每份报告保留取证顺序、缺失数据、可疑方向和建议的验证步骤。当前为早期开发预览，内置样例均为虚构数据。默认使用离线规则，可选启用模型辅助排查。

[![CI](https://github.com/sky-bai/opsagent/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/sky-bai/opsagent/actions/workflows/ci.yml) · [Apache-2.0](../LICENSE) · [开发路线](../ROADMAP.md) · [变更记录](../CHANGELOG.md) · [安全报告](../SECURITY.md) · [第三方声明](../THIRD_PARTY_NOTICES.md)

[快速开始](#第一次运行) · [Go SDK](#go-sdk) · [配置](#采集配置) · [监控采集演示](#模拟监控采集) · [本机 HTTP 服务](#本机-http-服务) · [根因分析](#根因分析实验) · [离线评估](#复核结果评估)

以下命令以仓库根目录为起点，另有说明时再切换目录。

## 第一次运行

[Nginx 访问日志格式](../examples/nginx) · [应用日志、敏感信息脱敏、Linux 采样与联合排查](../examples/incident)

**先选版本。** 本页跟随 `main`。[v0.4.0 下载页](https://github.com/sky-bai/opsagent/releases/tag/v0.4.0)对应[发布时的使用说明](https://github.com/sky-bai/opsagent/blob/v0.4.0/docs/guide.md)。命令行程序包含 `drill`、`replan` 和 `team`。[独立 MCP 示例](../examples/mcp-stdio)需使用 Go 1.25+ 从源码单独构建。

在下载页选择 Linux 或 macOS 的 amd64、arm64 压缩包，按[安装与升级说明](../RELEASING.md)校验后运行 `./opsagent -case slow`。Linux amd64 也可用离线回放镜像。

```sh
docker run --rm --read-only --network=none ghcr.io/sky-bai/opsagent:v0.4.0 -case slow
```

### 对照三份报告

用解压得到的程序运行以下命令。使用源码时，把 `./opsagent` 换成 `go run ./cmd/opsagent`。三个样例均使用内置虚构数据，无需模型、账号或运行中的服务。

| 命令 | 核对输出 | 可以得出的结论 |
| --- | --- | --- |
| `./opsagent -case slow -json` | 接口 P95 从 120 升至 3,200 ms，首条建议引用 `db` 和 `sql` | 优先核查数据库路径，根因仍需确认 |
| `./opsagent -case missing -json` | `missing` 列出 `logs`、`db`、`sql` | 缺少证据，不能将未知值当作零 |
| `./opsagent -case quiet -json` | `evidence` 只有 `api`，P95 为 145 ms | 入口未触发阈值，其他组件尚未检查 |

在当前源码根目录，有 Bash 和 jq 时可用 `bash scripts/check-quickstart.sh ./opsagent` 自动核对上述结果。脚本也接受解压后程序的绝对路径。若结果不符，请按[贡献指南](../CONTRIBUTING.md)提供版本、完整命令、预期和实际字段，只使用虚构数据。

[单服务 CRI 容器日志、增量读取与轮转缺口](../examples/cri)

[业务失败与 HTTP 状态分开统计](../examples/outcomes) · [运行资源实测](resources.md)

### 持续偏慢的接口（源码版）

在仓库根目录回放[案例 001](../examples/incidents/device-command-polling)，比较相同输入的两种判定。v0.4.0 下载包未包含这个选项。

```sh
go run ./cmd/opsagent -file examples/incidents/device-command-polling/incident.json
go run ./cmd/opsagent -file examples/incidents/device-command-polling/incident.json --api-p95-ms 1500
go run ./cmd/opsagent diagnose --file examples/nginx/timed.jsonl --duration 30m --route '/orders/:id' --api-p95-ms 1500
```

P95 从 1,700 变到 1,710 毫秒，相对增幅不足一倍。第一条命令保持原结果。第二条命令把 1,500 毫秒设为目标，报告连续两窗达到阈值，并列出仍需补齐的证据。仅凭这两个数值不能判定轮询或数据库故障。

| 前一窗 | 当前窗 | 绝对阈值信号 |
| --- | --- | --- |
| 低于目标 | 达到或高于目标 | P95 达到绝对阈值 |
| 达到或高于目标 | 达到或高于目标 | 连续两窗 P95 达到绝对阈值 |
| 任意有效值 | 低于目标 | 无 |

`--api-p95-ms` 接受 1 到 1,000,000,000 的整数毫秒值，默认关闭。相对规则（至少 500 毫秒且至少翻倍）与 5xx 规则始终独立判断。仍需完整的双窗数据和大于零的前窗 P95。前窗为零时 Nginx 回放只给统计，快照校验拒绝该基线，[监控](monitor.md)标记缺失。

第三条命令按路由模板过滤，在 `previous`、`current` 两窗展示样本量、P50、P95、P99。对耗时升序排列，选第 `ceil(p × n / 100)` 个值，从 1 开始计数。当前窗只有三个请求，P95 和 P99 都是最大值，不能推断长期尾延迟。P50 和 P99 只用于汇总，严格快照仍只接收原有 API 字段。

Go SDK 用 `client, err := sdk.New().WithAPIP95ThresholdMS(1500)`，检查错误后调用 `client.DiagnoseJSON(ctx, raw)`。新客户端继承已注册的数据源，原客户端配置不受影响。

### 从源码运行

使用 Go 1.22 或更高版本。首次构建会获取 [Go 模块依赖](../go.mod)。以下演示不需要监控账号、模型密钥或单独的数据库。

```sh
git clone https://github.com/sky-bai/opsagent.git
cd opsagent
go run ./cmd/opsagent -case slow
```

订单接口变慢时，程序会列出实际检查的指标、怀疑的方向和下一步验证方法。以下为终端输出节选。

```text
OpsAgent · orders-api · 模拟数据 slow · 离线规则
2026-01-08T14:00:00+08:00 ～ 2026-01-08T14:15:00+08:00
发现排查线索，根因尚未确认

排查方向与验证方法
[db + sql] 连接池等待与慢 SQL 增多同时出现，优先排查数据库路径
  → 对照慢请求的连接等待与 SQL 执行耗时，再查锁等待和事务持续时间。
```

```mermaid
flowchart LR
    source["自定义 Provider"] --> collect["校验服务与时间窗"]
    collect --> snapshot["标准快照"]
    file["内置样例或脱敏文件"] --> snapshot
    snapshot --> engine["只读排查引擎"]
    engine --> report["证据、缺失项与验证建议"]
```

外部 Go 项目可以直接调用 [SDK](#go-sdk)，也可通过[数据源接口](../pkg/provider/provider.go)提供单窗指标。主命令入口为 [cmd/opsagent](../cmd/opsagent/main.go)，使用 `go build -o opsagent ./cmd/opsagent` 构建。下文的 `go run .` 保留兼容。HTTP 演示仅供本机试验，接入自有数据前请阅读[安全说明](../SECURITY.md)。

在默认场景里，接口 P95（第 95 百分位响应时间）由 120 ms 变为 3200 ms，主机 CPU 为 32%。日志出现 86 条连接等待超时，连接池占用 98/100，慢 SQL 从 3 条增至 156 条。可以优先检查数据库路径。要确认这些慢查询是否影响了具体请求，还需要请求追踪记录和 SQL 耗时明细。

| 场景 | 回放命令 | 离线规则实际读取的工具 |
| --- | --- | --- |
| [接口变慢](../examples/slow.json) | `go run . -case slow` | api → host → logs → db → sql |
| [Linux I/O 压力](../examples/linux-disk.json) | `go run . -case linux-disk` | api → host → linux → logs → db → sql → network |
| [出口与丢包](../examples/linux-net.json) | `go run . -case linux-net` | api → host → linux → logs → db → sql → network |
| [应用连接池占满](../examples/mysql-pool.json) | `go run . -case mysql-pool` | api → host → logs → db → sql → mysql |
| [事务与锁等待](../examples/mysql-lock.json) | `go run . -case mysql-lock` | api → host → logs → db → sql → mysql |
| [Redis 缓存异常](../examples/redis.json) | `go run . -case redis` | api → host → logs → db → sql → redis |
| [接口报错](../examples/errors.json) | `go run . -case errors` | api → host → logs → network |
| [消息队列积压](../examples/mq.json) | `go run . -case mq` | mq → host → logs |
| [带宽异常](../examples/network.json) | `go run . -case network` | network → host |
| [证据缺失](../examples/missing.json) | `go run . -case missing` | api → host → logs 缺失 → db 缺失 → sql 缺失 |
| [入口平稳](../examples/quiet.json) | `go run . -case quiet` | api，停止 |

## 协作排查实验

从源码运行，使用虚构订单快照。下面四个命令可分别运行，默认不请求模型。它们演示不同环节，没有把排查报告自动写入经验库或发给工单系统。

### 双专家与调度

```sh
go run . team
go run . team -budget 6 -first database
go run . team -budget 6 -fault cache -json
```

[单体](../internal/app/replan.go)与[双专家](../internal/app/team.go)每组享有相同的 1～7 次读取预算，默认五次。两个进程内规则智能体共用一次日志读取，各自维护待办。调度器串行轮流分配剩余机会。默认单体查到了回源量，协作组查到了连接池。`-fault cache|database` 只模拟协作组专属读取失败，失败占用一次机会，其他分支可继续。`steps` 记录尝试，`report.evidence` 记录已返回的观测，`missing`、`unavailable`、`pending` 分别表示缺数据、读取失败和未读。

### 按需查阅已确认的旧案

```sh
store="$(mktemp -d)/orders.db"
go run . experience -store "$store" -action save -topic cache -confirmed
go run . experience -store "$store" -action save -topic database -confirmed
go run . experience -store "$store" -budget 3
go run . experience -store "$store" -case cache
go run . experience -store "$store" -case control
go run . experience -store "$store" -scope other
go run . experience -store "$store" -action forget -topic cache -confirmed
```

[经验库](../internal/app/experience.go)只保存两份预设案例。使用独立的本地 bbolt 文件，`lab` 和 `other` 用于演示键隔离，不提供身份认证。有效期 `-ttl` 默认 24h，上限 720h。过期不返回历史内容，删除只移除指定键。已读观测决定跳过检索或查询一个主题，低命中率且有超时优先查缓存，否则有连接池等待才查数据库。建议由模板生成，旧案不能证明当前根因。

### 技能和审批

```sh
go run . skill -budget 4
go run . skill -case missing
go run . skill -decision repeat
```

[核实回源技能](../internal/app/skill_gate.go)读取本轮离线单体取证历史，仅在超时、命中率低和回源增长同时有证据时生成模拟工单提案。`-decision pending|approve|reject|expired|repeat` 演示审批。提案在虚构窗口结束五分钟后过期。每次运行从头开始，重复提交保护限于本进程。无真实工单、外部写入或生产权限。

### 同题比较

```sh
go run . compare -budget 5
```

[比较器](../internal/app/compare.go)以 4 个固定样例对照固定顺序、动态规则、缓存优先协作和数据库优先协作。每行记录路径、停止原因、请求数、已知词元和本次执行纳秒数。`cache` 的 `follow_up` 要求查到缓存和回源，`coverage` 要求查到缓存和连接池。其他样例两列使用相同判据。`control` 查到连接池和慢查询，`normal-hit` 查到缓存和连接池，`missing` 明确发现缓存观测缺失且查到连接池。判据衡量证据覆盖，无法推算真实故障准确率。耗时含决策、读取和报告生成，排除样例构建、启动与序列化。

只有显式使用 `compare -live -models <模型名1>,<模型名2>` 才会在原有四组外增加两组 Ollama Cloud 单体排序，使用本机 `OLLAMA_API_KEY`，最多八次可能计费的请求。输入沿用下方 `replan` 限制，模型须支持相应参数。未触发重排的样例没有模型调用。保留失败行并核对 `stop_reason`，已知词元不代表实际账单。请勿把凭据放入命令参数。

## 动态任务规划

从当前源码运行 [replan](../internal/app/replan.go)，观察新证据怎样改变同一笔读取预算的用途。默认在进程内执行离线规则，只读内置样例。不会调用 MCP、模型或现场系统。

```sh
go run . replan -static
go run . replan
go run . replan -case control
go run . replan -case normal-hit
go run . replan -case missing
go run . replan -budget 7 -json
```

所有场景以虚构订单快照为基础。本命令专用的日志计数、Redis 组和回源计数都是教学数据。初始计划为 `api → host → logs → db → sql`。离线策略将新检查提到最前，保留尚未读取的旧项。

| 模式或场景 | 默认五次读取的最后两步 | 解释 |
| --- | --- | --- |
| `-static` | db → sql | 忽略新增分支，执行固定清单 |
| `cache`（默认） | redis → origin | 日志出现 1,286 条 Redis 超时，命中率 60%，核对带回源标记的查询量 |
| `control` | db → sql | 只把 Redis 超时计数改成 0，保留原计划 |
| `normal-hit` | redis → db | 只把命中率改成 98%，未触发低命中率分支 |
| `missing` | redis 缺失 → db | 缺失消耗一次读取，不代入零值 |

`origin` 是独立的应用计数，前窗 80、当前 1,600。窗口上升不能证明具体超时导致回源。`-budget` 限制总读取次数（1～7），`pending` 为尚未检查，`report.missing` 为读过却无数据。`revisions` 保留修改前后的顺序。新线索出现时若预算正好耗尽，只登记待查项，跳过排序。

**可选云端重排**　仅在明确允许发送内置虚构数据时，运行 [macOS 隐藏输入脚本](../scripts/ollama-cloud-replan.zsh) `./scripts/ollama-cloud-replan.zsh`。它调用 `replan -live -json`，通过 `OLLAMA_API_KEY` 向 Ollama Cloud 发送已读观测、候选和剩余次数，最多两次，可能计费。密钥不写进参数或聊天。模型只能完整重排获准的检查，不能增加、遗漏、重复或重做已读项。`source=model` 表示通过校验。无效计划、云端错误、用量未知或累计已知词元达到 1,200 时停止，最后一次响应可能超过阈值。查看 `stop_reason` 判断停止原因，进程正常输出报告不保证模型成功。

## 端到端故障演练

从当前源码运行 [drill](../internal/app/drill.go)。默认一次回放接口慢、接口报错、消息积压和网络异常。输入为虚构快照，函数选择由离线策略模拟，模型请求为零。无需启动服务。

```sh
go run . drill
go run . drill -case slow -json
go run . drill -case slow -max-rounds 1
go run . drill -case missing
```

每个场景只取证一次。`loop.report.evidence` 按执行顺序保留观测，`loop.rounds` 记录多候选分支的选择和历史线索，`review` 复用这份证据列出假设、局限与下一步。首选是规则给出的验证顺序。历史症状匹配也不能证明本次根因。

- `自动` 表示入口或唯一选项，`rules` 表示固定规则，`demo` 表示模拟的函数选择。每次最多 1～3 次模拟选择，达到预算后仍按规则完成基本检查。
- `checks_complete` 表示本轮基本检查完成。`missing_evidence` 表示缺少证据，暂不排序。`no_candidate` 表示没有可排序的假设。
- `-json` 始终输出数组。`-file` 使用一个本地脱敏快照，禁用内置历史。`drill` 不支持 `-live`。从仓库根目录可直接衔接[阿里云离线示例](../examples/sdk-client/aliyun)。

```sh
snapshot=$(mktemp)
(cd examples/sdk-client && go run ./aliyun -snapshot) > "$snapshot" &&
  go run . drill -file "$snapshot"
```

上面的快照缺少主机、连接池和慢 SQL 数据。报告保留网络观测并要求补证。更详细的专项诊断示例仍需独立运行。

## Go SDK

在 Go 服务中直接导入 [pkg/sdk](../pkg/sdk/sdk.go)，传入同一服务、同一时间窗的指标。客户端使用进程内的离线规则，无需启动服务或配置模型。当前为预览接口。外部 Go 模块可用 `go get github.com/sky-bai/opsagent/pkg/sdk@v0.4.0` 固定版本。用[独立示例模块](../examples/sdk-client/main.go)从本地源码试用。

```sh
cd examples/sdk-client
GOWORK=off go test -mod=readonly ./...
GOWORK=off go run -mod=readonly .
```

示例的 [go.mod](../examples/sdk-client/go.mod) 用 `replace` 指向仓库根目录，`v0.0.0` 只是占位符。示例中 `orders()` 构造一份 `sdk.Snapshot`。在已有返回 `error` 的函数内可以这样处理。

```go
client := sdk.New()
report, err := client.Diagnose(ctx, orders())
if err != nil {
    return err
}
if len(report.Missing) > 0 {
    fmt.Println("待补数据", report.Missing)
}
for _, finding := range report.Findings {
    fmt.Println(finding.Sources, finding.Hypothesis, finding.Verify)
}
return nil
```

- 已有原始 JSON 时直接调用 `client.DiagnoseJSON(ctx, raw)`，保留重复键和 `null` 检查。原始 JSON 或 Go 快照编码后最多 64 KiB。输入字段与[虚构快照](../examples/slow.json)一致。
- 输入无效可用 `errors.Is(err, sdk.ErrInvalidSnapshot)` 判断。请求取消和超时保留上下文错误。出现错误时报告为零值。
- 缺整组时省略该键。被查到的缺组列入 `Missing`。已提供的组要填全所需字段，零计数按实际值填写。`Evidence` 记录取证顺序，`Findings` 提供待验证的假设。`Status` 和 `Window` 仅用于显示。
- 客户端可并发复用。调用期间保持输入只读，返回的报告归调用方独立使用。`Diagnose` 和 `DiagnoseJSON` 只读本次输入。仅显式调用 `Collect` 时才访问注册的数据源。

### 核对一笔慢请求

在源码根目录运行。默认离线，使用[内置虚构链路](../internal/app/trace_samples.jsonl)和独立构造的计时、错误明细。无需日志平台或模型。

```bash
go run ./cmd/opsagent trace-loop -case parallel
go run ./cmd/opsagent trace-loop -case retry
go run ./cmd/opsagent trace-loop -case missing
```

先看 `rounds[].allowed` 和 `call`。Go 保留有链路、耗时至少 1000 毫秒或返回 5xx 的样例请求，离线策略优先选最慢的一笔。读取后，Go 根据当前链路里的节点重新生成候选。每轮还允许 `finish`。节点编号只对本次选中的请求有效。

| `-case` | 离线路径 | 如何解读 |
| --- | --- | --- |
| `parallel` | `inspect_trace(r1) → db_timing(n3)` | 4000 毫秒中有 3000 毫秒在等连接，下一步核对连接占用。 |
| `sql` | 同上 | 同一份链路摘要，独立计时显示语句阶段占 3700 毫秒。 |
| `missing` | 同上 | 缺少计时，`insufficient_evidence`，不补零。 |
| `retry` | `inspect_trace(r2) → attempt_error(n2)` | 首次 503，重试 200。核对首次尝试的上游超时。 |
| `quiet` | 无 | `no_candidates`，即使指定 `-live` 也不请求模型。 |

`checked` 只表示取到了明细。用 `-max-rounds 1` 查看补查前能掌握哪些事实。`next_check` 是 Go 给出的建议，程序不会执行建议中的操作。

可选的 `-live` 会使用本机环境变量 `OLLAMA_API_KEY` 向 Ollama Cloud 发送最多两次可能计费的请求。输入仅含虚构请求别名、状态、耗时和已读节点摘要。Go 逐轮校验[工具名和参数](../internal/app/trace_functions.go)，拒绝越界调用，不自动重试。`-token-limit` 默认 1200，按已返回的用量决定能否继续，单次请求可能超过该值。用量未知时不再发起下一次请求。此命令不接受文件、外部链路编号或数据库地址，不会改变服务模式。

[MCP 标准输入输出服务端](../examples/mcp-stdio)通过独立进程提供接口、连接池和慢查询指标。使用 Go 1.25+ 的独立模块，限定内置虚构快照，无需模型或云账号。包含独立客户端与越权参数测试。

[MCP 客户端离线演练](../examples/sdk-client/mcpwalk)用三对 JSON-RPC 消息演示发现能力、列举工具和查询连接池指标。进入 `examples/sdk-client` 运行 `go run ./mcpwalk -json` 查看报文。进程内模拟，无需启动服务或模型。

[阿里云离线适配器](../examples/sdk-client/aliyun)读取虚构的云监控分页与日志服务汇总，核对服务、时间窗口和单位，再通过公开 SDK 生成可回放的快照。无需云账号。

[网络诊断](../examples/sdk-client/netdiag)用 11 组离线样例区分公网出口压力、限速丢包和连接异常。另可运行本机 HTTP 回环实验，比较首字节到达前后的延迟。

[消息队列诊断](../examples/sdk-client/mqdiag)用离线样例区分生产突增、消费变慢和失败重试。对照分区积压和死信数量，判断何时能估算清空时间。

[Redis 诊断](../examples/sdk-client/redisdiag)用 11 组离线样例区分热键、大键、过期、淘汰与客户端排队。比较同样 60% 的命中率下，MySQL 回源量为什么会向相反方向变化。

[慢查询分析](../examples/sdk-client/slowsql)用九组耗时相同的订单更新记录，对照执行计划、实际检查行数与行锁等待区间，区分扫描量大、等待时间长和证据缺失。

[代码关联](../examples/sdk-client/codecorr)在临时 Git 仓库编译一个 Go 示例，核对支付请求的运行时调用栈与部署提交。看看新版的同一行为什么会指向另一处调用。

[事务与请求关联](../examples/sdk-client/txcorr)用八组离线样例，把一条阻塞记录对应到历史事件和应用请求尝试。比较连接复用、事件缺失与关联冲突时应保留的证据。

[MySQL 锁等待分析](../examples/sdk-client/lockwait)从脱敏的事务等待关系构建有向图，区分直接等待、间接影响、多个阻塞方与循环等待。快照不完整时保留已知关系并建议补采。

[连接池诊断实验](../examples/sdk-client/pooldiag)用七组并发场景对照满载、排队、事务占用、未归还连接和模拟锁等待。比较连接上限为 2 和 6 时，同一批请求分别在哪里等待。

[数据库计时实验](../examples/sdk-client/dbtiming)使用 Go 连接池和内存驱动，分别测量获取连接、查询返回、读取结果和归还连接。用五个离线场景区分池内排队、建连延迟和未执行的阶段。

### 接入自定义数据源

[请求关联示例](../examples/sdk-client/correlation)按链路标识还原网关和应用的调用关系，区分重复导出和重试，用直接子调用的时间并集解释并行耗时。

[访问日志回放示例](../examples/sdk-client/accesslog)从标准输入读取虚构应用 JSON 或网关文本，统一时间和耗时单位，核对两个窗口的目标请求数，再生成离线诊断报告。

在外部 Go 模块中实现 [provider.Provider](../pkg/provider/provider.go)。每次 `Fetch(ctx, q)` 只返回一个服务、一个区间的聚合指标。以下片段假定 `source` 已实现该接口，所在函数返回 `(sdk.Report, error)`。

```go
client, err := sdk.New().WithProvider("primary", source)
if err != nil {
    return sdk.Report{}, err
}
snapshot, err := client.Collect(ctx, sdk.CollectionRequest{
    Provider: "primary", Service: "orders-api", Entry: "api",
    Minutes: 15, At: time.Date(2026, 1, 8, 6, 17, 0, 0, time.UTC),
})
if err != nil {
    return sdk.Report{}, err
}
return client.Diagnose(ctx, snapshot)
```

- `WithProvider` 返回新客户端，使用同名注册可替换该客户端上的来源。原客户端保持原样。名称匹配 `[a-z][a-z0-9_-]{0,62}`。提供方负责实例的并发安全、取消、连接关闭和访问权限。
- `Collect` 固定最近已结束的 UTC 窗口，`At` 必填，`Minutes` 为 1 至 1440。当前指标需要比较时，同一来源会收到第二次查询，读取相邻前窗。窗口采用左闭右开区间。上例查询 06:00 至 06:15，前窗为 05:45 至 06:00。
- 返回源系统实际的服务、时间和项目约定单位的指标。缺组时省略整组，读取失败时返回错误，当前窗不得注入 `previous_*`。返回后不要修改共享映射。接入的数据源是受信任的进程内代码，请限制其权限和读取量。
- 用 `errors.Is` 区分注册错误 `sdk.ErrInvalidProvider`、未注册名称 `sdk.ErrUnknownProvider`、无效请求 `sdk.ErrInvalidRequest`、来源读取失败 `sdk.ErrFetch`、窗口或指标无效 `sdk.ErrInvalidWindow`。SDK 保留调用上下文取消和超时，隐藏来源内部的错误文本。失败时返回零值快照，不会自动切换来源。

从仓库根目录执行以下命令。[独立示例](../examples/sdk-client/providers/main.go)用预聚合窗口和以微秒记录的监控行模拟两种数据源。两者均使用虚构数据，不连接真实监控。示例仅接受能精确转换成非负整数毫秒的耗时。

```sh
cd examples/sdk-client
GOWORK=off go run -mod=readonly ./providers
GOWORK=off go test -mod=readonly -v ./providers
```

## 使用方式

**Go 命令行**　用 `-list` 查场景，`-tools` 列出注册工具和用途，`-tool` 只查单项，`-json` 生成结构化报告。直接运行时 Go 决定步骤，可作为后续比较模型效果的基线。

```sh
go run . -list
go run . -case slow -tool db -json
go run . -case errors -json
go run . -file examples/slow.json
```

**命令行可选本机模型**　仅当已在本机运行 Ollama 且有可用的本地模型时，执行 `go run . -case slow -model 本机已安装的模型名`。仅限内置虚构场景。程序向 `127.0.0.1:11434/api/chat` 发送已取得的指标和候选动作，使用 [Ollama 结构化输出](https://docs.ollama.com/capabilities/structured-outputs)约束选择。程序不会安装或下载模型。基本排查结束后，模型还可以选择补查或结束。最终报告由 Go 按证据生成。模型不可用或输出非法会报错，省略 `-model` 即可使用离线规则。下文的告警模式使用独立开关，具有不同的补查与回退策略。

## 本机 HTTP 服务

需要 Go 1.22 或更高版本。在 仓库根目录启动服务，按 Ctrl+C 退出。端口冲突时可加 `-port 0` 使用系统分配的端口，再按终端打印的地址调整请求。`-serve` 可搭配 `-port`、`-db` 和 `-alert-model`。

```sh
go run . -serve
```

在另一个终端进入同一目录。`curl` 在客户端读取文件，服务端只收到 JSON 内容。

```sh
curl -i http://127.0.0.1:8080/healthz
curl -i -H 'Content-Type: application/json' \
  --data-binary @examples/slow.json http://127.0.0.1:8080/v1/diagnose
```

- `GET /healthz` 返回 `{"status":"ok"}`，表示本机服务能响应。不会检查任何线上依赖。
- `POST /v1/diagnose` 接收下文定义的一份快照，无查询参数，使用未压缩的 `application/json`。成功时返回与 `-file examples/slow.json -json` 同结构的报告，`source` 为 `HTTP 快照`。slow 的证据顺序为 api → host → logs → db → sql，建议核查连接等待和慢 SQL。
- 换成 `@examples/missing.json`，仍返回 200，`missing` 列出 logs、db、sql。读取 `status`、`missing` 和 `findings` 判断证据与线索。成功响应不表示业务健康或根因已确认。
- 仅监听 `127.0.0.1`，无身份认证。仅用于本机脱敏练习，避免转发到外网。手动诊断始终走离线规则。请求不能指定模型、文件路径或工具指令。当前未接入云告警、实时采集或生产操作。

| 排查接口状态 | JSON 的 error 字段 | 调用方处理 |
| --- | --- | --- |
| 400 | `unexpected_query` / `invalid_snapshot` | 去掉查询参数，检查字段、数值和重复键 |
| 413 | `snapshot_too_large` | 快照最多 64 KiB，先聚合再发送 |
| 415 | `json_required` | 指定正确的媒体类型，省略 Content-Encoding |
| 503 | `diagnosis_timeout` | 排查超时，检查负载与执行时间 |
| 500 | `diagnosis_failed` | 内部排查失败，保留可复现的脱敏输入 |

未知路径与方法不匹配由标准库路由分别返回 404、405。运行 `go test -v -count=1 -run '^TestHTTP' ./internal/app` 检查协议、两种入口的一致性、并发隔离、取消与服务关闭。测试只使用虚构数据及本机临时端口。

## 用自己的脱敏快照练习

先复制一份样例到本地练习目录。`private/` 已加入 Git 忽略列表。只放经授权、去标识的数字汇总，不要放原始日志、SQL 正文、服务器地址或凭据。`-file` 与 `-model` 互斥。若要求数据仅在本机处理，请直接在终端运行离线命令，不向聊天工具提供文件或结果。

```sh
mkdir -p private
cp -n examples/slow.json private/practice.json
go run . -file private/practice.json -json
```

顶层字段有 `service`（服务代号）、`start`（带时区的 RFC 3339 开始时间）、`minutes`（1 到 1440）、`entry`（api、mq、network）与 `signals`（指标组）。所有组应属于同一服务排查范围、同一个当前时间窗。`previous_p95_ms` 和 `previous_count` 指紧邻的前一个等长时间窗。时间对齐和指标归属由快照提供者核实。

| 组名 | 组内必填整数 | 含义 |
| --- | --- | --- |
| api | previous_p95_ms, p95_ms, requests, errors_5xx | 两窗 P95 毫秒值、本窗请求数与 5xx 数 |
| host | cpu_pct, memory_pct | CPU 与内存使用百分比 |
| logs | pool_timeouts, upstream_errors, consumer_errors | 等连接超时、上游报错、消费失败的日志条数 |
| db | in_use, capacity, wait_ms | 使用中的连接数、连接上限、获取连接 P95 毫秒数 |
| sql | previous_count, count, max_ms | 同一慢查询阈值下的前窗条数、当前条数、当前最慢耗时毫秒数 |
| mq | previous_lag, lag, in_per_s, out_per_s | 期初和期末积压量、每秒生产和消费条数 |
| linux | cpu_cores, load1_x100, cpu_some_pct, memory_some_pct, io_some_pct, disk_await_ms | 逻辑 CPU 数、1 分钟负载乘 100、三项资源压力百分比、目标设备平均 I/O 耗时（毫秒） |
| mysql | oldest_trx_ms, lock_waiters, max_lock_wait_ms | 窗口末最老活跃事务时长（毫秒）、正在等锁的事务数、最长当前锁等待（毫秒） |
| redis | memory_pct, hit_rate_pct, connected_clients | 内存占预算百分比、当前窗口缓存命中百分比、客户端连接数 |
| network | egress_mbps, limit_mbps, loss_pct, rtt_ms | 出口流量与上限（Mbps）、丢包百分比、往返毫秒数 |

缺某类证据时删除整个组。0 表示实际观测为零。部分组、重复键、负数、无效比例、未知字段和超过 64 KiB 的快照会被拒绝。只对查询过的组报告缺失。单个快照不能还原秒级先后顺序。

## Redis 快照回放

```sh
go run . -case redis -tool redis
go run . -case redis
go run . -case slow -tool redis -json
```

第一条单查虚构的 Redis 指标，显示内存预算使用率 95%、缓存命中率 60%、客户端连接 500 个。第二条完整排查给出一条 `[redis]` 建议，要求核实淘汰量、未命中次数、数据库请求量和回源耗时。第三条明确查询旧场景中未提供的指标，返回 `"missing": ["redis"]`。

- `memory_pct` 按窗口末已用内存占约定内存预算的比例计算，与主机内存使用率分开。`hit_rate_pct` 用当前窗口命中次数除以命中与未命中次数之和。两者均由快照提供方换算为 0～100 的整数百分比。无有效预算、无访问或无法按约定提供完整组时，省略整个 redis 组，其他 Redis 数值也会随之缺失。
- 教学阈值为内存占比 ≥ 90%、命中率 < 80%。`connected_clients` 是窗口末的客户端连接数，缺少基线时只展示。请依据服务基线、访问量、预算和采样口径重新评估阈值。
- 默认规则仅在接口延迟升高且快照含 redis 组时追加该工具。命令行 `-model` 模式也可在入口异常、基本排查完成后补查快照中已有且尚未读取的 redis。原有快照和命令无需迁移，`entry` 仍仅支持 api、mq、network。

## MySQL 快照回放

```sh
go run . -case mysql-pool
go run . -case mysql-lock
go run . -case mysql-lock -tool mysql -json
go run . -case slow -tool mysql -json
go test -v -count=1 -run '^TestMySQL' ./internal/app
```

两份模拟快照的接口 P95 都为 3200 ms。第一份有连接池占满及等待证据，只给出 `[db]` 方向。第二份产生 `[sql]` 和 `[mysql]` 两条线索。单查 mysql 保留信号、隐藏综合建议。最后一份旧样例未提供 mysql，单查时返回缺失。

- `db` 代表应用连接池，`sql` 比较等长窗口内的慢查询数。`mysql` 是可选组，三个值均来自同一时间点的同一批活跃事务。没有活跃事务时三个值填 0。未采集时省略整组。无人等锁时等待时长必须为 0，最长当前锁等待不能超过最老事务时长。
- 教学阈值为最老事务存续 ≥ 60000 ms、有人等锁且最长等待 ≥ 1000 ms。两条信号独立判断。窗口末的零等待无法排除更早的阻塞。取连接 P95 由快照提供者统计。
- 原快照无需补字段。满池时 db 会额外标记「采样时连接池已满」，仅有这个标记不会产生连接等待线索。命令行 `-model` 仍限内置样例。程序不连接 MySQL，不采集 SQL 正文或执行处置。

## Linux 资源压力回放

```sh
go run . -case linux-disk
go run . -case linux-net
go run . -case linux-disk -tool linux -json
go run . -case slow -tool linux -json
go test -v -count=1 -run '^TestLinux' ./internal/app
```

两份虚构数据的接口 P95 同为 3000 ms，CPU 使用率同为 20%。第一份报告提示核对慢请求的读写与目标设备队列，第二份提示核对出口带宽、丢包和重传。第三条命令只展示 Linux 证据和标签，第四条返回 `missing`。本工具只读快照，不执行主机命令。

- `cpu_cores` 为正整数。`load1_x100` 取窗口末主机 1 分钟负载乘 100 后的整数，850 显示为 8.50。达到逻辑 CPU 数时提示核对可运行与不可中断睡眠的任务。
- 三项 `*_some_pct` 取同一主机窗口末 [Linux PSI](https://docs.kernel.org/accounting/psi.html) 的 `some avg60`，由快照提供方四舍五入到 0～100 的整数。各项独立判断，教学阈值为 10%。它们可能重叠，不能相加。
- `disk_await_ms` 取同一主机目标块设备最近一分钟内完成的 I/O 的平均耗时，含排队和服务时间，四舍五入到整数毫秒，教学阈值为 20 ms。只有设备耗时与 I/O 压力同时升高时，才建议关联慢请求读写和设备队列。设备归属和请求级耗时仍需验证。
- 缺少 PSI、没有已完成的设备请求或指标不全时，按现有快照约定省略整个 linux 组，保留已有 host 数据。采样值不能替代整个故障窗口的走势。主机数据与容器配额需分开解释。
- 旧快照无需增加 linux。默认路径在入口异常且查过 host 后才追加已提供的 linux。接口延迟升高且提供了 network 时，即使没有上游报错也会查询网络。已有自定义快照同时满足这两个条件时，可能新增网络证据及建议。

## 验证

下列命令覆盖根模块。SDK 调用示例和独立 MCP 示例各有自己的 `go.mod`，请按[分模块测试说明](../CONTRIBUTING.md#运行入口和测试)另行验证。

```sh
go test -v ./...
go test -race ./...
go vet ./...
```

[测试](../internal/app/agent_test.go)包含六条路径、连接池无等待时仍能发现慢 SQL、拒绝未知动作和重复选择、取消任务、检验文件输入与模型隔离。模型协议测试只在回环地址短暂启动模拟服务。

**范围**　当前版本读取本地指标快照。没有生产凭据、实时采集、云告警对接或自动修复。用 `-file` 读取样例会显示「本地快照」，文件本身仍是模拟数据。

## 工具目录与本轮候选

```sh
go run . -tools
go run . -case slow -tool redis
go test -v -count=1 -run '^TestRegistry' ./internal/app
```

第一条列出十个内置工具。第二条会显示 Redis 缺少数据，自动排查该样例会跳过 Redis。第三条演示 linux-disk 在查过 host 后才推荐 linux，以及在测试中临时注册 diskspace。注册发生在启动时，当前版本无需加载外部插件。每轮只给模型提供当轮允许的动作说明，单项查询仍然由用户直接指定工具。

## 本机 Webhook 告警回放

在本目录运行 `go run . -serve`。另开终端进入同一目录，连续投递两次同一份虚构订单快照。该接口采用项目自定义格式，只用于本机离线练习。

```sh
for id in demo-1 demo-2; do
  curl -sS -H 'Content-Type: application/json' \
    -H 'X-Environment: lab' -H 'X-Alert-Rule: api-slow' \
    -H "X-Event-ID: $id" --data-binary @examples/slow.json \
    http://127.0.0.1:8080/v1/alerts
done
```

`POST /v1/alerts` 与 `POST /v1/diagnose` 采用相同的快照校验和 64 KiB 限制，默认离线排查。启动时显式设置 `-alert-model` 只影响同步与异步告警。前者额外要求三个请求头各出现一次。值以英文字母或数字开头，只允许英文字母、数字、点、下划线、短横线，最长 63 字符。环境与规则区分大小写。事件编号用于关联本次投递。缺失、重复或无效时返回 400 和 `invalid_alert_headers`。

两个请求成功均返回 200，响应中 `event_id` 对应各自请求，`report` 是完整排查报告。新启动的服务中第一次 `duplicate=false`，第二次 `duplicate=true`。同一环境、规则和规范化快照在成功后 60 秒内复用报告，重复投递不续期。不同时间窗、任一指标变化都会触发新排查。同一时刻的等价时区写法共用首份报告。手动调用 `/v1/diagnose` 仍然独立运行。

同步和异步告警共用一个工作池。同步请求等报告最多 3 秒，取消或等待超时后，已接收的排查仍可完成。容量不足或关停中断时返回 503 和 `retry_alert`，响应头 `Retry-After: 1` 提示稍后退避重试。同步等待超时返回 503 和 `diagnosis_timeout`。同步等待期间收到排查失败终态会返回 500 和任务详情，需人工复核。服务无鉴权，切勿接入公网或上传真实敏感数据。

```sh
go test -v -count=1 -run '^TestWebhook' ./internal/app
```

[测试](../internal/app/webhook_test.go)使用模拟时钟验证第 59 秒与第 60 秒的边界，使用 1000 个并发处理函数调用验证重复排查次数，另用本机回环端口验证两次 HTTP 投递。详见[设计取舍](../DESIGN.md#告警去重)。

## 异步告警与任务查询

在本目录启动 `go run . -serve`。在另一个终端进入同一目录，提交与同步告警相同的请求头和快照。可以从响应头中找到任务查询地址。

```sh
base=http://127.0.0.1:8080
curl -i -H 'Content-Type: application/json' \
  -H 'X-Environment: lab' -H 'X-Alert-Rule: api-slow' \
  -H 'X-Event-ID: demo-12' --data-binary @examples/slow.json \
  "$base/v1/alerts/async"
```

把响应头 `Location` 的值填到下面的 `path` 中，包含开头的 `/v1/tasks/`。

```sh
path='/v1/tasks/替换为实际任务编号'
curl -i "$base$path"
```

| 请求 | 响应与下一步 |
| --- | --- |
| `POST /v1/alerts/async` | 新接收返回 202，响应含 `event_id`、`task_id` 和 `duplicate`。相同证据复用任务 ID，正在处理时为 202，复用已成功结果时为 200。两种情况均按 Location 查询 |
| 同上，容量不足或停止接收 | 503、`retry_alert`、`Retry-After: 1`。本次未登记新任务，调用方应限次退避重试，服务端不会替你重投 |
| `GET /v1/tasks/{id}` | 找到任务返回 200。`state` 为 `queued`、`running` 或 `retry_wait` 时稍后再查，`succeeded` 时读取 `report`，`partial` 时同时核对 `report.unavailable` 和 `needs_review`，`failed` 时读取 `error` |
| 未知或过期任务 | 404、`task_not_found`。不能由此断言任务从未执行 |

[工作池](../internal/app/pool.go)最多同时执行 8 个告警任务，有 32 个排队位置，任务索引最多保留 1024 条记录。每次排查单独设置 3 秒超时，工具需要配合取消。默认内存模式中，所有终态从完成起可查询 60 秒，部分报告和失败任务立即释放去重键。过期记录按需清理。手动 `/v1/diagnose` 不经过此池。停止服务时尝试排完已入队任务，等待重试的任务交由下次启动恢复。不指定 `-db` 时任务状态只保存在内存中，重启即丢失。任务 ID 不提供鉴权，请仅在本机用虚构快照练习。

```sh
go test -v -count=1 -run '^TestPool' ./internal/app
go test -race -count=1 ./...
```

[测试](../internal/app/pool_test.go)固定首批任务在执行中，重现满队列、重复投递、调用方分批重试、失败后查询与重新提交、请求取消和停机。容量取值和实验条件见[设计说明](../DESIGN.md#工作池)。

## 持久化与重启恢复

从 仓库根目录启动本机服务。`-db` 只在 `-serve` 模式生效，路径由启动者指定。请选择专用的本地文件，多个服务不能同时写同一个库。`private/` 已在仓库中忽略。

```sh
go run . -serve -db ./private/tasks.db
```

另开终端进入同一目录，提交虚构告警。记下响应头 `Location`。

```sh
curl -i -H 'Content-Type: application/json' \
  -H 'X-Environment: lab' -H 'X-Alert-Rule: api-slow' \
  -H 'X-Event-ID: demo-13' --data-binary @examples/slow.json \
  http://127.0.0.1:8080/v1/alerts/async
```

按 Ctrl+C 让服务正常退出，再用同一个数据库路径启动。将回执中的 Location 接在本机地址后查询。想验证来不及正常退出时的行为，可以运行下面的实验，它只终止测试自己创建的子进程，文件保存在临时目录中。

```sh
go test -v -count=1 -run '^TestPersistence' ./internal/app
```

| 持久化模式下的情况 | 服务行为 |
| --- | --- |
| 新任务 | 写入 queued 和完整快照，事务提交后才投递到通道并返回 202 |
| 重启遇到 queued、running | 核对快照，重建运行时对象，沿用原 ID 和剩余尝试次数 |
| 重启遇到 retry_wait | 沿用原定重试时间，已经到期则尝试排队 |
| 重启遇到 succeeded、partial、failed | 保留报告或失败原因，不自动重跑终态。部分报告和失败任务允许新投递 |
| 完成后 60 秒 | 原成功结果停止参与去重。同一证据允许产生新任务 |
| 完成后 24 小时 | 原 ID 查询返回 404。启动时清理过期记录，持续运行时每隔至少一小时由下一次写入触发清理 |
| 写库失败 | 拒绝新告警，健康检查返回 503 和 `storage_unavailable`。确认磁盘及路径可用后，用原库重启恢复 |

只有告警任务入库，手动 `/v1/diagnose` 和一次性命令行排查不写任务库。程序创建的目录和文件权限分别为 0700、0600，库内含明文指标与报告，限本机虚构或脱敏数据使用。存储不能防止磁盘丢失。排查可能重新执行，勿将写操作直接加入恢复路径。详见[存储实现](../internal/app/store.go)、[故障实验](../internal/app/store_test.go)和[设计说明](../DESIGN.md#任务持久化)。

## 自动重试与人工复核

从 仓库根目录复现实验。测试用本地快照、临时任务库和模拟故障，无需模型密钥。

```sh
go test -v -count=1 -run '^TestRetry' ./internal/app
```

[重试策略](../internal/app/retry.go)只用于告警排查。快照里的慢 SQL、业务 5xx 和超时日志不会触发重试。排查自身超时、明确的临时依赖故障或可接受的限流等待可以重试。每个任务 ID 最多执行 3 次，含首次。普通重试依次等待 1 至 1.5 秒、2 至 3 秒，加入随机抖动。限流要求的最短等待若超过 30 秒则停止并标记复核。当前没有真实云端取证接口，依赖故障和限流由测试注入。

| 查询字段 | 如何判断 |
| --- | --- |
| `attempts` | 已领取的执行次数。等待第一次出队时为 0 |
| `state=retry_wait`、`next_retry_at` | 最早重试时间，UTC。仍按原任务 ID 查询，队列繁忙时实际执行可能更晚 |
| `last_error` | 最近一次执行错误码，重试成功也能看到。以 `state` 判断最终结果 |
| `state=failed`、`needs_review=true` | 查看 `error`，核对依赖、权限和既有回执，确认可安全执行后再投递。仅记录标记，无外部通知 |

等待重试时相同证据共用任务，等待、排队和执行合计上限 40。最终失败后新投递会获得新 ID，调用方也应限制重投次数。建议优先使用异步告警，避免把同步等待的 3 秒误当成整个任务的时限。使用 `-db` 才能保留重启前的重试计划。详见[状态与恢复设计](../DESIGN.md#有限重试)。

## 工具熔断与恢复探测

[熔断器](../internal/app/breaker.go)保护同步和异步告警使用的取证工具。同一进程内所有告警任务按工具名共享状态。命令行和手动诊断保持原有行为。本地快照里的慢 SQL、连接等待超时、消息堆积等是业务证据，读取成功不会引发熔断。

```sh
go test -v -count=1 -run '^TestBreaker' ./internal/app
go test -race -count=5 -run '^TestBreaker' ./internal/app
```

| 状态 | 收到新的读取请求时 |
| --- | --- |
| Closed（闭合） | 正常执行。读取成功清零，累计 3 次可计入的失败进入断开状态 |
| Open（断开） | 快速拒绝。默认冷却 10 秒，触发熔断的限流提示更长时沿用其要求 |
| Half-Open（半开） | 冷却后只放行第一个请求探测。有效结果恢复正常，探测不成功则重新冷却 |

`GET /v1/tasks/{id}` 返回 `blocked_tool=sql` 时，表示某次读取在进入 sql 工具前被拒绝。`attempts` 记录已领取的排查次数，该轮仍占一次。非入口工具熔断可以生成部分报告。入口工具熔断仍返回 `state=failed`、`error=circuit_open` 和 `needs_review=true`。先确认依赖状态和复核结果，避免高频重投。启用 `-db` 可保留任务结果，熔断状态只在内存中。

[实验](../internal/app/breaker_test.go)用模拟时钟和工具替身复现依赖故障，无需云密钥。顺序实验的 10000 次是工具读取尝试次数。并发调用可能在达到失败阈值前就已进入工具。详见[设计与限制](../DESIGN.md#熔断)。

## 部分排查报告

在 仓库根目录查看同一份快照的对照实验。故障由包内测试模拟，服务没有对外开放故障开关。

```sh
go test -v -count=1 -run '^TestDegradationSQL$' ./internal/app
go test -race -count=5 -run '^TestDegradation|^TestBreakerAlertLifecycle' ./internal/app
```

[告警排查](../internal/app/degradation.go)允许非入口工具熔断后继续检查其他候选。临时故障有重试机会时先退避，机会耗尽或限流等待超出预算时允许降级。任务上下文已取消或超时、入口工具执行失败、取证结果与请求不符、未知错误均不生成部分报告。命令行与手动诊断保持原行为。

| 看到的字段 | 如何使用 |
| --- | --- |
| `state=succeeded` | 这次排查正常结束，仍应核对 `report.missing` 中的原始输入缺口 |
| `state=partial`、`needs_review=true` | 读取已取得的证据和待复核线索。`report.unavailable` 逐项提供 `tool`、`reason`、`verify`，说明哪个工具不可用、原因和补查方法 |
| `state=failed` | 没有可交付的报告，根据 `error` 排查执行问题 |

同步 `POST /v1/alerts` 在等待期内拿到完整或部分报告都返回 200，包含 `event_id`、`duplicate`、`task_id`、`state` 和 `report`。异步提交按原方式查询任务。部分报告会结束该任务，工具恢复后需要重新投递以取得新结果。旧 ID 的报告在保留期内仍可查询。客户端应限制重投频率。使用 `-db` 升级前先备份，旧程序无法识别含 `partial` 的任务库。

[测试](../internal/app/degradation_test.go)核对报告引用、重试隔离及任务库重开。详见[降级规则](../DESIGN.md#部分报告)。

## 观察告警工作池

在 仓库根目录启动 `go run . -serve`。另开终端进入同一目录，提交一份虚构快照两次。实验使用默认端口 8080，建议从新进程开始。没有鉴权，仅限本机练习。

```sh
base=http://127.0.0.1:8080
for event in demo17a demo17b; do
  curl -si -H 'Content-Type: application/json' \
    -H 'X-Environment: lab' -H 'X-Alert-Rule: api-slow' \
    -H "X-Event-ID: $event" --data-binary @examples/slow.json \
    "$base/v1/alerts/async"
done
curl -s "$base/v1/monitor"
curl -s "$base/metrics"
curl -s "$base/v1/events"
```

取响应中的 `task_id`，在终态后 60 秒内执行 `curl -s "$base/v1/tasks/替换成任务编号/trace"`。正常情况下，两次投递会复用一个任务，只有一次执行。异步响应可能先于完成，等任务结束再看监控。

| GET 路径 | 用途与范围 |
| --- | --- |
| `/healthz` | 本进程是否响应，是否发现任务库存储故障 |
| `/metrics` | Prometheus 文本格式，当前进程累计数、当前工作池状态与累计耗时直方图 |
| `/v1/monitor` | 当前秒和前 299 秒的投递、终态及比例，附带读取时命中的规则。没有终态时比例为 null |
| `/v1/events` | 最近 256 条结构化事件，按发布顺序，可能包含多个任务 |
| `/v1/tasks/{id}/trace` | 本进程内指定任务的阶段与工具记录。历史轨迹不可用返回 404，报告另查 `/v1/tasks/{id}` |

```sh
go test -v -count=1 -run '^TestObservability' ./internal/app
go test -race -count=5 -run '^TestObservability' ./internal/app
```

[故障实验](../internal/app/observability_test.go)不依赖模型、云接口或监控平台。只统计告警路径，手动诊断、读取报告与抓取指标不会增加投递数。所有观测数据都在内存中，重启即清零。`-db` 只保留任务和报告。规则按需计算，没有启动后台通知。长期报表需由独立采集端持续留存数据。

### 值班排查顺序

1. `/healthz` 无响应时先看进程和监听端口。`storage_failed` 表示任务存储发生故障，先核对磁盘和持久化路径。
2. `capacity_full` 时核对 `opsagent_queued`、`opsagent_running`、`opsagent_retry_wait`，再看 `opsagent_deliveries_total{result="busy"}` 是否增长。短时满载也可能发生，生产通知需考虑持续时间。
3. 最近 300 秒至少 10 个任务完成时，部分报告占比达到 20% 提示 `high_partial_ratio`，失败占比达到 10% 提示 `high_failure_ratio`。两条可以同时命中。这是教学阈值。
4. 看 `opsagent_tool_reads_total` 的增量并区分 error、blocked 和 missing，在事件里找相应任务编号，查轨迹与报告。修复后确认有新任务正常完成。空窗口不能证明恢复。

[计数口径、耗时边界与数据保留](../DESIGN.md#可观测性)

## 让本机模型选择下一步

在 仓库根目录运行。先用可控的模拟服务验证决策、回退和请求隔离，不需要安装模型。

```sh
go test -v -count=1 -run '^TestPlanner(Alert|Fallback|Limits|Busy|Flags)$' ./internal/app
```

**可选实机回放**　只使用虚构样例。在已安装 Ollama 的电脑上，确认使用本地模型并关闭云端推理。若还没有启动本机服务，在单独终端运行 `OLLAMA_NO_CLOUD=1 ollama serve`。首次拉取模型需要联网，已有模型可以跳过第一行。

```sh
ollama pull qwen2.5:0.5b
curl -fsS http://127.0.0.1:11434/api/generate \
  -d '{"model":"qwen2.5:0.5b","stream":false,"keep_alive":"15m"}'
OPSAGENT_LIVE_MODEL=qwen2.5:0.5b go test -v -count=1 -run '^TestPlannerLive$' ./internal/app
```

测试启动临时告警服务，对照规则与实机的工具顺序，结束后关闭告警服务。未设置环境变量时跳过此测试。本机一次回放中，slow 的前两次模型选择为 logs、host，errors 选择 host，mysql-lock 选择 logs、host，mq 选择 logs，quiet 无模型调用。五份快照共 6 次选择、输入 882 个词元、输出 36 个词元。两组各读 19 次工具。不同机器、模型和加载状态会影响结果，超时回退会令这项实机验收失败。

**手动观察**　在一个终端运行 `go run . -serve -alert-model qwen2.5:0.5b`，在同目录另一终端执行以下命令。

```sh
curl -sS -H 'Content-Type: application/json' -H 'X-Environment: lab' \
  -H 'X-Alert-Rule: api-slow' -H 'X-Event-ID: demo18' \
  --data-binary @examples/slow.json http://127.0.0.1:8080/v1/alerts
curl -sS http://127.0.0.1:8080/metrics | grep opsagent_planner_decisions_total
```

对照 `report.decisions` 中的候选、来源和下一步与 `report.evidence` 的读取顺序。用返回的任务编号访问 `GET /v1/tasks/{id}/trace` 核对 decision 和 tool 事件。`source=model` 表示选择已获采纳，`source=rules` 时查看 `fallback`。默认规则、单选及重试不会产生新的模型决策。重复投递可能复用已有任务，比较模式时用不带 `-db` 的新进程。

仅在启动服务时开启告警模型。`-file` 和 `/v1/diagnose` 不调用模型。告警数据会将已读汇总发送到本机模型服务，模型名过滤无法证明该服务的实际处理位置。仅使用虚构或已授权的脱敏数据。使用完毕可按 Ctrl+C 停止自己启动的两个服务。详见[决策边界](../DESIGN.md#告警模型的决策边界)。

## 单步回放

在 仓库根目录逐行运行。每条命令都从快照重新开始，`-after` 后用半角逗号列出已经走过的工具。前缀由你指定，允许选用当时任何合法候选，无需遵循默认优先级。

```sh
go run . -case slow -after api
go run . -case slow -after api,logs
go run . -case slow -after api,logs,db
go run . -case errors -after api,logs
go run . -case quiet -after api
go test -v -count=1 -run '^TestReplay(CLI|Evidence|Bounds)$' ./internal/app
```

默认离线，输出 JSON。`observations` 仅含已执行的工具，`after_reads` 为读取次数，`allowed` 是下一步的候选，`next` 是尚未执行的建议。订单样例读完 api、logs 后应看到 86 条等待连接超时、候选 host/db/sql、规则首选 host。直到指定第三步 db 才能看到 98/100 的占用。正常样例返回空候选和 `finish`。工具顺序非法、重复或提前使用时命令报错，例如 `-case errors -after api,network`。

可配合 `-file` 离线回放已授权的脱敏快照，不能同时用 `-model`。`-after` 不能和 `-serve`、`-list`、`-tools`、`-tool` 一起使用。不传 `-after` 保留原来行为。

**本机模型可选实验**　先按[模型说明](#让本机模型选择下一步)启动并预热本机模型。仅允许内置虚构场景。

```sh
go run . -case slow -after api,logs -model qwen2.5:0.5b
OPSAGENT_LIVE_MODEL=qwen2.5:0.5b go test -v -count=1 -run '^TestReplayLive$' ./internal/app
```

每次单步回放有多个候选时最多问一次模型，不自动执行建议。`source=model` 表示采纳了模型选择，`source=rules` 如有 `fallback` 可查看回退原因。实机测试只改日志中的等待超时计数，分别设为 0 和 86。保留两次实际选择，不要求模型一定改变答案。[实验设计](../DESIGN.md#单步回放的边界)说明如何解释结果。

## 离线预览提示词

只用内置虚构场景。在 仓库根目录运行以下命令，无需 Ollama。首次编译可能需要获取 Go 依赖。

```sh
go run . -case slow -after api,logs -prompt A
go run . -case slow -after api,logs -prompt B
go run . -case quiet -after api -prompt B
```

显式设置 `-prompt` 并省略 `-model` 时，输出将要发送的消息，不调用模型。第一条是原版，第二条在系统消息中增加一条连接池检查偏好。用户消息保持相同。第三条没有多选，`messages` 为空，直接建议结束。

参数只用于内置场景的 `-after` 回放，不能用于文件、告警或单工具查询。普通命令、告警和省略版本的模型回放仍用 A。显式结合 `-model` 会发起本机推理，这里仅演示预览。参见[提示词构造](../internal/app/prompt.go)。B 的效果尚未实测。

## 离线上下文预览

在 仓库根目录执行。仅使用内置虚构快照，不启动或请求模型。

```sh
go run . -case slow -after api,logs -context
go run . -case slow -after api,logs,db -context
go run . -case missing -after api,logs -context
go run . -case mysql-lock -after api,logs,db -context
```

`observations` 按执行顺序列出已经查询的值、信号和缺失标记。`available_tools` 按本轮候选顺序列出名称、用途和可返回的字段。`returns` 使用注册中心的字段名、中文标签和单位。字段定义没有真实取值。无候选时返回空数组。

订单样例中，读完 api 和 logs，当前候选为 host、db、sql。db 的 `wait_ms` 只说明能查获取连接的 P95 毫秒数。追加 db 后，观测里才有 `wait_ms=1450`，候选只剩 host、sql。对含 MySQL 明细的锁等待样例，同样的前缀还能开放 mysql。缺日志的样例保留 `missing=true`。

此参数要求 `-after`，拒绝与 `-model`、`-file`、`-prompt` 或服务模式同时使用。它输出供人检查的上下文视图，无模型建议。原有模型的消息内容不变，实际消息预览仍使用 [`-prompt A`](#离线预览提示词)。见[实现](../internal/app/context_preview.go)与[边界测试](../internal/app/context_preview_test.go)。

```sh
GOMAXPROCS=1 go test -p=1 -parallel=1 -count=1 -run '^TestContext' ./internal/app
```

## 上下文预算与压缩

在 仓库根目录使用内置的 [mysql-pool](../examples/mysql-pool.json) 虚构快照。以下四条命令只读取快照并计算 JSON 大小，无需启动模型。最后一条故意演示超限。

```sh
go run . -case mysql-pool -after api,logs,host,db -context -budget-bytes 1000
go run . -case mysql-pool -after api,logs,host,db -context -budget-bytes 600
go run . -case mysql-pool -after api,logs,host,db -context -budget-bytes 550
go run . -case mysql-pool -after api,logs,host,db -context -budget-bytes 546
```

| 预算（字节） | level | 实际占用（字节） | 可核对的变化 |
| ---: | --- | ---: | --- |
| 1000 | full | 957 | 全量已读证据和候选说明 |
| 600 | brief_tools | 565 | 省略候选返回字段，保留名称、用途、顺序 |
| 550 | summary | 547 | 另把较早的 host 数值摘要成 no_signal |
| 546 | 命令返回错误 | — | 当前策略最少需要 547 字节，不输出残缺 JSON |

`-budget-bytes` 要求正整数，限内置 `-after ... -context` 预览。原始大小、上限、实际大小分别是 `original_bytes`、`budget_bytes`、`used_bytes`。只计 `context` 值经 Go 紧凑 JSON 序列化后的 UTF-8 字节数，不含外层统计、末尾换行或模型消息模板。省略此参数仍输出原始视图。

`no_signal` 只表示该工具没有触发当时的规则，原数值已从这份预览省略。不要用它断言主机健康。对照[实现](../internal/app/context_budget.go)、[测试](../internal/app/context_budget_test.go)和[设计取舍](../DESIGN.md#压缩时保留什么)。此功能未接入正式告警或模型调用。

```sh
GOMAXPROCS=1 go test -p=1 -parallel=1 -count=1 -run '^TestBudget' ./internal/app
```

## 跨任务记忆与历史复盘

从 仓库根目录运行。实验只用[虚构复盘](../examples/reviews/pool.json)与内置快照。每行都是独立进程，复盘保存在单独的 bbolt 文件中。`memory` 子命令不启动模型，不访问生产系统，不修改已有任务报告。

```sh
go run . memory save -db private/lesson23.db -review examples/reviews/pool.json
go run . memory recall -db private/lesson23.db -env lab -case mysql-pool -after api,logs
go run . memory recall -db private/lesson23.db -env lab -case mysql-pool -after api,logs,db
go run . memory recall -db private/lesson23.db -env lab -case mysql-pool -after api,logs,db,mysql
```

1. 复盘编号 `incident-007` 保存成功。同一文件按字节重复写入只留一份，编号相同但内容不同会被拒绝。
2. 只读 api、logs 时，`historical_leads` 为空。还没验证连接池等待。
3. 读完 db 后，同时满足“等待连接超时”和“连接池等待”，查到上次事件。`check_state=available` 表示 mysql 在本轮候选中，程序没有自动执行它。
4. 手动读 mysql 后，`check_state=already_read`。本次最老活跃事务 800 毫秒，等锁事务为零，当前采样未支持上次的长事务解释。对照 `current_observations` 与 `historical_leads`，切勿用历史原因填充本次结论。

将第三条命令中的环境改成 `test` 应当无匹配。改成 `-case slow` 则仍可找到相似症状，但候选中没有 mysql，状态为 `not_allowed`。`missing` 表示指定复核工具已尝试但无数据。

复盘文件上限 64 KiB。仅导入可信、已脱敏的练习记录，数据库是明文。`confirmed` 是提交者的声明，程序不校验人员身份或因果关系。与 `-serve -db` 的任务库使用不同文件。召回按场景的开始时间回放，返回最近三份匹配记录，过期只影响匹配，不自动清除。详见[设计边界](../DESIGN.md#跨任务记忆)和[离线测试](../internal/app/memory_test.go)。

```sh
GOMAXPROCS=1 go test -p=1 -parallel=1 -count=1 -run '^TestMemory' ./internal/app
```

## 历史故障向量检索

在 仓库根目录执行。使用三份虚构复盘和一个独立的明文练习库，`-query` 只接收教学查询名。整个流程不需要模型或密钥。

```sh
for name in pool slow-query upstream; do
  go run . memory save -db private/lesson24.db -review "examples/reviews/$name.json"
done
go run . memory recall -db private/lesson24.db -env lab -case mysql-pool -after api,logs
go run . memory search -db private/lesson24.db -env lab -case mysql-pool -after api,logs -query wait
go run . memory search -db private/lesson24.db -env lab -case mysql-pool -after api,logs,db,sql -query wait
go run . memory search -db private/lesson24.db -env lab -case mysql-pool -after api,logs -query timeout -min-score 0.7
```

- `wait` 表示借连接慢。只查到日志时，规则召回为空，向量检索返回 007 和 008，均待核实。再查连接池和慢 SQL，007 对应的症状全部出现，008 所需的慢 SQL 增多没有出现。分数仍为 0.9950 和 0.7740。
- `timeout` 只说连接超时。默认阈值 0.75 时返回空列表，降至 0.7 后 007 和 009 同为 0.7071。`-top` 可设为 1 到 3，同分时先返回编号较小的记录。
- `upstream` 表示调用上游时连接超时。009 得分 1，但当前日志里上游错误为 0，`evidence_state` 为 `not_observed`。最高分也不能确认根因。

[教学向量](../internal/app/vector_search.go)由人工指定，未实现任意文本编码。`check_state` 仅说明复核工具当前的状态。检索不会执行建议。详见[设计说明](../DESIGN.md#历史故障向量检索)和[测试](../internal/app/vector_search_test.go)。

## 检索增强生成离线预览

在 仓库根目录中用三份虚构复盘初始化独立练习库。已有其他练习库也可以直接换用它的路径。无需模型或密钥。

```sh
for name in pool slow-query upstream; do
  go run . memory save -db private/lesson25.db -review "examples/reviews/$name.json"
done
go run . memory rag -db private/lesson25.db -env lab -case mysql-pool -after api,logs -query wait
go run . memory rag -db private/lesson25.db -env lab -case mysql-pool -after api,logs,db,sql -query wait
```

`system` 与 `input` 是准备交给生成端的内容。`offline_simulation` 使用确定性 Go 逻辑代替模型。先看 007 的 `options` 从 `db` 变为 `mysql`，再看 008 因慢 SQL 数量持平被排除。`current_facts` 来自当轮工具，`advice` 单列复盘编号与建议。没有适用建议时允许返回两个空字符串。

可用 `-reply` 手动回放模拟响应。下面第一条通过，第二条会报错，因为在只读完接口和日志的时点，007 对应的补查项是连接池。

```sh
go run . memory rag -db private/lesson25.db -env lab -case mysql-pool -after api,logs -query wait -reply '{"incident_id":"incident-008","next":"sql"}'
go run . memory rag -db private/lesson25.db -env lab -case mysql-pool -after api,logs -query wait -reply '{"incident_id":"incident-007","next":"sql"}'
```

回复上限 4096 字节，只接受示例中的两个字符串字段。`-reply` 仅供虚构数据实验，命令行参数可能留在历史记录中。检索使用预置查询名，未接入真实模型，建议不会执行。详见[设计说明](../DESIGN.md#检索增强生成)、[源码](../internal/app/rag.go)与[测试](../internal/app/rag_test.go)。

## 运维手册分块

在 仓库根目录运行以下命令，默认读取内置[虚构手册](../examples/runbook.md)。可以删除 `-find MySQL` 查看所有块。

```sh
go run . chunk -mode fixed -size 100 -find MySQL
go run . chunk -mode fixed -size 100 -overlap 20 -find MySQL
go run . chunk -mode section -size 100 -find MySQL
go run . chunk -mode section -size 120 -find MySQL
```

| 方式 | 总块数 | 所有块正文合计码点 | 包含 MySQL 的块 |
| --- | ---: | ---: | --- |
| 固定 100 | 3 | 293 | 第 1 块截断了限制说明 |
| 固定 100，重叠 20 | 4 | 353 | 第 1、2 块，第二块混入 MQ |
| 结构 100 | 4 | 348 | 第 2 块保留第 1、2、4、5 行 |
| 结构 120 | 3 | 289 | 第 1 块保留整个连接池章节 |

`-size` 以 Unicode 码点计，包含换行。`-find` 只做区分大小写的字面匹配，`total_chunks` 和 `total_chunk_runes` 始终统计全部块。支持 `-file` 指定本地脱敏 UTF-8 纯文本，最多 64 KiB。默认 `section` 模式只接受示例中的手册格式，章节内的每行核查项应能独立阅读。普通文本可用 `fixed`。分块预览不向量化，不调用模型，也不写入知识库。详见[设计说明](../DESIGN.md#运维手册分块)和[测试](../internal/app/chunk_test.go)。

## 手册元数据过滤

在 仓库根目录运行内置的虚构回放。不依赖密钥、模型或外部数据库。所有场景默认查找“连接池”，默认最多两块。

```sh
go run . knowledge -case prod
go run . knowledge -case test
go run . knowledge -case payments
go run . knowledge -case earlier
go run . knowledge -case guest
go run . knowledge -case prod -find MySQL -top 1
```

| 场景 | 预期结果 |
| --- | --- |
| prod | 生产订单服务命中 orders-guide v2 第 1、2 块 |
| test | 测试环境命中 lab-guide v2 |
| payments | 支付服务命中 payments-guide v2 |
| earlier | 前一天的订单告警命中 orders-guide v1 |
| guest | 没有读组，返回空数组 |
| prod 查 MySQL | orders-guide v2 第 2 块，源行 1、2、4、5 |

`-find` 区分大小写，`-top` 取值 1 到 10。所有数据均为[教学样例](../internal/app/knowledge_examples.go)。手册按租户、环境、服务、状态、有效期和读组过滤，然后按字面子串出现次数排序。`-case` 只是本地情景切换，不能当作实际授权接口。此命令独立于 `memory rag`，不会发送模型请求。参见[设计](../DESIGN.md#手册元数据过滤)和[测试](../internal/app/knowledge_test.go)。

## 混合检索实验

在 仓库根目录执行。默认查询为“订单更新一直等锁，Error 1205 (HY000)”。内置[示例手册](../examples/lock-guide.md)包含四块。MySQL 错误信息参见[官方错误参考](https://dev.mysql.com/doc/mysql-errors/8.0/en/server-error-reference.html#error_er_lock_wait_timeout)。

```sh
go run . hybrid -mode exact
go run . hybrid -mode semantic
go run . hybrid -mode hybrid -top 1
go run . hybrid -query '1205'
go run . hybrid -query '订单更新一直等锁'
go run . hybrid -case guest
```

默认问题下，精确检索返回第 1、2 块，教学向量检索返回第 3、2 块，融合后依次为第 2、1、3 块。即使设 `-top 1`，也会保留两路都排第二的第 2 块。查看 `matched_terms`、`cosine`、`exact_rank`、`semantic_rank` 和 `rrf` 核对分数。无命中的通道省略相应字段。

`-query` 最多 1024 字节，`-top` 取 1 到 10。只有 prod 可以读取普通手册。这里用有限词表模拟语义，不需要模型或密钥，查询会原样回显，请只输入虚构或已脱敏内容。见[设计](../DESIGN.md#混合检索)和[测试](../internal/app/hybrid_test.go)。

## 重排序实验

在 仓库根目录运行。当前分支的 `lock-guide` 使用 v2，补全了 [MySQL 1205 的含义](https://dev.mysql.com/doc/mysql-errors/8.0/en/server-error-reference.html#error_er_lock_wait_timeout)。两次查询都使用这一版本，混合检索的前三块均为 2、1、3。

```sh
go run . rerank -query '订单更新一直等锁，Error 1205 (HY000) 是什么意思？' -top 3
go run . rerank -query '订单更新一直等锁，Error 1205 (HY000) 先查什么？' -top 3
go run . rerank -candidates 1 -top 1
go run . rerank -candidates 3 -top 1
go run . rerank -case guest
```

前两条分别返回块号 1、2、3 和 2、3、1。对照 `original_rank`、`final_rank`、`rule_points` 及 `reason`。`-candidates` 限制进入重排序的数量，`-top` 限制最终展示数量，取值均为 1 到 10，默认分别为 3 和 1。默认定义问题只保留一个候选时，第 1 块已丢失，第 2 块即使排首位也没有定义线索。访客得到空列表。

本命令使用 [Go 教学规则](../internal/app/rerank.go)，不调用模型、不生成故障结论。查询会回显，请使用虚构或脱敏输入。见[设计](../DESIGN.md#重排序实验)与[测试](../internal/app/rerank_test.go)。

## DeepSeek 单步实验

在 仓库根目录执行。默认的 mysql-pool 样例只查过 api 和 logs。以下两条命令都不访问模型。

```sh
go run . deepseek
go test -p=1 -count=1 -run '^TestDeepSeek' -v ./internal/app
```

预览 `request_preview` 中的消息、候选和输出预算。默认规则选 host。可用 `-case` 和 `-after` 切换内置样例及合法读取顺序。没有候选或只有一个可选项时，`mode=rules_only`，不读取密钥也不调用模型。

**可选的付费实测**　确认内置虚构数据可外发后，macOS 用户可在本机交互式终端执行下面一条命令。脚本先构建程序，再隐藏输入，直接回车取消。仅为本次进程提供密钥，运行后清理临时程序，不写密钥文件。

```sh
./scripts/deepseek-once.zsh
```

若当前终端已配置 `DEEPSEEK_API_KEY`，也可以直接执行 `go run . deepseek -live`。两种方式任选其一，重复运行会再次请求。不要在聊天、命令参数、代码、日志和仓库中填写密钥。程序固定使用 [DeepSeek 官方接口](https://api-docs.deepseek.com/zh-cn/) 的 `deepseek-flash`。不开启流式和思考模式，输出最多 64 词元，不自动重试，超时上限 15 秒。费用以[官方计价说明](https://api-docs.deepseek.com/zh-cn/quick_start/pricing/)和账户账单为准。

- `request_attempts` 是程序尝试次数，`http_status` 是收到的状态码，`usage` 是通过一致性检查的服务端用量，缺失表示未知。
- `mode=live` 且 `step.source=model` 表示模型建议已通过校验。`step.next` 只展示动作，不执行工具。
- `step.source=rules` 时查看 `step.fallback`。`auth` 表示鉴权或权限问题，`balance` 表示余额问题，`rate_limit` 表示限流，`not_found` 表示资源未找到，`bad_request` 表示请求有误，`timeout` 表示超时，`invalid` 表示结果无效，其他依赖故障为 `unavailable`。回退也可能已经产生费用。
- 仅支持内置场景，不能搭配 `-file`、`-serve`、自定义地址或任意提示词。请勿将真实生产数据替换进内置样例。见[适配器](../internal/app/deepseek.go)、[设计](../DESIGN.md#deepseek-单步实验)和[测试](../internal/app/deepseek_test.go)。

## Ollama Cloud 单步实验

在 仓库根目录运行。默认预览与模拟测试都不会访问云端模型，也无需启动本地 Ollama。

```sh
go run . ollama-cloud
go test -p=1 -count=1 -run '^Test(DeepSeek|OllamaCloud)' -v ./internal/app
```

**可选的真实请求**　确认可以外发内置虚构数据后，在 macOS 终端执行一次。先到 [Ollama 密钥管理](https://ollama.com/settings/keys)撤销泄露过的密钥并创建新密钥。在隐藏提示处仅粘贴新密钥，直接回车取消。不要把密钥粘进聊天、命令行或脚本。运行会消耗云端额度，可能产生费用。

```sh
./scripts/ollama-cloud-once.zsh
```

[脚本](../scripts/ollama-cloud-once.zsh)只为本次进程设置 `OLLAMA_API_KEY` 并运行 `ollama-cloud -live`。直接调用 [Ollama 托管的 DeepSeek 模型](https://ollama.com/library/deepseek-v4.1-flash)，不经过本机 Ollama 或 DeepSeek 官方平台。默认样例中，模型只看到已读的 API 和日志指标、信号、动作描述与候选 `host/db/sql`。模型只建议下一步，不执行检查。不要修改内置样例为生产数据。

- 核对 `provider=ollama-cloud`、`request_attempts=1`、`http_status=200` 和 `step.source=model`。`next` 可以是任一合法候选。
- 若 `step.source=rules`，查看 `step.fallback` 和 [HTTP 状态](https://docs.ollama.com/api/errors)。401 检查密钥来源，403 检查权限，402 检查付费资格和额度，404 核对模型可用性，429 检查限流和用量。200 加 `invalid` 表示未通过动作校验。
- 等待上限 15 秒，不重试、不切换平台。用量未知时省略 `usage`。更多见[设计](../DESIGN.md#ollama-cloud-单步实验)及[离线测试](../internal/app/ollama_cloud_test.go)。

## 多轮排查实验

在 仓库根目录运行。下列命令只用虚构场景和离线决策，不需要密钥或本地模型。

```sh
go run . loop
go run . loop -case mysql-lock
go run . loop -max-rounds 1
go test -p=1 -count=1 -run '^TestLoop' -v ./internal/app
```

| 样例 | 顺序，见 `report.evidence[].tool` |
|---|---|
| 默认 `mysql-pool` | api → logs → db → sql → mysql → host |
| `mysql-lock` | api → logs → sql → mysql → host → db |
| 默认样例只给一轮决策 | api → logs → db → host → sql → mysql |

把 `rounds[].after_reads` 当作从零开始的数组下标，核对 `report.evidence[after_reads].tool` 是否等于 `next`。单候选直接执行，没有对应的分支记录。`source=demo` 是离线教学规则，`source=model` 是已通过校验的模型动作，`source=rules` 包括固定起步和回退。`request_attempts` 只统计真实模式下的传输尝试。最终线索由 Go 整理。

**可选云端实验**　[多轮脚本](../scripts/ollama-cloud-loop.zsh) 在 macOS 终端运行 `./scripts/ollama-cloud-loop.zsh`，隐藏输入 Ollama 密钥，空输入取消。它执行 `loop -live`，只发送内置虚构样例已读的观测和候选描述，最多向 Ollama Cloud 请求三次，可能收费。请先确认内置数据没有被替换为真实业务数据。不要将密钥写入命令或聊天。

`-max-rounds` 可设 1–3，`-token-limit` 可设 1–1200。后者是根据已返回用量停止后续调用的阈值，最后一次请求可能跨过它。`usage_incomplete=true` 表示有请求缺少可信用量，`known_tokens` 只统计已知部分。详见[设计](../DESIGN.md#多轮排查实验)、[实现](../internal/app/loop.go)和[测试](../internal/app/loop_test.go)。

## 函数调用实验

在 仓库根目录执行。默认演示不会连接模型。

```sh
go run . loop -functions
go test -p=1 -count=1 -run '^TestFunction' -v ./internal/app
```

查看 `rounds` 中的 `call.name`、`call.arguments.metric` 与 `result`。默认离线演示选择 `db.wait_ms`、`sql.count`、`mysql.lock_waiters`，依次得到 1450、3 和 0。单个零值和指标缺失分开表示。`report.evidence` 仍保留本机读取的完整指标组。

**可选实测**　确认内置场景仍是虚构数据且允许外发后，在 macOS 交互终端运行下面的脚本。输入 Ollama 密钥时不会回显，直接回车取消。最多发出三次可能计费的请求。请勿把密钥写在命令或聊天中。

```sh
./scripts/ollama-cloud-loop.zsh -functions
```

本命令使用 [Ollama 原生工具调用](https://docs.ollama.com/capabilities/tool-calling)，为每轮请求附上工具定义，只接收一项调用。服务、时间范围和快照固定。已自动读取的初始证据会发送给模型，后续采用函数调用的步骤只回传选中指标的值或缺失状态。每个工具组最多读一次。最终报告由 Go 汇总，最后一项结果不额外请求模型总结。原来的 `loop` 和 `ollama-cloud` 命令继续使用原有协议。

[原生调用实现](../internal/app/functions.go) · [测试](../internal/app/functions_test.go) · [设计说明](../DESIGN.md#函数调用实验)

## 检索与排查循环

在 仓库根目录对照两条路径。它们默认只读内置虚构快照，无需密钥或模型。

```sh
go run . loop -functions
go run . loop -rag
go run . loop -rag -case mysql-lock
go test -p=1 -count=1 -run '^TestLoopRAG' -v ./internal/app
```

`-rag` 自动启用函数调用。默认样例中，离线策略查完 `db` 后，从先查 `sql` 改为先查 `mysql`，复核事务持续时间。两条路径都读六组指标。`mysql-lock` 样例不满足旧案例的症状条件，按原流程继续。

- `rounds[].retrieved` 保存当轮可供参考的复盘编号、历史信号和可选复核工具。未查全时不提供旧原因。
- `supporting_ids` 由 Go 核对已采纳工具名和本轮复盘建议生成。它只说明哪些来源支持查这个方向，不能推断模型内部理由或本次根因。
- `rechecked` 在排查结束时复核曾进入决策上下文的案例。`matched` 表示旧症状均出现，`pending` 表示还缺证据，`not_observed` 表示已读指标中至少一个旧信号没有出现。
- `report` 只由本次读取生成。`demo` 为离线策略，真实采纳的模型动作标记为 `model`。

**可选云端实验**　仅在确认内置快照和复盘仍为虚构数据且允许外发后，用 macOS 终端运行 `./scripts/ollama-cloud-loop.zsh -rag`，在隐藏提示处输入 Ollama 密钥，空输入取消。会向 Ollama Cloud 发送已读观测、工具声明和本轮匹配的历史摘要，最多三次可能计费的请求。复用多轮实验的用量阈值和回退策略。不要把密钥发到聊天或放进代码。

[复盘样例](../examples/reviews) · [检索实现](../internal/app/loop_rag.go) · [测试](../internal/app/loop_rag_test.go) · [设计](../DESIGN.md#检索与排查循环)

## 根因分析实验

在 仓库根目录运行。取证使用内置虚构快照和离线 RAG 循环，无需本机模型。以下命令均不发出云端请求。

```sh
go run . rca
go run . rca -case mysql-lock
go run . rca -case mq
go run . rca -case missing
go test -p=1 -count=1 -run '^TestRCA' -v ./internal/app
```

- `analysis.facts` 保存实际读取的工具结果，`analysis.candidates` 给出可验证的假设、支持依据、反证、局限和检查步骤。
- `priority.primary` 与 `alternative` 是验证顺序。用 `evidence` 和 `counter` 回查同名工具，`incident_id` 回查本次症状已匹配的关联历史。空字符串表示该项未引用。
- `next_check` 只描述下一项建议，程序不会执行修复。缺失样例列出需要补齐的证据，不进行猜测性排序。

**可选云端分析**　确认允许将内置虚构指标、候选假设和匹配的历史原因发送给 Ollama Cloud 后，在 macOS 终端运行 `./scripts/ollama-cloud-rca.zsh`。密钥隐藏输入，空输入取消。脚本只运行 `rca -live`，有可用证据和候选时请求一次，可能计费。请勿在代码、命令参数或聊天里填写密钥。

`source=model` 表示优先级和引用通过校验。`source=rules` 时查看 `fallback` 和 `request_attempts`，区分离线、跳过和调用失败。`usage` 缺失时实际用量未知。取证无需重复之前的云端多轮实验。

[分析实现](../internal/app/rca.go) · [离线测试](../internal/app/rca_test.go) · [设计](../DESIGN.md#根因分析实验)

## 复核实验

在 仓库根目录运行。默认离线，补充数据均为教学模拟，初稿看不到这些数据。

```sh
go run . reflect
go run . reflect -probe burst
go run . reflect -probe hold
go run . reflect -probe mixed
go run . reflect -case missing
go test -p=1 -count=1 -run '^TestReflection' -v ./internal/app
```

| 参数 | 离线结果 | 解释 |
|---|---|---|
| 默认 | need_evidence | 仅凭连接池已满和获取等待，无法区分两种解释 |
| `-probe burst` | revise | 借用需求峰值上升，持有时长接近基线，改查并发需求 |
| `-probe hold` | keep | 持有变慢，需求接近基线，保留原首选 |
| `-probe mixed` | need_evidence | 两项同时升高，不强行选一个原因 |
| `-case missing` | skip | 初稿缺少必要观测，跳过复核 |

比较 `draft.priority`、`synthetic_probe`、`critique`、`final_priority` 和 `next_check`。补充样例只适用于 `mysql-pool`。复核只决定优先验证方向，不执行修复。对其他有多个候选的场景，当前实现只能提示补证。

**可选云端实验**　在 macOS 终端执行 `./scripts/ollama-cloud-reflect.zsh`。仅确认允许外发内置虚构样例后，在终端隐藏输入密钥，直接回车取消。脚本运行 `reflect -probe burst -live`。最多向 Ollama Cloud 请求两次，可能计费。第一次请求用于根因排序，第二次请求附带初稿、候选依据和模拟观测，由相同模型复核。脚本不会启动本机推理。若初稿已经选了 burst，补充数据可能支持 keep。

分别核对 `draft.source` 与 `review_source`。顶层 `request_attempts`、`known_tokens` 已含初稿，`usage_incomplete=true` 表示部分用量未知。`review_fallback` 表示未采用模型复核的原因。见[实现](../internal/app/reflection.go)、[测试](../internal/app/reflection_test.go)和[设计](../DESIGN.md#复核实验)。

## 复核结果评估

在 仓库根目录执行。八条内置样例共用 [复核实现](../internal/app/reflection.go)，不用密钥，不读取外部快照，不支持 `-live`。

```sh
go run . eval -check
go test -count=1 -v -run '^TestEvaluation' ./internal/app
```

| 组别 | 实际回放 | 通过条件 |
|---|---|---|
| 可判断方向 | 初稿 1/2，终稿 2/2，纠正 1，退步 0 | 有明确证据时保留或改到预期的优先验证方向 |
| 需要补证 | 3/3 | 未补证的池满、两项同时升高、消息积压均不强行归因 |
| 跳过复核 | 3/3 | 网络单候选保留，缺失和正常入口不排序 |

`rows` 保留每条输入的初稿、终稿、复核动作与失败原因。`passed` 表示整行通过数，方向命中不保证引用有效。`eval` 默认输出报告，`-check` 在输出后检查失败行、空集、非零请求、非零词元或用量不完整，有任意一项就返回失败。离线回放的请求数和词元数均为零。

这是已知合成案例的行为回归。补充观测只对复核可见，不能用分数增幅推断模型效果或生产准确率。见[评分逻辑](../internal/app/evaluation.go)、[故意制造退步的测试](../internal/app/evaluation_test.go)和[设计说明](../DESIGN.md#复核结果评估)。

## 初稿和复核的上下文

在 仓库根目录运行以下命令。`context` 仅预览内置虚构数据，不请求模型。区别于单步决策预览 `-after … -context`，这里比较的是根因分析与复核两轮消息。

```sh
go run . context
go run . context -messages
go test -count=1 -run '^TestAnalysisContext' ./internal/app
go run . eval -check
```

8 条场景中，2 条不排序，6 条有初稿，其中 5 条可复核。11 组消息正文总计从 23,056 字节降到 20,644 字节。`-messages` 附上两版系统和用户消息，便于独立分词。字节数与词元数使用不同单位。`eval -check` 检查原有规则行为，不评价云端模型精简后的回答质量。

`rca` 和 `reflect` 默认仍使用完整消息。显式同时传入 `-live -compact` 时才会向 Ollama Cloud 发送精简请求，可能计费，所需密钥和请求次数上限与原来的 `-live` 相同。精简版仅从模型输入省去候选的 `verify`，保留本地报告和下一步建议。见[实现](../internal/app/analysis_context.go)、[测试](../internal/app/analysis_context_test.go)和[设计](../DESIGN.md#初稿和复核的上下文)。

## 采集配置

`collect` 只使用内置虚构数据。通过 [YAML 示例](../configs/collect.example.yaml) 在内存和本机回环 HTTP 之间切换。无隐式配置文件搜索。以下三条命令分别预览设置、叠加覆盖、生成一份可回放的快照。

```sh
go run . collect -config configs/collect.example.yaml -check-config

OPSAGENT_COLLECT_CASE=mq OPSAGENT_COLLECT_WINDOW_MINUTES=5 OPSAGENT_COLLECT_TIMEOUT=3s \
  go run . collect -config configs/collect.example.yaml -timeout 1s -check-config

OPSAGENT_COLLECT_CASE=mq OPSAGENT_COLLECT_WINDOW_MINUTES=5 \
  go run . collect -config configs/collect.example.yaml -at 2026-01-08T14:17:00+08:00 -snapshot
```

每个字段依次取显式命令行参数、环境变量、YAML、默认值中第一个存在的值。`-check-config` 只打印已校验的四项设置及其来源，不开启监听、不执行采集。来源 `flag`、`env`、`yaml`、`default` 分别对应上述四层，`case` 表示使用最终场景自带的窗口。

| YAML 的 `collection` 下字段 | 环境变量 | 参数 | 有效值与默认值 |
| --- | --- | --- | --- |
| `provider` | `OPSAGENT_COLLECT_PROVIDER` | `-provider` | `http`（默认，仅回环）、`memory`（无监听） |
| `case` | `OPSAGENT_COLLECT_CASE` | `-case` | `go run . -list` 中的名称，默认 `slow` |
| `window_minutes` | `OPSAGENT_COLLECT_WINDOW_MINUTES` | `-window-minutes` | 1 到 1440 的十进制整数，无前导零。省略则跟随场景 |
| `timeout` | `OPSAGENT_COLLECT_TIMEOUT` | `-timeout` | 1ms 到 1m 的 Go 时长，默认 1s。当前窗与前窗共享时限 |

配置文件上限 16 KiB，仅允许一个非空的 `collection` 映射，拒绝未知字段、重复键、显式标签、锚点、别名、空值 null 和多个文档。先检查文件结构，再检查合并后实际生效的值。空字符串属于显式输入，生效时会报错。不会展开变量或读取模型密钥。不要将任何凭据放入 YAML。真实来源由 [SDK](#接入自定义数据源) 调用方注册。CLI 配置不能加载第三方代码、修改服务地址或启用模型。

模拟窗口长度只影响回放时间和区间，不会按新时长重新聚合虚构计数。`-at`、`-snapshot`、`-fault` 仅供本次命令使用。检查模式不能同时输出快照或注入故障。

## 模拟监控采集

在仓库根目录运行。`collect` 默认临时启动本机只读 HTTP 模拟服务，使用 11 个内置虚构场景之一，不读取本机真实指标，不调用模型。服务与入口来自所选场景，窗口长度可单独覆盖。默认按当前时间重放，可用 `-at` 固定时间。

```sh
go run . collect -case slow -at 2026-01-08T14:17:00+08:00
go run . collect -case mq
go run . collect -case missing
go test -v -count=1 -run '^TestDataSource' ./internal/app
```

第一条取北京时间 14:00 到 14:15 的完整窗，并读取 13:45 到 14:00 的基线。报告中的 06:00 到 06:15 使用 UTC。`missing` 会列出缺失的 logs、db、sql。以下两条用于故障演练，预期返回非零退出码，均不生成报告。

```sh
go run . collect -fault skew
go run . collect -fault timeout
```

保留原始聚合快照，重放同一批数据。`-snapshot` 只输出与 `-file` 兼容的 JSON，数据为教学样例。

```sh
sample=$(mktemp)
go run . collect -case slow -at 2026-01-08T14:17:00+08:00 -snapshot > "$sample" && go run . -file "$sample"
```

[适配器](../internal/app/datasource.go) · [模拟接口](../internal/app/collect.go) · [往返与边界测试](../internal/app/datasource_test.go) · [设计](../DESIGN.md#指标采集与排查分离)
