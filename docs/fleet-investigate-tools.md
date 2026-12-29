# 自主调查的工具选择 / Bounded tool selection

[按需只读补查 / On-demand evidence](fleet-investigate-probe.md) · [错误分类 / Clustering](fleet-investigate-clusters.md)

[English](#english) · [跨服务补查](fleet-follow.md) · [业务结果复核](fleet-incident-review.md)

`fleet investigate` 在本机读取已导出的证据。默认工具只读取本次调查的内存汇总。显式使用 `--probe-config` 时可以按需查询单个短窗口。模型可以选下一步或停止，不能指定命令、查询语句、路径或工具参数。

| 模式 | 行为 |
| --- | --- |
| `rules` | 按请求、依赖、基线、历史的顺序，最多读取三个已注册工具，不调用模型 |
| `preview` | 只显示首轮脱敏提示。可读取初始计数，不执行候选工具，不请求模型 |
| `ollama-cloud` | 仅在授权并显式启用后，从进程环境读取 `OLLAMA_API_KEY`。每轮最多一次可能计费的模型选择，不自动重试 |

预览和云端模式在决定是否询问模型前，先排除没有任何记录的入口请求和依赖调用。若也没有已恢复的同模式历史，唯一可执行的检查便是基线。此时 `stop=only_baseline`，预览不构造模型消息，云端模式仅运行本地基线，无需密钥，不计时且不占用付费登记。默认规则模式仍显式列出缺失项，便于定位证据缺口。

每个事件的一次调查共享 90 秒期限。单次云端调用沿用 60 秒上限。命令行使用 `--review` 选模式。云端模式必须指定 `--case` 和已创建的独立私有目录 `--review-dir`。`--budget` 可选 1–3，默认 3。同一事件先登记再调查，即使超时或失败也不重新申请。首轮提供 `signal` 作为初始线索，含累计错误行和已知失败、未知情况的计数。初始线索不占轮数。每轮最多执行一个工具，之后从候选中移除。后续轮次保留初始线索及本次已完成的观察。

下面是一个虚构的第二轮用户消息。首轮选择了 `requests`。12 行错误关联到 5 个请求，其中一个明确失败，两个结果未知。不能将错误行数与独立请求数相加。

```json
{
  "signal": {"status":"partial","count":12,"failures":1,"unknown":9},
  "observations":[
    {"tool":"requests","observation":{"status":"partial","count":5,"failures":1,"unknown":2}}
  ],
  "allowed":["dependencies","baseline","history","stop"],
  "remaining":2
}
```

只接受一个 JSON 对象，如 `{"tool":"dependencies"}` 或 `{"tool":"stop"}`。额外字段、重复键、越界或重复工具都会终止本次调查。观察状态限 `observed`、`partial`、`missing`。计数为 0 到 100,000,000,000,000 的整数，失败数不超过对应观察数量。不同工具的未知项可能是覆盖缺口，不能直接当作失败。云端只收到固定指令、候选、轮数和这些匿名统计。不会发送服务别名、日志、指纹、跟踪编号，也不回传模型原文。

`steps` 记录已完成的读取。`requests` 统计模型请求尝试，`valid` 统计通过校验的选择，包含主动停止。`known_tokens` 只累计已知用量，缺失部分见 `unknown_usage`。`stop` 区分模型停止、工具耗尽、预算耗尽、取消、超时和无效结果。停止本身不能证明根因。

请求工具按独立请求统计。依赖工具统计调用、失败及覆盖缺口。基线工具统计窗口、恶化次数及间断。历史工具仅在先前已观察到相同模式恢复时可用，返回先前已恢复的事件数。

在仓库根目录运行以下离线示例与模拟模型测试。无需凭据。

```sh
go run ./cmd/opsagent fleet investigate --file examples/fleet/investigate.json --review preview
go test -count=1 ./internal/app -run '^TestFleetAutoTools|^TestFleetNoticeAudit'
```

## English

The investigation reads bounded local summaries by default. Explicit probing permits scoped reads. Rules try requests, dependencies, baseline and history in order, up to three tools. Preview shows the first prompt without tool execution or billing. Explicit Ollama Cloud mode can spend up to the supplied `--budget` of 1–3 requests (default 3), with no retries. Supply one `--case` and a private `--review-dir`. Keep its claim files to prevent paid replays, even on error. A run shares a 90-second deadline. Each cloud call is capped at 60 seconds.

Preview and cloud selection omit request and dependency tools when their inputs are absent. With only a baseline left, preview produces no prompt and cloud mode performs the local check without credentials, a claim or a paid call (`only_baseline`). Rules still report missing checks for diagnostics.

The initial signal costs no decision round. Subsequent messages include that signal, completed observations, remaining checks and the remaining budget. Only fixed instructions, enum values and anonymous counts leave the process. Missing coverage is uncertainty. Error rows, distinct requests and coverage gaps have different units. A single validated `tool` field selects a remaining check or `stop`. Repeated, out-of-scope and malformed choices terminate the run. No model text, command, path or executable argument is forwarded. Valid decisions include stop. Unknown usage is tracked separately from known tokens. A stop reason is not a root cause.

## 逐窗通知审计 / Notification audit

`fleet --notify dingtalk` 可选 `--audit-dir`。`fleet investigate --notify dingtalk` 必须指定。仅在已授权的真实通知场景使用，预览不写入审计文件。提前创建独立的私有目录，权限设为 `0700`，与通知状态和模型预算目录分开。文件系统需支持同目录硬链接。一个目录只供一个稳定的发送流使用。

每个窗口产生一份 `notice-YYYYMMDDTHHMMSSZ-05m.json`，以 UTC 窗口结束时间和分钟数为键。`schema` 为 1。`summary` 中的 `status` 区分无通知、限流、受理和未确认投递。`opened` 和 `recovered` 是本窗候选数。`sent` 只表示接口受理。基础 `fleet` 另记静音、证据核对次数、模型候选是否可用和本进程可统计的请求用量。重放外部候选不产生本进程模型请求。指纹模式另记升级数与决策原因。文件不含通知正文或凭据。

先写入临时文件并同步，然后以只读权限链接到最终文件名。重放跳过写入，冲突不覆盖。记录发生在投递决策之后，进程中断可能留下审计缺口。失败会以非零退出码报告，须先核实实际投递状态，切勿通过删除限流状态来补发。审计文件没有自动清理策略，请按存储预算自行归档和轮转。目录所有者仍可删除文件，不能作为不可篡改的存证。

Live `fleet --notify dingtalk` optionally accepts `--audit-dir`. The equivalent `fleet investigate` delivery requires it. Use a pre-created private directory (0700) per stream on a filesystem supporting hard links. A UTC window end and duration identify one read-only JSON record. Counts describe candidates. Check status to distinguish acceptance, throttling and failure. Replays do not overwrite existing results. A handoff incurs no new model request. A crash between delivery and recording can leave a gap. Investigate nonzero exit codes before retrying. Keep the shared delivery state and rotate the audit files separately. Directory owners can remove records.
