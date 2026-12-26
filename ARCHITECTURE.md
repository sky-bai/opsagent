# OpsAgent 架构与扩展边界

[快速开始](README.md) · [设计与行为细节](DESIGN.md) · [贡献指南](CONTRIBUTING.md)

读一次 `collect` 的排查路径，就能看出新增代码应该放在哪里。这个命令将虚构的本机回环 HTTP 或内存监控数据转成快照，再用离线规则生成只读报告。文件回放从同一种快照开始。模型与历史检索有各自的命令入口。

## 项目结构与导入方向

```text
cmd/opsagent/main.go ─┐
                      ├─► internal/command ─► internal/app ─┬─► internal/collection
main.go（兼容入口）─────┘                         ▲         └─► examples
外部 Go 模块 ────────────────► pkg/sdk ──────────┘
```

- 两个可执行入口只调用 `os.Exit(command.Main())`。新脚本使用 [cmd/opsagent](cmd/opsagent/main.go)，[根入口](main.go)保留原有的 `go run .`。
- [internal/command](internal/command/command.go) 获取系统参数，注册并清理中断信号，处理输出流、帮助与退出码。`Main` 返回以后才退出进程。
- [internal/app](internal/app/cli.go) 的 `Run(ctx, args, out)` 接收去掉程序名的参数，分派子命令和服务模式，向调用者返回错误。CLI、HTTP 手动诊断和 SDK 共用 [diagnose](internal/app/agent.go)。
- [pkg/correlation](pkg/correlation/replay.go) 用标准库重建单条请求的调用关系。[请求关联示例](examples/sdk-client/correlation)与 [trace-loop](internal/app/trace_loop.go) 共用 `Replay`。前者从标准输入读取导出记录，后者只开放内置虚构数据。模型只能选择本轮列出的工具与目标组合，执行和停止条件由 Go 控制。
- [pkg/sdk](pkg/sdk/sdk.go) 定义调用方使用的快照、报告和错误。Go 快照编码后与原始 JSON 一起复用[离线入口](internal/app/offline.go)的校验路径。每次调用生成独立报告，SDK 将其数据交给调用方。内部类型、调度记录与命令行格式不进入对外签名。
- [examples](examples/embed.go) 按文件名嵌入虚构快照、复盘和手册。编译结果可以在仓库以外的工作目录运行。用户传入 `-file` 的相对路径仍按进程的工作目录解析。
- [pkg/provider](pkg/provider/provider.go) 公开单窗查询、响应和数据源接口。[internal/collection](internal/collection/window.go) 依赖这个包，负责固定查询窗口和核对响应。外部实现无需导入内部包。

## 当前实现

```mermaid
flowchart LR
    config["internal/config"] --> cli["app.Run / collect.go"]
    cli --> adapter["httpMetrics or demoSource"]
    cli --> join["Registry.collectSnapshot"]
    sdk["sdk.Client.Collect"] --> join
    read -->|"Provider.Fetch"| custom["registered source"]
    custom -->|"Window"| read
    join --> read["collection.Read"]
    read -->|"Provider.Fetch"| adapter
    adapter -->|"Window"| read
    join --> validate["Registry.load"]
    file["-file"] --> validate
    client["pkg/sdk"] --> offline["app.DiagnoseSnapshot"] --> validate
    validate --> snapshot["Snapshot"]
    snapshot --> run["diagnose / run"]
    run --> report["Report"]
```

图中的箭头表示执行或数据流。采集流程中，`internal/app` 导入 `internal/collection`。CLI 使用[采集配置](internal/config/collection.go)选择内置回环 HTTP 或内存适配器，SDK 根据指定名称选择调用方注册的一个实现。两条路径都把所选实现交给 `Read`。采集包无需导入根包、HTTP 客户端、数据库或模型。

| 变更需求 | 代码入口 | 保持的约束 |
|---|---|---|
| 修改命令、超时、临时服务生命周期 | [cli.go](internal/app/cli.go)、[collect.go](internal/app/collect.go) | 在入口创建和关闭资源，传递取消信号 |
| 调整窗口与返回身份核对 | [internal/collection](internal/collection/window.go) | 同一服务、固定区间，错窗或取消的结果不可进入报告 |
| 实现新监控协议 | [datasource.go](internal/app/datasource.go) 中的 `httpMetrics` 可作示例 | 适配器负责协议、单位和错误转换，返回单窗聚合值 |
| 合并基线和验证快照 | [collectSnapshot](internal/app/datasource.go)、[snapshot.go](internal/app/snapshot.go)、[registry.go](internal/app/registry.go) | 按工具字段决定基线需求，区分零值、缺失与非法数据 |
| 调整排查步骤和证据 | [agent.go](internal/app/agent.go)、[tools.go](internal/app/tools.go)、[report.go](internal/app/report.go) | 决策只依据已读证据，报告能追溯到工具结果 |

### 增加一种来源

1. 在适配器实现 `Fetch(context.Context, provider.Query) (provider.Window, error)`。检查源系统实际返回的服务和时间范围。不要给错窗数据贴上请求中的时间标签。
2. 外部模块通过 [WithProvider](pkg/sdk/collect.go) 装配实现，调用 `Collect` 生成快照。使用 `var _ provider.Provider = httpMetrics{}` 这类编译期断言检查方法签名。
3. 先用[内存实现](internal/collection/window_test.go)测试取消、错窗与空响应，再用[协议和集成测试](internal/app/datasource_test.go)验证实际解析、零值、前窗和快照。签名匹配无法保证单位正确。
4. 原生指标如果使用秒，适配器应明确转换到项目字段规定的毫秒单位，保留缺失状态并处理范围错误。私有部署的地址和凭据留在部署环境。

`internal/collection` 只能在其父目录所界定的 Go 导入范围内使用。独立仓库不能直接依赖它。外部模块可以传入已有快照，也可以先注册单窗数据源。同名注册复制客户端的名称映射，实例由调用方管理。采集失败不返回部分结果，不自动尝试其他来源。一个请求只使用一个实现。当前仓库根目录仍是可执行程序，继续使用 `go run .`。

## 日志窗口与增量批次

[业务结果和 CRI 解析器](pkg/outcomes)只接收读取器、服务、筛选条件与映射，输出汇总。固定导出按时间窗计算，监控使用整分钟对齐的窗口。[增量命令](internal/app/tail.go)按字节预算消费完整行，复用同一套分类规则。没有新增记录时，输出空批次，不进入告警状态机。

[检查点](internal/logcursor)负责文件身份、偏移、变更检测、目录锁和原子替换。只有解析与输出成功后才能推进偏移。回调可能在提交失败前已输出，重试时下游需容忍重复。轮转和截断从零开始并标明可能的缺口。[格式、限制和演练](examples/cri)

## 监控与告警

[monitor](internal/app/monitor_cli.go) 在一轮内并发采集，完成后再等待下一轮。日志按整分钟对齐，实例观测保留自身时间。短采样不能替代历史窗口查询。[告警状态](internal/app/incident.go) 按信号和缺失集合去重。模型仅能在现有证据支持的候选中排序。[发送前](internal/app/monitor_evidence.go)按来源筛选指标并生成固定候选说明。[进程预算](internal/app/monitor_budget.go)在发起请求前原子扣次，所有提供方都由 Go 校验候选引用。[配置及用量口径](docs/monitor-ai.md)采集、云端分析和通知分别显式启用。

[历史库](internal/app/incident_store.go) 用独立的 bbolt 文件保存最近 100 条变更。控制台通过本机只读 HTTP 查看快照，无更新接口。监控历史、旧 HTTP 任务库与五分钟服务健康统计各自独立。[运行约束](docs/monitor.md)

## 如何验证边界

```sh
go list -f '{{.ImportPath}} -> {{join .Imports ", "}}' ./pkg/provider ./internal/collection
go test ./internal/command ./internal/collection ./examples
go test -count=1 -run '^TestDataSource' ./internal/app
go test ./...
go run . eval -check
(cd examples/sdk-client && GOWORK=off go test -mod=readonly ./...)
```

`pkg/provider` 只依赖 `context` 和 `time`，内部采集包额外依赖 `errors` 和该接口包。该包单测无需网络。应用包的集成测试会使用本机回环端口。额外验证可用相同的 `-case` 和固定 `-at` 分别比较 `collect -snapshot`、`collect` 和 `-case … -json` 的输出，避免因当前时间变化得到无关差异。

## 后续演进

- 按业务变化逐步拆分 `internal/app`，保留已有 CLI 参数、快照和报告格式。每一步都应能独立编译、回放和测试。
- 对外扩展需要稳定的输入输出、错误约定和示例。调整 SDK 时用[独立模块](examples/sdk-client/main_test.go)验证外部导入和错误处理，用[对照测试](internal/app/sdk_test.go)核对每个内置场景的共有字段。目录名 `pkg` 本身不提供兼容性保证。
- 通用仓库只依赖可公开复现的样例。业务专有适配器、真实事件和凭据由部署方维护。通用实现不导入部署方模块。
