# 多服务排查循环 · Fleet investigation loop

[English](#english) · [窗口格式](fleet.md) · [补证协议](fleet-investigation.md) · [案例库](../examples/casebook/README.md) · [部署与请求核对](fleet-repair.md) · [Repair review](fleet-repair.md#english)

## 用虚构数据运行

从源码根目录执行。这里用[部署键名和调用链对端别名](../examples/fleet/metadata.json)发现依赖，用[末窗补证](../examples/fleet/evidence.json)验证假设。默认不调用模型。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --discover examples/fleet/metadata.json \
  --evidence examples/fleet/evidence.json --rounds 3 --format text
```

`orders` 和 `payments` 指向同一缓存别名。规则先查 Redis，只有 `orders` 的两行错误命中。尽管允许三轮，首轮命中就会结束。两个服务都有 MySQL 键名，但缺少具体实例，不能推断共享数据库。`root_cause` 仍为 `unknown`。

## 发现依赖

`--discover` 只解析指定的本地 JSON 文件，不扫描集群、进程环境或原始链路。导出前去掉连接串、主机地址、真实系统标识和环境变量值。示例使用 `schema: 1`，`services` 包含 1–256 个唯一服务，服务须出现在窗口文件中。每项包含以下字段。

- `service` 为稳定别名。`keys` 必填，可用空数组。每服务最多 256 个环境变量名，每个最长 128 个 ASCII 字符，以字母或下划线开头，其后可含数字。
- 精确识别大写前缀 `MYSQL`、`REDIS`、`MQ`、`RABBITMQ`、`AMQP`、`KAFKA`、`ROCKETMQ` 或 `PULSAR` 与后缀 `_HOST`、`_ADDR`、`_URL`、`_DSN`、`_ENDPOINT`、`_BROKERS` 或 `_BOOTSTRAP_SERVERS` 的组合。其他合法键名如 `DB_HOST` 不参与判断。
- 可选 `peers` 数组记录链路中对端的 `system`（上述前缀的小写形式）和 `alias`（非敏感实例别名）。后六种消息系统归入 `mq`。同一别名必须始终指代同一个实例。
- 文件上限 256 KiB，最多 1,024 条对端记录和 1,024 条发现的边。`discovered` 列出发现结果。可与 `--topology` 合并查看 `topology`。未知实例标为 `unknown`，不会覆盖同一服务同类依赖的已知目标，也不会跨服务合并。

## 核查轮次

`--rounds` 默认 1，最大 3。多轮需要 `--evidence` 或 `--collector`。沿用[受信采集器协议](fleet-investigation.md#补证协议)。只采集一次，复用同一批末窗统计，避免轮次之间因日志补写改变分母。

1. 在 `investigation.hypothesis` 查看首轮选择。只有完整补证后未命中（`no_match`）才可继续选择尚未核查的方向。
2. 查看 `investigation.followups` 和 `investigation.stop`。命中、缺少可靠观测、主动停止、无剩余候选或轮数用尽都会终止循环。对照统计 `alternatives` 不等于模型做过的选择。
3. `--review preview` 可离线核对模型消息，不执行外部采集器。显式选择 `--review ollama-cloud` 前先确认授权、费用与 `OLLAMA_API_KEY`。每轮最多一次可能计费的 Max 请求，三轮最多三次。后续选择新增的信息限于未命中类别和剩余候选。模型失败后其余选择使用规则。代码、帧、案例叙述和实例别名不发送给模型。

### 决定何时取证

- `--plan model-first` 是默认顺序。先选方向，模型首轮选择停止时不执行采集。
- `--plan evidence-first` 需要补证源。先收集同一窗口的证据。只有总数全部对齐后才允许请求模型，额外发送每类关键词命中的服务数量 `matched_services`，不发送逐服务明细。规则优先选择有实际命中的方向。即使模型随后选择停止，本地仍保留已核实的三类统计。
- 使用外部采集器预览时不启动程序，实际命中数量未知。可用 `--evidence` 和 `--review preview` 预览完整的静态文件投影。请在实际调用前核对授权和成本。

### 让第一轮未命中

以下虚构反例不提供依赖映射，规则在并列时先选 MySQL。首轮完整补证为零，第二轮改查 Redis，出现一次命中后 `stop` 为 `signal`。若将预算改成 1，则首轮后 `stop` 为 `budget`。

```sh
trial=$(mktemp -d)
cat > "$trial/rows.json" <<'JSON'
{
  "schema": 1, "start": "2026-01-01T00:10:00Z", "end": "2026-01-01T00:15:00Z",
  "rows": [
    {"service":"orders","errors":2,"mysql":0,"redis":1,"mq":0},
    {"service":"payments","errors":8,"mysql":0,"redis":0,"mq":0}
  ]
}
JSON
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --evidence "$trial/rows.json" --rounds 3 --format text
```

## 在本机定位 Go 栈帧

将以下虚构帧保存为 `frames.json`。示例行号仅演示格式。实际使用时必须核实服务、末窗起止、仓库相对路径、行号和部署版本。

```json
{
  "schema": 1,
  "start": "2026-01-01T00:10:00Z",
  "end": "2026-01-01T00:15:00Z",
  "frames": [
    {"service": "orders", "file": "internal/orders/cache.go", "line": 42}
  ]
}
```

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json --frames frames.json
```

`--frames` 接受 1–32 个末窗报错服务的 Go 帧，文件最大 256 KiB。可追加 `--repo /absolute/path/to/trusted-repository` 指向单个可信本地 Git 仓库根目录。每帧可带 `revision`，填写部署版本的完整 40 位小写十六进制提交号。工具只读当前 `HEAD` 的已提交对象，不编译业务代码，不读取工作树改动，不切换版本。只解析普通 Go 文件（最多 1 MiB），Git 定位共用 5 秒预算。

| `locations[].status` | 含义 |
|---|---|
| `frame_only` | 未提供仓库，仅保留帧信息。 |
| `source_unavailable` 或 `unresolved` | 无法读取或解析源码，或不能唯一定位所在函数。 |
| `revision_mismatch` | 声明的部署版本与本地 `HEAD` 不同，跳过源码定位。 |
| `local_candidate` | 找到函数，但没有输入部署提交号。 |
| `revision_matched` | 找到函数，且输入的提交号与 `HEAD` 一致。仍需独立核实线上实际构建。 |

可选 `commit` 是 Git 历史中该行最近一次变更的线索。浅克隆不会给出该字段。帧可能仅指向记录错误的位置，不能据此认定引入故障的提交。

## 只记住人工确认的案例

以下命令将[单条虚构案例](../examples/fleet/confirmed.json)写入新的本地文件，再按示例窗口结束时间回放。请在同一个终端中运行。

```sh
bookdir=$(mktemp -d)
go run ./cmd/opsagent casebook learn --file examples/fleet/confirmed.json \
  --confirm KB-7101 --out "$bookdir/cases.json"
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --evidence examples/fleet/evidence.json \
  --casebook "$bookdir/cases.json" --environment lab
```

- `learn` 需要一条已脱敏、人工审核、状态为 `confirmed` 的案例，审核时间不得在未来，`--confirm` 须与编号一致。追加时指定 `--base` 旧库和另一个全新 `--out` 路径。拒绝覆盖及重复编号，合并后最多 128 条、64 KiB。请使用支持硬链接的本地目录。
- `--casebook` 和 `--environment` 必须同时提供。`history` 按环境、服务、窗口结束时的有效期及全部所需信号检索，每个末窗报错服务最多三条。示例中的 `orders` 有错误和已核对的 Redis 命中，可找回 `KB-7101`。通用 MQ 命中无法确认 RabbitMQ。
- 召回只提供历史编号、版本、匹配信号与固定核查建议。当前证据不会自动写入案例库。完整报告可能含本地路径片段、函数名、提交号和业务别名，分享前需再次脱敏。

## English

Run the first example from the repository root. Both services share a cache alias. Only `orders` has Redis keyword hits, so the rule-selected first round ends the loop. The two MySQL key names cannot establish a shared instance. The root cause stays unknown.

### Discovery and bounded checks

`--discover examples/fleet/metadata.json` reads a local projection only. It does not inspect the running environment. Supply schema 1, 1–256 unique services in the window file and a required `keys` array per service. Include names only, never values. Use up to 256 ASCII environment names per service, each at most 128 characters, starting with a letter or underscore and continuing with letters, digits or underscores. The exact uppercase prefixes and suffixes listed above can be combined, for example `MYSQL_HOST` and `REDIS_ADDR`. Generic keys are ignored.

Optional `peers` entries use a lowercase `system` from the same prefix list and an anonymized `alias`. All messaging systems map to `mq`. Use one stable alias per instance. The file limit is 256 KiB with up to 1,024 peers and 1,024 discovered edges. Inspect `discovered` and the merged `topology` when using `--topology`. An unknown target never replaces a known one or joins unrelated services.

`--rounds` defaults to one. Two or three rounds require `--evidence` or a [trusted collector](fleet-investigation.md#english). All rounds share one collection. Only a complete `no_match` allows another choice. A hit, insufficient evidence, a stop decision or exhausted choices or budget ends the loop. Read `investigation.hypothesis`, `followups` and `stop`. Comparison counts are separate from model choices.

The default `--plan model-first` can stop before any collection. With `--plan evidence-first` and an evidence source, collect before choosing and send only after all totals reconcile. The extra `matched_services` field counts services with keyword signals by family. Preserve local observations even if the model stops. Collector preview cannot show counts it has not fetched. Use a static evidence file to preview the full projection.

Start with `--review preview` to inspect messages without invoking the model or collector. With approved data, budget and `OLLAMA_API_KEY`, `--review ollama-cloud` allows one billable Max request per round, at most three. Follow-ups add only missed categories and remaining choices. Rules handle remaining choices after a model failure. Source, frames, case narratives and instance names stay local.

The second shell example uses synthetic counts without any mapping. MySQL has no hits, so the second round checks Redis and stops on a signal. Reduce the budget to one to see `budget` instead.

### Code and memory

Save the JSON example above as `frames.json`. Use `--frames frames.json` for 1–32 Go frames from services with errors in the exact final window. Limit the file to 256 KiB. Without `--repo DIR`, results are `frame_only`. Supply one trusted Git root to inspect committed regular Go files up to 1 MiB at local `HEAD` under a shared five-second budget. This never builds the target or uses dirty changes. Optional `revision` must be a full 40-character lowercase hexadecimal commit ID. A mismatch skips resolution. A matched function is `local_candidate` without that ID or `revision_matched` with a matching ID. Verify deployed builds independently. An optional line-history `commit` is a lead, not proof of regression. Shallow history omits it.

Run the `casebook learn` example above to create a new snapshot from one manually confirmed, sanitized case. Confirm its exact ID and use a review time no later than now. To extend a snapshot use `--base FILE` and a new `--out FILE` on a filesystem supporting hard links. Existing files and duplicate IDs are rejected. Combined snapshots allow 128 cases and 64 KiB.

Pair `--casebook FILE` with `--environment lab`. Local retrieval matches environment, service, validity at the end of the final window and all required signals. `history` returns up to three references per service with observed errors. The example retrieves `KB-7101` for `orders`. Generic MQ hits cannot identify RabbitMQ. No automatic learning occurs. Review local reports for code locations, commits and aliases before sharing.
