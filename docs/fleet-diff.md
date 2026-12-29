# 变更行和 Go 函数 / Changed lines and Go functions

[English](#english) · [多服务排查](fleet.md) · [业务返回位置](fleet-sites.md)

使用 `fleet --changes` 时，`changes[].candidates[].diff` 对比基线提交与部署提交中相同的 Go 文件路径。行号指向部署版本。解析时包含方法接收者、函数声明和函数体。栈帧可以落在函数体内，直接调用候选通常指向被调用函数的声明行。

| `status` | 如何理解 |
|---|---|
| `line_changed` | 部署版本的这一行出现在 Git 的新增或替换范围内。 |
| `function_changed` | 完整函数声明有变动，当前行没有直接命中。包括仅删除函数内其他行的情况。 |
| `file_changed` | 文件内容改变，基线中仍可找到逐字相同的函数声明。 |
| `unchanged` | 两个版本的文件内容对象相同。 |
| `file_added` | 基线没有该路径。可能有重命名或移动，需要核实。 |
| `unavailable` | 缺少必要对象、行号无法唯一定位、解析失败或超过限制。 |

例如，基线第 4 行是一次调试打印，第 5 行返回错误。移除打印后，返回语句变成第 4 行。Git 零上下文差异中，`+3,0` 表示第 3 行之后的删除位置，新版本该处没有新增行。程序会报告 `function_changed`。如果仅在函数前增加了另一个函数，原函数内容完全不变，即使行号移动也只报告 `file_changed`。

只读本地已提交的普通文件，拒绝符号链接、行号重映射指令和超过 1 MiB 的单个源文件。比较两个内容对象时禁用外部差异工具和文本转换，补丁最多 2 MiB。报告不会包含源码或补丁。注释和格式调整也可能改变函数文本，重复行会影响 Git 的对齐结果。这里对照的是两个版本的净变化，期间引入后又撤销的改动可能看不到。需要结合部署证据和独立复现判断故障原因。

## English

With `fleet --changes`, read `changes[].candidates[].diff` at the deployed line number. The baseline and deployment are pinned Git objects at the same relative Go path. The function span includes the declaration, receiver and body. A direct callee can use the declaration line.

- `line_changed` indicates an addition or replacement containing the deployed line.
- `function_changed` means the declaration changed elsewhere, including a deletion inside the function. A zero-length target range such as `+3,0` marks a deletion after line 3 and does not flag either surviving neighbor.
- `file_changed` means the file changed while a byte-identical declaration exists in the baseline. This covers line shifts caused by unrelated functions.
- `unchanged` means the two file blobs are identical. `file_added` means the old path was absent, which can also happen after a rename.
- `unavailable` covers missing objects, ambiguous locations, parse failures and exceeded limits.

Only committed regular files up to 1 MiB are eligible. Line directives and symlinks are excluded. The 2 MiB patch limit applies to the in-memory comparison with external diff tools and text conversion disabled. Reports omit source and patch text. Formatting edits, repeated lines and reverted changes can affect interpretation. Confirm any regression independently.
