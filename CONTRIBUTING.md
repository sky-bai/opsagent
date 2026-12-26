# 参与 OpsAgent 开发

[Run static analysis, vulnerability checks and coverage locally · 运行质量与安全检查](docs/quality.md)

OpsAgent 帮助值班工程师用只读指标排查故障。每项新功能都要让不了解原业务的开发者能独立复现、检查判断依据、验证改动。当前版本支持本地快照回放，开发和测试无需生产账号。

新增代码前先查看[架构与扩展边界](ARCHITECTURE.md)，确认对外行为、适配器和内部规则各自的归属。

## Contributing in English

Use the [quick start](README.en.md) with fictional inputs. For bugs, include the commit, command, expected behavior and observed behavior. For a change, open a focused pull request with tests and compatibility notes. Run `go test ./...` separately at the root, in `examples/sdk-client` (both Go 1.22+) and in `examples/mcp-stdio` (Go 1.25+). See the [module checks](#运行入口和测试) below. Use [private reporting](SECURITY.md) for security issues.

## 提出需求

用一条 **Issue（问题或功能提议）** 说明谁遇到了什么问题。给出最小的虚构输入、当前行为、期望行为和验收条件。标明哪些结论需要补充证据，哪些操作超出本次范围。第一个例子见 [Redis 排障计划](DESIGN.md#redis-排障)。

## 新增数据源

适配外部指标请实现 [provider.Provider](pkg/provider/provider.go)，参考[独立调用方](examples/sdk-client/providers/main.go)。按来源返回实际服务和窗口，转换单位并传播取消信号。用[采集测试](pkg/sdk/collect_test.go)检查错窗、跨服务、缺少基线和读取失败。替换来源时，既要比较等价输入的快照与报告，也要单独改变新来源的一个指标，确认旧客户端仍能读到原值。数据源提供观测，新增分析规则和工具另行处理。

## 新增排障工具

先读 [redisTool](internal/app/tools.go) 和 [diskSpaceTool 测试](internal/app/registry_test.go)。对于一个只依赖自身数值的工具，可以按下列步骤接入。

1. 在 `internal/app` 包内实现 [Tool 接口](internal/app/registry.go)。Spec 声明唯一名称、用途及字段单位、上限。名称不可用 `finish`。如有跨字段约束，提供 Validate。Execute 只使用本组指标并返回信号。
2. 按需设置 Entry、Optional 与 Priority。说明何时能查、缺组后如何处理、优先级并列时排在哪里。触发条件只依赖已读信号和组是否存在。独立建议可填 Verify，需要联合其他证据时再补 [报告规则](internal/app/report.go)。
3. 将实现加入 [builtinTools](internal/app/tools.go) 后重新编译。`-tools`、`-tool` 帮助、校验、模型候选说明和补查上限共用这个目录。使用 `NewRegistry` 创建独立测试目录，避免改写全局状态。
4. 给出虚构快照和可复现命令。新增内置场景还需更新 [嵌入清单](examples/embed.go)和[资源测试](examples/embed_test.go)。只在本地测试注入的工具无需加入内置目录。

保持默认路径离线、只读。示例仅使用虚构数据，保留本地文件与模型请求的隔离。不要把真实日志、凭据、内部地址或客户数据放入代码、提交历史、问题描述和截图。业务特有配置留在部署侧，文档写明默认值及适用范围。

## 运行入口和测试

| 从仓库根目录执行 / Run from the repository root | 覆盖范围 / Scope | Go |
| --- | --- | --- |
| `GOWORK=off go test -mod=readonly ./...` | CLI、SDK 和内部包 / Core | 1.22+ |
| `(cd examples/sdk-client && GOWORK=off go test -mod=readonly ./...)` | 独立调用方 / SDK consumer | 1.22+ |
| `(cd examples/mcp-stdio && GOWORK=off go test -mod=readonly ./...)` | 独立客户端与服务端 / MCP client and server | 1.25+ |

首次贡献可以从一个内置样例开始。复现一条命令，对照 [JSON 字段](README.md#对照三份报告)，写出预期与实际差异。若要改动诊断规则，请添加一个能区分“没有数据”和“数值为零”的回归测试，可参考 [TestMissingAndZero](pkg/sdk/sdk_test.go)。

新脚本优先构建 `./cmd/opsagent`。兼容入口 `go run .` 共享相同的 `command.Main`。保持参数与信号处理只有一份实现。业务命令返回错误，由进程边界转换成退出码。在模块根目录运行 `go test ./...`，只测命令边界用 `go test ./internal/command`，只测应用用 `go test ./internal/app`。仅执行 `go test .` 不会覆盖内部包。

修改 [Go SDK](pkg/sdk/sdk.go) 或诊断行为时，维护结构化报告和错误约定。运行 `go test ./pkg/sdk ./internal/app` 后，再从根目录运行 `(cd examples/sdk-client && GOWORK=off go test -mod=readonly ./...)`。示例有自己的 `go.mod`，主模块的 `go test ./...` 不会进入该目录。

## 持续集成

[CI 工作流](.github/workflows/ci.yml) 在目标为 main 的拉取请求和 main 推送时运行，也可从 [Actions](https://github.com/sky-bai/opsagent/actions/workflows/ci.yml) 手动触发。三组任务在独立的 Linux 环境运行。

| 任务 | 检查范围 |
| --- | --- |
| Go 1.22.x / checks | 项目声明的最低 Go 系列。验证依赖、格式、静态检查、构建、两个模块的普通测试、配置和离线评估 |
| Go stable / race | 运行三个模块的竞态测试，并对独立 MCP 模块执行静态检查、构建与客户端探测 |
| Archives and container | 交叉编译四份原生程序包，验证 Linux amd64 回放、容器最小权限、停止信号和离线导入 |

任务只授予仓库内容读取权限，检出后不保存凭据。工作流不加载真实模型密钥或启用在线模型测试。安装工具链及下载依赖需要网络，部分测试在本机回环地址启动模拟服务。提交同一 PR 的新版本时会取消其过时运行。工作流本身不改变分支保护设置。

在根目录用 Bash、Go 1.25+ 和 jq 复现三个模块的关键检查。仅使用 Go 1.22 时请按上表运行前两个模块。`GOWORK=off` 避免本机工作区影响独立示例。`gofmt -l` 有输出时显式返回失败。运行竞态测试需支持 cgo 的工具链。

```bash
set -euo pipefail
export GOWORK=off OPSAGENT_LIVE_MODEL=''
unset OLLAMA_API_KEY DEEPSEEK_API_KEY
files=$(gofmt -l .)
if [ -n "$files" ]; then
  printf '%s\n' "$files"
  exit 1
fi
for module in . examples/sdk-client examples/mcp-stdio; do
  (
    cd "$module"
    go mod download
    go mod verify
    go vet -mod=readonly ./...
    go test -mod=readonly -count=1 ./...
    go test -race -mod=readonly -count=1 ./...
  )
done
go build -mod=readonly -o ./bin/opsagent ./cmd/opsagent
bash scripts/check-replay.sh ./bin/opsagent
./bin/opsagent eval -check
```

[回放脚本](scripts/check-replay.sh)先调用[入门检查](scripts/check-quickstart.sh)，再验证配置覆盖、消息积压快照、排查演练、重新规划与协作场景。修改示例时同步验证预期。`eval -check` 使用内置场景，若用例为空、存在失败、发生模型请求、有已知词元消耗或用量不完整，命令会失败。

## 提交改动

每个 **Pull Request（合并请求）** 聚焦一个可验证的变化。说明关联问题、改动前后的结果、对已有用户的影响及验证情况。若改变命令参数、快照字段或报告格式，写出旧用法是否仍然有效，必要时附迁移示例。

提交 Go 代码前，在包含 `go.mod` 的目录检查格式、测试、静态分析和并发访问。以下命令供本地复现，模型协议测试会在本机回环地址启动临时模拟服务。

```sh
gofmt -l .
go test ./...
go vet ./...
go test -race ./...
```

### 合并前核对

- [ ] 新用户能根据 README 的命令和虚构样例复现结果，无需公司环境或真实模型。
- [ ] 测试覆盖正常、异常、阈值边界、缺失和非法输入。已有样例的查询顺序与报告如有变化，已说明原因。
- [ ] 单项查询和完整排查各有预期结果，报告能追溯到实际读取的证据。
- [ ] 已更新相关参数、指标说明和示例输出，注明实际执行的检查、未验证项及限制。

## 发布准备

参照[安装与发布说明](RELEASING.md)核对交付物。同步维护 [嵌入资源](examples/embed.go) 和 [Docker 构建文件清单](.dockerignore)。

发布前检查提交范围和历史记录，核对许可证、第三方声明与敏感信息。用全新检出验证中英文快速开始和独立 SDK 示例，再更新[变更记录](CHANGELOG.md)，注明兼容性、升级步骤和已知限制。发现安全问题请按[安全说明](SECURITY.md)私下报告。

## 交互回放与插图 / Interactive replay and assets

打开 [site/index.html](site/index.html) 即可本地预览。部署只发布 [Pages 工作流](.github/workflows/pages.yml) 列出的五个文件。修改内置场景时，在仓库根目录运行下列命令。请检查生成差异、两种语言的场景名称、字段单位与排查建议。只允许公开的虚构样例进入浏览器文件。

Open the local HTML file in a browser. Regenerate the bundled reports after changing built-in cases, review the diff, and check labels, units and suggested checks in both languages. The exporter runs the CLI's built-in offline cases only. Never add production samples.

```sh
go run ./scripts/generate-demo
go run ./scripts/generate-demo -check
go test -count=1 ./scripts/generate-demo
```

[终端 GIF 生成方法 / Rebuild the terminal GIF](scripts/render-terminal.py) · [架构图 / Architecture](docs/assets/architecture.svg) · [标志 / Logo](site/logo.svg)
