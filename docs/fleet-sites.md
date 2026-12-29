# 从业务码定位返回分支 / Business response sites

[English](#english)

业务码常量可能在多个处理函数中返回。`fleet --sites` 从[已核对的常量](fleet-business.md)出发，在同一个 Git 提交中寻找返回语句和响应调用。候选位置供人工排查，不能据此断定某次请求走过该分支。

## 虚构示例

使用[业务失败示例](fleet-business.md)中的 `requests.json`。假设本地订单服务仓库的 `go.mod` 声明 `module example.test/shop`，并且以下两个文件已提交。

```go
// internal/orders/errors.go
package orders

const ProcessingFailed = 73
```

```go
// api/checkout.go
package api

import enum "example.test/shop/internal/orders"

func Checkout(ctx Context) {
    response.ErrorWithCodeAndData(ctx, enum.ProcessingFailed, nil)
}

func Retry() int {
    return enum.ProcessingFailed
}
```

以上仅展示相关代码，省略上下文类型和响应工具的定义。将 `--repo` 指向该业务仓库根目录，在 OpsAgent 项目根目录运行。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --requests requests.json --repo /path/to/shop --sites
```

JSON 中的 `sites` 会保留 `Checkout` 的 `response` 候选和 `Retry` 的 `return` 候选。示例中另外两种业务失败没有核实过的常量，因此还有一条服务级 `no_anchor`。用 `--format text` 可查看文字摘要。没有真实服务仓库时，可在 OpsAgent 仓库运行以下离线测试。

```sh
go test -count=1 -run '^TestFleetSites' ./internal/app
```

## 字段与状态

`service` 为服务别名。`declaration`、`constant`、`revision` 标记声明文件、常量和扫描提交。`anchor` 继承常量核对结果。`revision_matched` 表示与指定提交匹配，`local_candidate` 表示使用核对时的本地 HEAD，二者都不能证明线上版本。

| `status` | 含义 | Meaning |
| --- | --- | --- |
| `candidate` | `file`、`line` 和 `function` 给出候选语句的相对路径、物理起始行和函数名。`kind` 为 `return` 或 `response` | Relative path, physical starting line and function of a return or response candidate |
| `no_anchor` | 该服务至少有一部分业务失败缺少核实过的常量 | Some failures have no verified declaration |
| `source_unavailable` | 提交或声明文件不可用，或无法重新核对原声明 | Commit or declaration unavailable |
| `not_found` | 在支持的语法与范围内没有找到候选 | No supported site found in scope |
| `truncated` | 扫描不完整或达到候选上限。已找到的候选仍会保留 | Partial scan or candidate limit reached. Earlier candidates are retained |

多个候选可能来自同一个请求样本。不能用候选条数计算失败请求数，也不能把 `truncated` 当作没有故障。还需通过部署版本、请求链路或隔离回放核实。

## 匹配规则与开销

- 同包引用要求目录和包名一致。跨包引用需要已提交的 `go.mod`，校验完整导入路径、导出常量和显式别名或实际包名。跳过点导入、局部同名变量和匿名函数体。
- 识别直接返回、响应调用的直接参数，以及结构体或映射中的 `Code`、`ErrCode`、`ErrorCode`、`err_code` 和 `error_code` 字段，字段名不区分大小写。已支持的响应方法见下方英文部分。记录物理行，不受 `//line` 指令影响。
- 仅读取提交中的普通文件，排除符号链接、`vendor` 和 `_test.go`。不读取工作区源码，不执行构建，不做类型检查，不判断构建标签，也不跟踪变量传递和自定义包装器。
- Git 操作共用 8 秒预算。每个提交的目录清单上限 2 MiB。超过 32 个 Go 文件时，先在已校验路径中按常量名做字面量筛选，整个命令最多搜索 2,048 个文件、合计 16 MiB，每批路径参数最多 90 KiB。再读取并解析最多 128 个文件（含模块文件），合计 8 MiB，单文件上限 1 MiB。每个服务的每个常量定位条目最多保留 8 个候选。
- 输出不含源码片段和业务码数值。报告仍含相对路径、函数名、常量名和提交号，分享前应核对披露范围。

## English

Use `--sites` with both `--requests` and `--repo`. Start with the fictional [business review sample](fleet-business.md). The snippets above show two locations in the same committed Go module, with unrelated declarations omitted. Run the command from the OpsAgent root and point `--repo` at the service checkout. The example yields a response call in `Checkout`, a return in `Retry` and a service-level `no_anchor` for failures without verified constants.

Each `sites` row carries a service alias. Where available, `declaration`, `constant` and `revision` identify the source anchor. `anchor` preserves `revision_matched` for a pinned commit or `local_candidate` for the HEAD observed during declaration review. Neither proves the deployed version. Multiple sites can refer to one request. Check deployment records, traces or isolated replay before drawing conclusions.

- Same-package references require the same directory and package name. Cross-package references require a committed module declaration, a matching full import path, an exported constant and an explicit alias or declared package name. Files with dot imports, shadowing locals and anonymous function bodies are excluded.
- Supported responses are `JSON`, `JSONP`, `PureJSON`, `AbortWithStatusJSON`, `Fail`, `Failure`, `FailWithCode`, `WriteError`, `SendError`, `Respond`, `Reply`, `ErrorWithCode` and `ErrorWithCodeAndData`. The parser checks direct return values, direct arguments and keyed payload fields named `code`, `errcode`, `errorcode`, `err_code` or `error_code`, case-insensitively.
- Only committed regular files are read. Symlinks, vendor trees and test files are excluded. No working-tree source, compilation, type checking, build-tag selection or data-flow analysis is involved. Custom wrappers may be missed.
- Git reads share eight seconds. Tree metadata is capped at 2 MiB per revision. Above 32 Go files, a literal prefilter searches up to 2,048 validated files totaling 16 MiB across revisions, with at most 90 KiB of path arguments per batch. Source parsing reads at most 128 files including module files, totaling 8 MiB, each at most 1 MiB. Each verified anchor returns up to eight candidates.
- No source snippets or numeric business codes appear in site results. Review paths, identifiers and commit IDs before sharing.
