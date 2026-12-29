# 从异常窗口追到 Go 变更 / Correlating faults with code changes

[English](#english) · [离线演示](../examples/fleet-changes) · [部署判据](fleet-rollout.md) · [变更行](fleet-diff.md) · [直接调用](fleet-callees.md)

## 先看一个容易误判的例子

订单服务部署前一个窗口有 100 行日志，未见错误。部署后相邻窗口有 100 行日志，其中 22 行错误。栈帧指向 `submit.go:4`，但 `Submit` 所在文件在两个版本中完全相同。它调用的 `Validate` 把允许的数量从大于等于 1 调整为大于 1。值为 1 的请求值得回放，用值为 2 的请求做对照。先确认失败请求实际经过了这个函数。日志行数不能当成受影响的请求数。

```sh
go build -o ./opsagent ./cmd/opsagent
bash examples/fleet-changes/replay.sh ./opsagent markdown
```

仅演示脚本创建临时虚构仓库。`fleet --changes` 对业务源码只做本地只读分析，无需模型或网络。需要 Git 和可信的本地完整仓库。程序不切换分支，不编译或运行被分析的 Go 项目。

## 接入自己的固定快照

```sh
./opsagent fleet --file windows.json --repo /path/to/service \
  --deployments deployments.json --changes changes.json \
  --frames frames.json --format markdown
```

1. 使用[窗口导出](fleet.md)和[版本证据](fleet-repair.md)。在末窗清单中提供不可变镜像摘要和对应的完整 Git 提交。映射的真实性由提供者保证。分支名、标签或当前工作区无法补全缺失的构建记录。
2. 从同一环境的发布记录中选择上一个可比较的完整提交作为 `base`。在[变更清单](fleet-rollout.md)里给出发布时间和服务来源。每个服务一行，一次最多 16 个服务，使用同一个仓库。
3. 传入[栈帧](fleet-loop.md)或 `--requests requests.json --sites` 生成的[业务码返回位置](fleet-sites.md)，也可同时使用。静态位置对应的提交必须等于部署提交。临时别名须事先在本地对齐。
4. 默认输出 JSON。用 `--format text` 或 `--format markdown` 查看核查顺序和复现建议。报告含相对路径、函数名、服务别名与提交哈希，仅供内部核查，对外分享前请复核。模型请求中不增加代码、补丁或仓库元数据。

## 如何读 changes

每组 `rollout` 保留时间、服务、来源、版本及可用的前后窗口。`aligned` 表示完整且日志量可比的相邻窗口由无错误变为有错误。`preexisting` 和 `no_onset` 是应优先检查的反例。混合窗口、缺失或低样本不能获得时间上的支持。

- 仅 `rollout.status=ready` 继续验证提交关系。`shallow_history`、`missing_commit`、`range_unavailable`、`not_ancestor` 和 `same_revision` 都停止比较，不猜测版本。`no_anchor` 表示未找到与部署提交对齐的位置。
- `compared` 表示已完成本次范围的对照，`partial` 表示部分结果，检查 `gaps`。每个服务最多 8 个原始位置，含同包一层直接调用最多 16 个位置。优先保留栈帧。整个变更分析共用 12 秒预算。截断不代表其余函数无变化。
- `evidence` 列出 `frame`、`site` 或 `callee`。同一文件行合并证据，`via` 列出调用方的位置。调用发生在锚点所属函数内，未必就在该行。`diff` 区分锚点行、函数、文件级变化、文件新增、未变和不可用。
- `history.commits` 最多列出五个按拓扑顺序返回的文件相关提交，范围为可从当前提交到达且无法从基线到达的历史。按当前路径检索，不追溯改名。`truncated` 表示还有其他记录。文件相关提交可能只改了无关逻辑。未发生净变化的路径不列提交。栈帧 `locations[].commit` 则表示该行的上次变更，可能早于基线。

| 优先级 | 触发情况 | 下一步 |
|---|---|---|
| `first` | 部署时点对齐，栈帧行、所在函数或新增文件涉及变更 | 用同一失败输入与正常对照回放两版 |
| `review` | 有上述局部变化，但只有静态线索或缺少可比的时间证据 | 核对请求执行路径及时间窗口 |
| `context` | 仅文件其他位置变化、无净变化、缺少源码，或上线前已有错误等反例 | 先核对旧故障、依赖和采样 |

同一优先级按行、函数或新文件、文件其他位置、其余证据排序。同类中栈帧优先于静态分支和直接调用，再按文件与行号稳定排序。报告始终保留 `root_cause=unknown`。

## English

Run the offline replay above to see why a change to `Validate` is worth investigating even though `Submit` is unchanged. With quantities 1 and 2, replay both versions and check whether the failed request reached the candidate. Twenty-two error lines do not establish the number of requests affected.

For your own trusted local repository, pass a fleet export, the last-window digest-to-build mapping, a [rollout manifest](fleet-rollout.md#english) and either frames or `--requests ... --sites`. Use stable aliases in one environment. Provide the prior deployed commit explicitly. Only an unambiguous deployed commit and a verified ancestor allow comparison. Shallow history, mixed final versions and missing objects prevent attribution. Time alignment alone never establishes causality.

Inspect `changes[].rollout`, `status` and `gaps` before using the candidate list. Each service has up to eight roots and sixteen positions including direct callees. A shared 12-second deadline applies. Partial results are labeled. Matched frames with local edits and comparable onset come first. Possible sites and direct callees require execution evidence. Older errors and changes elsewhere reduce priority. The [scope comparison](fleet-diff.md#english) and [call analysis](fleet-callees.md#english) are static. History lists up to five file-related commit IDs in topological order within `base..head`, without following renames or printing patch content, authors or commit messages. A file touch is not a verdict. No repository details are added to model inputs. Reports include local identifiers and should be reviewed before sharing.
