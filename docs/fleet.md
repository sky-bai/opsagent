# 多服务日志分诊 · Fleet triage

[English](#english) · [业务告警分级与根因复核](fleet-incident-review.md) / [Incident review](fleet-incident-review.md#english) · [RPC 与执行终态](fleet-terminal-evidence.md) / [Completion evidence](fleet-terminal-evidence.md#english) · [虚构窗口数据](../examples/fleet/windows.json) · [钉钉通知](fleet-notify.md) / [DingTalk alerts](fleet-notify.md#english)

[按故障指纹调查与复盘 / Incident investigation](fleet-investigate.md) 使用独立的事件导出格式，可从源码离线体验。

从 v0.11.0 开始提供。`fleet` 读取一份预先整理好的服务日志统计，默认离线生成核查报告。基础命令不访问日志平台。可选用 Ollama Cloud 调整核查顺序，或配置[依赖拓扑与自动补证](fleet-investigation.md)来核查假设。只有显式指定 `--collector` 或 `--follow-collector` 才会启动外部采集器。输入是日志行数，同一个请求可能产生多条日志。

使用原生包可直接运行[联合示例](fleet-rank.md)，同时启用[业务码核查](fleet-business.md)、[跨服务追踪](fleet-trace.md)和[日志缺口发现](fleet-gaps.md)。

v0.12.0　[业务分支 / Sites](fleet-sites.md) · [递归核查 / Follow-up](fleet-follow.md) · [事件归并 / Clustering](fleet-clusters.md) · [证据强度 / Confidence](fleet-confidence.md) · [报告 / Report](fleet-bug.md)

**v0.13.0 新增**　[业务分类、定时任务与重试](fleet-patterns.md) · [跨窗趋势](fleet-trends.md) · [动态假设和异常触发](fleet-hypotheses.md) · [故障日报](fleet-daily.md)

**New in v0.13.0** · [Error classes, scheduled jobs and retries](fleet-patterns.md#english) · [Trends](fleet-trends.md#english) · [Hypotheses and anomaly triggers](fleet-hypotheses.md#english) · [Daily reports](fleet-daily.md#english)

`--auto-review` 默认离线。自动付费复核须显式设置 `--review ollama-cloud`、`--review-state` 并提供密钥。`fleet daily` 从本地窗口导出目录生成日报，需要定时运行时请配置外部调度器。

`--auto-review` stays offline by default. Paid automatic review requires `--review ollama-cloud`, `--review-state` and a key. Run `fleet daily` on local window exports, using an external scheduler for recurring reports.

## v0.15.0 代码关联 / Code correlation

使用 `--changes` 将可信部署版本、栈帧或业务返回点与本地 Git 变更关联。先试[离线示例](../examples/fleet-changes)，再看[输入格式和证据边界](fleet-changes.md)。未提供此选项时不执行这组核查。

See the [offline demo](../examples/fleet-changes#english) and [input and evidence guide](fleet-changes.md#english) to compare pinned builds against Go frames and response sites with `--changes`.

## v0.15.0 跨窗验证 / Forecast verification

在源码根目录离线运行，或在原生安装包中把 `go run ./cmd/opsagent` 换成 `./opsagent`。质量报告中的词元用量来自示例文件。

Run from the source root or replace `go run ./cmd/opsagent` with `./opsagent` in a native archive. It reads local files only. Token counts come from the fixture.

```sh
go run ./cmd/opsagent fleet verify --dir examples/fleet-verify/windows \
  --reviews examples/fleet-verify/reviews --checks examples/fleet-verify/checks.json \
  --memory examples/fleet-verify/memory.json --environment lab --format markdown
```

`orders` 下一窗仍有 22 行错误，反驳了短暂预测。程序改查流量变化，并对照独立请求数和重试。后续窗口可见一次恢复和一次复发。历史案例 `KB-1401` 只提供线索。

The next window still contains 22 error lines. The replay revisits the forecast and checks traffic, distinct requests and retries. Later windows show one recovery and one recurrence. Historical case `KB-1401` provides a lead only.

[预测验证与质量报告 / Verification and quality](fleet-verify.md) · [反思与补查 / Reflection and follow-up](fleet-reflect.md) · [时间线与历史经验 / Timelines and memory](fleet-incidents.md) · [可选付费调度 / Adaptive paid reviews](fleet-adaptive.md)

## 先运行示例

在源码根目录执行。第一条输出 JSON，第二条使用便于阅读的文本格式。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json
go run ./cmd/opsagent fleet --file examples/fleet/windows.json --format text
```

示例有三个相邻的五分钟窗口，首窗从 UTC 00:00 开始，末窗覆盖 00:10 到 00:15。输出 `services` 中每项含 `service`、`source`、`state`、`next_check` 和 `windows`。顶层 `counts` 按状态统计服务数。文本版每窗依次显示错误行数、带级别的行数和总行数，`—` 表示缺少观测。顶层 `root_cause` 保持 `unknown`。

| 状态匹配顺序 | 示例服务 | 判断依据 |
| --- | --- | --- |
| `recurring` | orders | 先有错误，至少一个非空、级别完整的窗口零错误，末窗重新出现错误。两次错误之间不能出现空窗、缺窗或缺级别，两个错误窗也须完整标级。 |
| `errors` | payments | 末窗有错误。中间窗缺失，不能判为再次出现。 |
| `volume_drop` | shipping | 紧邻前窗有错误，末窗行数从 100 降到 20，达到下降 80% 的门槛。降至零也算，缺窗不算。 |
| `missing` | search | 末窗是 `null`，无法确认日志量。 |
| `empty` | mailer | 末窗已采集，返回零行，未满足上面的骤降条件。 |
| `unlabeled` | exports | 末窗 16 行中只有 11 行可识别级别，未识别到错误。 |
| `quiet` | catalog | 末窗非空、级别完整，未发现错误。 |

多项条件同时满足时取表中靠前的状态。同状态下，末窗错误数多的在前，再按服务名升序。即使 `payments` 的错误数比 `orders` 多，后者仍排在前面。零错误无法证明服务恢复，尤其在日志量下降、采集中断或级别缺失时。

`counts` 统计各状态的服务数。`coverage` 按窗口从早到晚统计有观测的服务数（`reported`，含零行）、有日志的服务数（`nonempty`）、非空且级别完整的服务数（`fully_labeled`）和至少一行错误的服务数（`with_errors`）。级别不完整时仍可能观察到错误。

## 读懂分诊报告

- `correlations` 按时间列出至少两个服务报错的窗口。`window` 从 1 开始，`services` 包含所有观测到错误的服务。`started` 仅收录紧邻前窗完整无错、本窗完整有错的服务，两窗都要非空。示例第 3 窗中 `orders` 和 `payments` 同时段报错，只有 `orders` 满足转换条件。同窗报错无法证明先后顺序或共同根因。
- `diagnosis.prior_overlap` 从旧到新分别计算各历史窗与末窗都观测到错误的服务数。示例为 `[2, 0]`，第 1 窗和第 3 窗都有 `orders` 和 `payments` 报错。第 2 窗的 0 表示没有观测到交集，`payments` 恰好缺窗，不能据此判定恢复。
- `priorities` 是独立的服务核查队列。先查连续至少两窗有错或错误复发的服务（`first`），再查其余末窗有错的服务（`next`），随后核实观测缺口或日志量骤降（`verify`），最后观察完整无错的服务（`observe`）。`level` 仅表示核查顺序，业务影响仍待查证。
- `reasons` 列出判断依据。`streak` 从末窗向前数连续有错的窗口，部分标级但有错也计入，缺窗或未见错误即中断。同级依次按连续窗数降序、末窗错误行数降序、上表状态顺序、服务名升序排列。`latest_errors` 只在有错误时输出，判断缺窗要看 `windows`。
- `diagnosis.summary` 概述末窗，`diagnosis.checks` 列出核查方向 `id`、涉及的服务 `services` 和建议 `action`。示例依次建议对照调用链（`compare_traces`）、核实 `orders` 的业务结果（`inspect_service`）、检查四个服务的采集与流量（`verify_coverage`）。末窗至少两个服务满足 `started` 时还建议核对变更（`compare_changes`）。没有异常或覆盖缺口时仅建议核对业务基线（`check_baseline`，`services` 为 `[]`）。

## 可选的模型复核

本节介绍未配置补证源的基础命令。多轮补证的费用上限和额外计数见[多服务排查循环](fleet-loop.md)。

先预览准备发出的消息。确认统计数据获准外发、可接受费用，并通过环境变量 `OLLAMA_API_KEY` 安全提供凭据后，再单独运行第二条命令。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json --review preview
```

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json --review ollama-cloud
```

- `--review off` 为默认值，`preview` 在 `diagnosis.preview` 显示模型消息。两者均不读取密钥、不发请求。预览中可核对服务总数 `service_count`、各窗 `coverage`、逐窗交集 `prior_overlap`、末窗状态计数 `latest_states`、首位服务连续有错窗数 `leading_error_streak` 和候选 `options`。其中 `options[].services` 是数量。仅有一个候选时，预览和云端模式都跳过复核，`diagnosis.fallback` 为 `single_check`。
- `ollama-cloud` 最多向 `https://ollama.com/api/chat` 发送一次可能计费的请求。使用 `deepseek-v4.1-flash:1214`，思考档位 `max`，超时 60 秒，生成上限 8,192 个词元（含思考），不重试。消息仅含固定提示、汇总统计和候选编号。服务名、来源、时间戳、文件路径和逐服务明细均留在本地。完整报告含服务别名，分享前应另行检查。
- `diagnosis.source` 默认为 `rules`。模型必须返回两个不同的候选编号，经校验后才改为 `model`，将两项移至队首，其余核查项保持原顺序。服务队列、证据和建议文本始终由本地生成。认证失败、超时或无效回答会保留规则顺序并记录 `fallback`。有可用用量数据时，`diagnosis.usage` 列出 `prompt_tokens`、`completion_tokens` 和 `total_tokens`。缺少用量不代表没有费用。

## 准备自己的文件

- 使用非空普通 JSON 文件，最大 256 KiB，拒绝符号链接、重复键和未知字段。只保留统计数值以及非敏感的服务与来源别名。
- `schema` 固定为 1。`start` 是按分钟对齐的首窗起点，可使用示例中的 UTC 格式。`minutes` 是每窗时长，取 1 至 60 的整数。
- `services` 包含 1 至 256 个唯一服务。每项都要提供 `service` 和 `source`，长度均为 1 至 63 个 ASCII 字符，以字母或数字开头，其余可用字母、数字、下划线、点或短横线。每个服务全程固定一个来源。不要把可能重复收录同一日志的来源相加。
- `windows` 按从旧到新依次提供 2 至 12 个相邻窗口，所有服务窗口数一致。无法取得的窗口填 `null`，不要删除该位置或补零。已采集的窗口必须填写总行数 `lines`、可识别级别的行数 `labeled` 和错误行数 `errors`。三者均为整数，满足 `0 <= errors <= labeled <= lines <= 1000000000`。

## English

Available since v0.11.0. See the [combined example in the native archives](fleet-rank.md#english). Run the two commands above from the repository root for JSON (default) or text. The fictional file contains three consecutive five-minute windows starting at 00:00 UTC. The command reads a local file and runs offline by default. Optional cloud review can reorder checks. See [dependency mapping and hypothesis checks](fleet-investigation.md#english) for evidence files and trusted collectors. Only an explicit `--collector` or `--follow-collector` launches an external program. One request can produce multiple log lines.

The output lists `service`, `source`, `state`, `next_check` and `windows` under `services`. Top-level `counts` groups services by state. Text mode shows errors, labeled lines and total lines in that order. A dash indicates a missing observation. The first applicable state wins. Within a state, rows sort by descending final error count, then ascending service name.

| State precedence | Fictional service | Interpretation |
| --- | --- | --- |
| `recurring` | orders | Errors returned in the final window after earlier errors and at least one nonempty, fully labeled window with zero errors. Any missing or empty window or incomplete labels break the sequence. |
| `errors` | payments | Errors in the last window. The missing middle window prevents a recurrence claim. |
| `volume_drop` | shipping | The preceding window had errors and line count fell by at least 80%, here from 100 to 20. Zero lines qualify, a missing window does not. |
| `missing` | search | The last window was unavailable. |
| `empty` | mailer | Collection returned zero lines without triggering the volume-drop rule. |
| `unlabeled` | exports | No errors detected, but only 11 of 16 lines had identifiable levels. |
| `quiet` | catalog | A nonempty, fully labeled final window had no errors. |

No state confirms recovery. The top-level `root_cause` stays `unknown`.

Use a nonempty regular JSON file up to 256 KiB. Symlinks, duplicate keys and unknown fields are rejected. Set `schema` to 1, `start` to a minute-aligned first-window timestamp and `minutes` to an integer from 1 through 60. Supply 1–256 distinct service names. Both `service` and `source` must match `^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`. Keep one fixed source per service and avoid adding overlapping sources.

Provide the same 2–12 adjacent windows per service, oldest first. Preserve each unavailable slot as `null`. Every measured window requires integer counts for all lines, lines with recognized levels and errors, with `0 <= errors <= labeled <= lines <= 1000000000`.

`counts` groups services by final state. Each `coverage` entry counts services for one window, oldest first. `reported` includes observed zero-row windows. `nonempty` requires some logs and `fully_labeled` requires a nonempty window with every severity known. `with_errors` includes any observed errors, even with partial severity coverage.

### Read the report

- `correlations` lists windows with errors in at least two services. Each one-based `window` lists all affected `services`. A service joins `started` only when the previous window showed zero errors and the current one shows errors, both nonempty and fully labeled. In window 3, `orders` and `payments` have errors but only `orders` meets that condition. Co-occurrence establishes neither event order nor a shared cause.
- `diagnosis.prior_overlap` counts services with errors observed in both each earlier window and the final window, oldest first. Here `[2, 0]` captures `orders` and `payments` in windows 1 and 3. The zero for window 2 does not prove recovery because `payments` is missing there.
- `priorities` ranks the investigation independently of the state table. The `level` order is `first` (at least two consecutive error windows or recurring errors), `next` (other current errors), `verify` (coverage or volume concerns), then `observe` (quiet). Business impact remains unknown.
- `reasons` explains each decision. The trailing `streak` counts windows with observed errors, including partially labeled windows. A gap or a window with no observed errors breaks the streak. Within a level, sort by descending streak and final error count, then state precedence and ascending name. Only positive `latest_errors` values appear. Check `windows` for missing observations.
- `diagnosis.summary` describes the final window. Each entry in `diagnosis.checks` has an `id`, `services` and an `action`. The example suggests `compare_traces`, `inspect_service` for `orders`, then `verify_coverage` for four services. At least two transitions in the final `started` list also trigger `compare_changes`. If every service is quiet, the only check is `check_baseline` with `services` set to `[]`.

### Optional model review

These limits apply without an evidence source. See [fleet investigation loops](fleet-loop.md#english) for multi-round budgets and additional counts.

Run the preview first. Only run the second command if the aggregates are approved for sharing, costs are acceptable and `OLLAMA_API_KEY` has been supplied securely through the environment.

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json --review preview
```

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json --review ollama-cloud
```

- Both `--review off` (default) and `preview` skip credentials and network access. Preview shows the messages under `diagnosis.preview`. Inspect `service_count`, window `coverage`, `prior_overlap`, `latest_states`, the top service’s `leading_error_streak` and `options`. Each `options[].services` value is a count. With one candidate, both preview and cloud modes skip review and set `diagnosis.fallback` to `single_check`.
- `ollama-cloud` makes at most one potentially billable request to `https://ollama.com/api/chat` with `deepseek-v4.1-flash:1214`, `max` thinking, a 60-second timeout, an 8,192-token generation limit including thinking, and no retries. Messages carry fixed instructions, aggregate counts and candidate IDs. Names, sources, timestamps, file paths and individual service histories stay local. Review the full report before sharing it as it contains service aliases.
- `diagnosis.source` changes from `rules` to `model` only after validating two distinct candidate IDs. These checks move to the front. Remaining checks keep their order. Service ranking, evidence and displayed advice stay local. Authentication failures, timeouts and invalid selections keep rule order and record a `fallback` reason. When available, `diagnosis.usage` includes `prompt_tokens`, `completion_tokens` and `total_tokens`. Charges may apply even if usage is unavailable.
