<p align="center">
  <img src="site/logo.svg" width="76" height="76" alt="">
</p>

<h1 align="center">OpsAgent</h1>

<p align="center"><strong>用 Go 做只读故障排查，沿着证据决定下一步查什么。</strong></p>

<p align="center">
  <a href="https://sky-bai.github.io/opsagent/"><strong>在线回放故障</strong></a> ·
  <a href="#第一次运行">终端试用</a> ·
  <a href="docs/guide.md">完整手册</a> ·
  <a href="README.en.md">English</a>
</p>

<p align="center">
  <a href="https://github.com/sky-bai/opsagent/actions/workflows/ci.yml"><img src="https://github.com/sky-bai/opsagent/actions/workflows/ci.yml/badge.svg?branch=main" alt="持续集成"></a>
  <a href="https://github.com/sky-bai/opsagent/releases/tag/v0.17.0"><img src="https://img.shields.io/badge/release-v0.17.0-17615b" alt="发布版 v0.17.0"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.22%2B-116785" alt="Go 1.22 或更高版本"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-475569" alt="Apache 2.0"></a>
</p>

[开发版体验 · 按事件调查](docs/fleet-investigate.md)可离线回放同一服务的两种故障，核对独立失败请求、传播线索和恢复复盘。

订单接口的 P95 从 **120 ms 升至 3,200 ms**，CPU 却只有 32%。先查机器，还是先查数据库？OpsAgent 按顺序记录每次检查，标出缺失数据，并为每个排查方向列出证据和验证方法。

[打开交互演示](https://sky-bai.github.io/opsagent/)，切换故障场景，对照检查记录和原始 JSON。浏览器回放的是预先生成的虚构样例，无需账号、模型密钥或后端服务。

![终端中的 OpsAgent 只读故障回放](docs/assets/terminal.gif)

## 第一次运行

安装 Go 1.22 或更高版本后，从任意目录运行。Go 会从模块源获取公开版本及依赖。排查使用内置快照和离线规则。

```sh
go run github.com/sky-bai/opsagent/cmd/opsagent@v0.17.0 -case slow
```

也可[下载 v0.17.0](https://github.com/sky-bai/opsagent/releases/tag/v0.17.0)，按照[安装说明](RELEASING.md)校验并解压，再运行 `./opsagent -case slow`。下载版请看[对应版本手册](https://github.com/sky-bai/opsagent/blob/v0.17.0/docs/guide.md)。

**[多服务日志排查](docs/fleet.md)**　从源码仓库根目录运行下面的离线示例。用[七个虚构服务](examples/fleet/windows.json)查看同窗报错，再对比失败与成功请求。无需密钥。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --requests examples/fleet/requests.json --repair --format text
```

末窗有两个服务报错。先查 `orders`，它的失败样本有 Redis 相关证据。`payments` 的慢调用只出现在成功样本里，还需要补证。[查看核查分数的依据](docs/fleet-rank.md)和[修复建议的适用条件](docs/fleet-repair.md)。程序不会改动业务代码。

- [对照就绪清单](docs/fleet-inventory.md)，识别[日志缺口](docs/fleet-gaps.md)，区分缺观测、采样零行和同一服务的单条路径缺口。
- [判断 HTTP 2xx 业务结果](docs/fleet-outcomes.md)，按[已审核的业务码表](docs/fleet-business.md)区分正常拒绝和异常，再[跨服务追踪失败请求](docs/fleet-trace.md)，核对[时间精度](docs/fleet-precision.md)。
- [按证据补查](docs/fleet-investigation.md)，结合[依赖、代码位置与历史案例](docs/fleet-loop.md)逐轮核实。云端复核需另行开启。

**业务异常核查**　[业务分类、定时任务与重试](docs/fleet-patterns.md) · [跨窗趋势](docs/fleet-trends.md) · [动态假设和异常触发](docs/fleet-hypotheses.md) · [故障日报](docs/fleet-daily.md)

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --signals examples/fleet/signals.json --auto-review --format markdown
```

`--auto-review` 默认离线。自动付费复核须显式设置 `--review ollama-cloud`、`--review-state` 并提供密钥。`fleet daily` 从本地窗口导出目录生成日报，需要定时运行时请配置外部调度器。

**v0.17.0 · 定位短时延迟突增**　[回放 30 秒突增](docs/fleet-burst.md)，核对受影响接口和连续超时。查看[业务环节耗时](docs/fleet-stages.md)，识别哪些步骤有独立计时。

**v0.16.0 · 从错误行查到业务结果**　两个服务各有 7 行错误。用[业务证据](docs/fleet-terminal-evidence.md)查看哪次远程调用返回异常码、哪个任务超时后重试成功。下面用本地规则[分级](docs/fleet-incident-review.md)并预览钉钉消息，无需密钥。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/notice-batch-windows.json \
  --terminal-evidence examples/fleet/terminal-evidence.json \
  --incident-review rules --notify preview
```

[批量核查](docs/fleet-notice-evidence.md)只在严格条件下静音零星取消。[可选的采集器](docs/fleet-terminal-collector.md)可按窗口补查。模型复核默认关闭。若已单独运行云端复核，可用 [`--notice-advice`](docs/fleet-notify.md) 在通知时校验并展示选中的预设建议，无需再次请求模型。

**代码关联**　订单入口没有变化，为什么上线后多了 22 行错误？从[离线 Git 示例](examples/fleet-changes)追到刚改过的校验函数。查看[部署与代码关联](docs/fleet-changes.md)了解证据、反例及排查顺序。变更只作为排查候选，实际请求路径仍需验证。

**预测验证**　虚构案例预测错误会消失，下一窗却仍有 22 行错误。查看[预测验证与质量报告](docs/fleet-verify.md)、[反思与只读补查](docs/fleet-reflect.md)、[异常时间线与历史经验](docs/fleet-incidents.md)。另可为付费复核设置[自适应间隔](docs/fleet-adaptive.md)。

```sh
go run ./cmd/opsagent fleet verify --dir examples/fleet-verify/windows \
  --reviews examples/fleet-verify/reviews --checks examples/fleet-verify/checks.json \
  --memory examples/fleet-verify/memory.json --environment lab --format markdown
```

**钉钉告警与恢复**　群通知默认关闭。用虚构数据[预览告警](docs/fleet-notify.md)，无需凭据，不发送消息。启用加签投递后，同一状态文件下的告警和恢复合并限流，尝试间隔至少 30 分钟，北京时间每天最多 6 次。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/notify.json --auto-review --notify preview --format text
```

**故障证据**　[业务码返回位置定位](docs/fleet-sites.md)、[跨服务逐层补查](docs/fleet-follow.md)和[匿名事件归并](docs/fleet-clusters.md)。逐项[核对假设的证据与缺口](docs/fleet-confidence.md)，再[生成本地 Markdown 缺陷报告](docs/fleet-bug.md)。

**故障知识库**　[检索历史案例、解释未命中并检查有效期](examples/casebook) · [离线验收与指标](docs/casebook-acceptance.md) · [生成本地故障报告](docs/incident-report.md)

**接口初诊**　[接口诊断与证据面板](docs/rca-acceptance.md) · 在[接口发现](docs/discovery.md)中加 `--discovery-rca` 并使用新历史库。默认本地分析，云端复核需另行开启。

**多接口监控**　[同一份日志监控 2 至 8 个接口](docs/cri-follow.md#同一份日志监控多个接口)，分别查看延迟、错误率、告警与恢复。

**增量监控**　[用持续追加的容器日志监控一个接口](docs/cri-follow.md)，查看跨批次 P95、慢请求占比、5xx 和日志缺口。

**Nginx 监控**　[按 P95 查看慢接口排行和耗时趋势](docs/monitor.md#接口耗时趋势)，用 `--api-p95-ms` 识别持续偏慢。升级 Nginx 监控时请[新建历史库](docs/monitor.md#nginx-监控历史兼容性)。

**联合排查**　[用 v0.17.0 复现一次接口变慢](examples/incident)，对比 Nginx 访问日志，脱敏并关联应用事件、Linux 采样和数据库快照。原生安装包自带示例，离线即可运行。

**排障案例 001**　[标签打印成功了，接口为什么还多等了 650 毫秒？](examples/incidents/device-command-polling) 在源码仓库里回放虚构请求，用调用链和任务时间线验证轮询延迟。

**可选模型排序**　[用三组虚构告警验证云端排序，查看模型接入和预算设置](docs/monitor-ai.md)。默认关闭模型调用，演练脚本从源码目录运行。

**容器日志与断点续读**　[按时间窗分析 CRI，或从上次的位置接着读](examples/cri)。支持 Linux 和 macOS 上的本地文件，无需集群权限。`tail` 的每批报告还会显示剩余字节数、追平状态和本批匹配日志的消费延迟。

[轮转后续读与历史缺口](examples/cri#轮转后续读与历史缺口) · [七组对照结果](docs/resources/rotation-recovery.md)

**业务结果与运行开销**　[复现 HTTP 200 下的业务失败](examples/outcomes) · [查看 CPU、内存与耗时实测](docs/resources.md)。原生包内含业务结果样例，测量脚本在源码仓库中。

**自动监控**　[用虚构数据体验告警与恢复](docs/monitor.md)，或[回放 MySQL、Redis 和 RabbitMQ 采样](examples/sources)。下载并解压后运行以下命令，再打开[本机控制台](http://127.0.0.1:8787/)。演练不需要密钥。

```sh
./opsagent monitor --demo --every 5s --dashboard 8787
```

### 对照三份报告

在上面的命令中更换 `-case` 参数。追加 `-json` 可查看实际读取的 `evidence`、缺失的 `missing` 和建议的 `findings`。

| 样例 | 报告里能看到什么 | 下一步 |
| --- | --- | --- |
| [slow](examples/slow.json) | 连接池占用 98/100，慢 SQL 从 3 条增至 156 条 | 按请求核对取连接和执行 SQL 的时间。窗口统计还无法确认因果 |
| [missing](examples/missing.json) | 接口变慢，但日志、连接池和慢 SQL 数据缺失 | 补齐同一服务和时间窗的数据，未知值不能按零处理 |
| [quiet](examples/quiet.json) | 只读了入口指标，P95 为 145 ms | 本轮未触发下游排查，其他组件的健康状况仍未知 |

### 从源码运行

[v0.17.0](CHANGELOG.md#v0170) 的命令行程序包含 `drill`、`replan` 和 `team`。[独立 MCP 示例](examples/mcp-stdio)需使用 Go 1.25+ 单独构建。用同一份虚构告警比较两种计划。

```sh
git clone https://github.com/sky-bai/opsagent.git
cd opsagent
go run ./cmd/opsagent replan -static
go run ./cmd/opsagent replan
```

两次都先查接口、主机和日志。固定计划把最后两次读取用在连接池和慢 SQL 上。动态计划从日志发现 Redis 超时，转查缓存命中率和回源查询量，报告会列出尚未检查的 `db` 和 `sql`。[查看重规划规则和预算](docs/guide.md#动态任务规划)

## 排查流程

![架构图：输入快照或采集数据，校验后执行只读检查，输出证据、缺失项和建议](docs/assets/architecture.svg)

- **输入**　从内置样例、[脱敏快照](docs/guide.md#用自己的脱敏快照练习)或显式注册的[数据源](pkg/provider/provider.go)获取指标。
- **决策**　默认由 Go 规则选择下一步。可选的模型实验有独立入口，云端调用可能发送数据并产生费用。启用前请阅读[使用边界](docs/guide.md#多轮排查实验)。
- **输出**　按顺序保留观测，区分已检查、缺数据和待核实的结论。你可以用 [CLI](docs/guide.md#使用方式)、[本机 HTTP 演示](docs/guide.md#本机-http-服务)或 Go SDK 获取报告。

## Go SDK

外部模块使用 `go get github.com/sky-bai/opsagent/pkg/sdk@v0.17.0`。将一份快照的原始 JSON 字节传入 `sdk.New().DiagnoseJSON(ctx, raw)`，检查错误后再读取 `report.Missing` 和 `report.Findings`。[完整示例](examples/sdk-client/main.go) · [自定义数据源](docs/guide.md#接入自定义数据源)

| 排查方向 | 可运行的示例 |
| --- | --- |
| 请求为什么慢？ | [访问日志](examples/sdk-client/accesslog) · [请求关联](examples/sdk-client/correlation) · [连接池](examples/sdk-client/pooldiag) · [慢 SQL](examples/sdk-client/slowsql) |
| 负载为什么变化？ | [Redis](examples/sdk-client/redisdiag) · [消息队列的 14 组样例](examples/sdk-client/mqdiag) · [网络耗时](examples/sdk-client/netdiag) |
| 如何接入其他工具？ | [阿里云响应离线回放](examples/sdk-client/aliyun) · [MCP 客户端](examples/sdk-client/mcpwalk) · [独立 MCP 服务端](examples/mcp-stdio) |

<details>
<summary>按主题查阅完整手册</summary>

- <a name="协作排查实验"></a>[协作排查实验](docs/guide.md#协作排查实验) · <a name="双专家与调度"></a>[双专家与调度](docs/guide.md#双专家与调度) · <a name="按需查阅已确认的旧案"></a>[按需查阅已确认的旧案](docs/guide.md#按需查阅已确认的旧案) · <a name="技能和审批"></a>[技能和审批](docs/guide.md#技能和审批)
- <a name="同题比较"></a>[同题比较](docs/guide.md#同题比较) · <a name="动态任务规划"></a>[动态任务规划](docs/guide.md#动态任务规划) · <a name="端到端故障演练"></a>[端到端故障演练](docs/guide.md#端到端故障演练)
- <a name="核对一笔慢请求"></a>[核对一笔慢请求](docs/guide.md#核对一笔慢请求) · <a name="接入自定义数据源"></a>[接入自定义数据源](docs/guide.md#接入自定义数据源) · <a name="使用方式"></a>[使用方式](docs/guide.md#使用方式) · <a name="本机-http-服务"></a>[本机 HTTP 服务](docs/guide.md#本机-http-服务)
- <a name="用自己的脱敏快照练习"></a>[用自己的脱敏快照练习](docs/guide.md#用自己的脱敏快照练习)
- <a name="redis-快照回放"></a>[Redis 快照回放](docs/guide.md#redis-快照回放) · <a name="mysql-快照回放"></a>[MySQL 快照回放](docs/guide.md#mysql-快照回放) · <a name="linux-资源压力回放"></a>[Linux 资源压力回放](docs/guide.md#linux-资源压力回放) · <a name="验证"></a>[验证](docs/guide.md#验证)
- <a name="工具目录与本轮候选"></a>[工具目录与本轮候选](docs/guide.md#工具目录与本轮候选)
- <a name="本机-webhook-告警回放"></a>[本机 Webhook 告警回放](docs/guide.md#本机-webhook-告警回放) · <a name="异步告警与任务查询"></a>[异步告警与任务查询](docs/guide.md#异步告警与任务查询) · <a name="持久化与重启恢复"></a>[持久化与重启恢复](docs/guide.md#持久化与重启恢复) · <a name="自动重试与人工复核"></a>[自动重试与人工复核](docs/guide.md#自动重试与人工复核)
- <a name="工具熔断与恢复探测"></a>[工具熔断与恢复探测](docs/guide.md#工具熔断与恢复探测) · <a name="部分排查报告"></a>[部分排查报告](docs/guide.md#部分排查报告) · <a name="观察告警工作池"></a>[观察告警工作池](docs/guide.md#观察告警工作池) · <a name="值班排查顺序"></a>[值班排查顺序](docs/guide.md#值班排查顺序)
- <a name="让本机模型选择下一步"></a>[让本机模型选择下一步](docs/guide.md#让本机模型选择下一步) · <a name="单步回放"></a>[单步回放](docs/guide.md#单步回放) · <a name="离线预览提示词"></a>[离线预览提示词](docs/guide.md#离线预览提示词) · <a name="离线上下文预览"></a>[离线上下文预览](docs/guide.md#离线上下文预览)
- <a name="上下文预算与压缩"></a>[上下文预算与压缩](docs/guide.md#上下文预算与压缩)
- <a name="跨任务记忆与历史复盘"></a>[跨任务记忆与历史复盘](docs/guide.md#跨任务记忆与历史复盘) · <a name="历史故障向量检索"></a>[历史故障向量检索](docs/guide.md#历史故障向量检索) · <a name="检索增强生成离线预览"></a>[检索增强生成离线预览](docs/guide.md#检索增强生成离线预览)
- <a name="运维手册分块"></a>[运维手册分块](docs/guide.md#运维手册分块) · <a name="手册元数据过滤"></a>[手册元数据过滤](docs/guide.md#手册元数据过滤) · <a name="混合检索实验"></a>[混合检索实验](docs/guide.md#混合检索实验) · <a name="重排序实验"></a>[重排序实验](docs/guide.md#重排序实验)
- <a name="deepseek-单步实验"></a>[DeepSeek 单步实验](docs/guide.md#deepseek-单步实验) · <a name="ollama-cloud-单步实验"></a>[Ollama Cloud 单步实验](docs/guide.md#ollama-cloud-单步实验) · <a name="多轮排查实验"></a>[多轮排查实验](docs/guide.md#多轮排查实验) · <a name="函数调用实验"></a>[函数调用实验](docs/guide.md#函数调用实验)
- <a name="检索与排查循环"></a>[检索与排查循环](docs/guide.md#检索与排查循环)
- <a name="根因分析实验"></a>[根因分析实验](docs/guide.md#根因分析实验) · <a name="复核实验"></a>[复核实验](docs/guide.md#复核实验) · <a name="复核结果评估"></a>[复核结果评估](docs/guide.md#复核结果评估) · <a name="初稿和复核的上下文"></a>[初稿和复核的上下文](docs/guide.md#初稿和复核的上下文)
- <a name="采集配置"></a>[采集配置](docs/guide.md#采集配置) · <a name="模拟监控采集"></a>[模拟监控采集](docs/guide.md#模拟监控采集)

</details>

## 参与项目

项目处于早期开发阶段。欢迎[认领入门任务](https://github.com/sky-bai/opsagent/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22)或[提交反馈](https://github.com/sky-bai/opsagent/issues/new/choose)。请附版本、命令、预期和实际结果，仅使用虚构数据。安全问题请[私下报告](SECURITY.md)。

[贡献指南](CONTRIBUTING.md) · [开发路线](ROADMAP.md) · [架构](ARCHITECTURE.md) · [设计说明](DESIGN.md) · [变更记录](CHANGELOG.md) · [Apache 2.0](LICENSE) · [第三方声明](THIRD_PARTY_NOTICES.md)
