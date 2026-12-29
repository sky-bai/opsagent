# 从栈帧查同包调用 / Following direct Go calls

[English](#english) · [业务码返回分支](fleet-sites.md)

假如栈帧落在 `Submit` 内，函数本身没有改动，同包的 `Reserve` 却刚刚变化，就值得对照两次发布的 `Reserve`。单靠静态分析无法确认某个请求是否真正执行过它。要验证这条线索，需要同一请求的跟踪证据，或在隔离环境回放。

```go
func Submit() {
    Reserve()
    Dispatch()
}
func Reserve() {}
func Dispatch() { Persist() }
func Persist() {}
```

针对 `Submit` 的核查只返回 `Reserve`、`Dispatch` 的声明位置。结果不会继续进入 `Persist`。程序检查锚点所在函数的整个函数体，因此可能包含别的条件分支。

## 结果和限制

- 每个目标只含仓库相对路径 `file`、函数声明起始行 `line` 和函数名 `function`。重复调用合并，按路径、行号、名称排序，最多四个。
- 读取固定提交中的普通 Go 文件，不运行构建、测试或业务代码。跳过测试、隐藏文件、下划线开头的文件及 vendor 目录。未选择操作系统、架构或构建标签，因此条件编译的候选需要另行核对。
- 只跟踪同目录、同包、可以唯一匹配的无接收者函数声明。跳过方法、选择器、显式类型实参、函数变量、递归自调用以及闭包内部调用。按语法作用域排除局部同名变量。点导入、锚点落在闭包内或一行包含多个函数时不猜测绑定。
- 目录树清单上限 1 MiB，最多 128 个待查文件，每文件上限 1 MiB，合计 8 MiB。兄弟文件不完整时，无法排除重复定义，放弃整个目录的候选。

| Status | 含义 |
|---|---|
| `matched` | 找到静态候选 |
| `no_calls` | 未找到符合条件的直接调用，仍可能有动态调用 |
| `ambiguous` | 锚点或部分声明不确定，其他明确目标仍可保留 |
| `truncated` | 超过搜索或目标数量上限 |
| `unavailable` | 源码、提交、树清单或解析不可用，包括超时、符号链接与行号重映射 |

## English

Inspect the entire enclosing function at a pinned local Git commit. For `Submit` above, the candidates are `Reserve` and `Dispatch`. The scan stops before `Persist`. Each target contains only a relative path, declaration line and function name. A target can sit on an untaken branch. Confirm it with a matching trace or isolated replay.

The parser follows plain calls to unique package-level functions in the same directory. It excludes shadowed identifiers, method dispatch, selectors, explicit type arguments, function variables, recursion and nested closures. Dot imports and ambiguous declaration locations prevent guessing. It does not select a build profile. Check build constraints before relying on a candidate.

Targets are deduplicated and ordered by path, line and name. `matched` indicates static candidates, `no_calls` means none qualified, and `ambiguous` indicates uncertain bindings. `truncated` marks a cap of four targets, 128 files, 1 MiB per file or 8 MiB total. `unavailable` covers inaccessible objects, oversized tree listings (1 MiB), parse failures, line directives and symlinks. Incomplete file scans yield no targets. No target code is executed.
