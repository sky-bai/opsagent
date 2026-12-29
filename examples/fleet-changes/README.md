# 从栈帧追到变更函数 / From a frame to a changed callee

[English](#english) · [部署时间判据](../../docs/fleet-rollout.md) · [直接调用解析](../../docs/fleet-callees.md)

## 离线复现

在源码根目录运行。需要 Bash 和 Git，编译命令还需 Go 与已缓存的模块。已有支持 `--changes` 的二进制文件时，可跳过编译，直接替换脚本的第一个参数。

```sh
go build -o ./opsagent ./cmd/opsagent
bash examples/fleet-changes/replay.sh ./opsagent
bash examples/fleet-changes/replay.sh ./opsagent json
```

脚本在独立临时仓库里创建两次本地提交和虚构的输入清单，退出时清理。示例不会编译或执行订单代码，不访问网络或模型。可选第二个参数为 `markdown`（默认）、`text` 或 `json`。

## 看什么

订单服务在 00:05 UTC 切换版本。前后两个 5 分钟窗口各有 100 行日志，错误行从 0 变为 22。部署清单把虚构的镜像摘要关联到第二个提交。栈帧指向 `submit.go:4` 的 `Submit`。这个函数始终调用 `Validate`，只有 `validate.go` 中的判断从 `quantity >= 1` 改为 `quantity > 1`。

| 结果 | 核查方向 |
|---|---|
| `timing=aligned` | 核对部署时间与错误出现的顺序。 |
| `validate.go:3` · `callee` · `function_changed` · `review` | 比较两个版本的 `Validate`。第 3 行是函数声明，实际修改在函数体内。 |
| `submit.go:4` · `frame` · `unchanged` · `context` | 入口调用点没有变化。沿静态调用检查被调用函数。 |

接下来可以对两份构建分别用数量 1 和 2 做对照，核实真实失败请求是否经过这一分支。22 行错误不能推导出 22 次失败。报告保留 `root_cause=unknown`。

## English

Run the commands above from the source root with Bash, Git and a local OpsAgent binary that supports `--changes`. The first command builds it if Go and the required modules are available. The script accepts the binary path and an optional format (`markdown`, `text` or `json`). It creates two commits and synthetic input files in an isolated temporary repository, then removes them on exit. It runs no order code, remote services or models.

Both five-minute windows have 100 log lines. Errors go from 0 to 22 after the 00:05 UTC rollout. The synthetic image digest maps to the second commit. The frame points to the unchanged call in `Submit` at `submit.go:4`. Its direct callee `Validate` changed the quantity check from `>= 1` to `> 1`. The report prioritizes the callee for review and retains the frame as context. Test quantities 1 and 2 against both builds and verify the request path before attributing a failure. The result remains `root_cause=unknown`.
