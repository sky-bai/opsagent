# Install and upgrade · 安装与版本发布

## Download and verify · 下载与验证

Choose a [release](https://github.com/sky-bai/opsagent/releases) and an empty directory. For Linux use `linux`, for macOS use `darwin`. Select `amd64` for x86-64 or `arm64` for Apple Silicon and 64-bit ARM. The macOS archives are unsigned and have no Apple notarization. Follow local policy or build from the tagged source if required.

以下示例在 Linux x86-64 上运行。Apple 芯片的 Mac 将 `linux_amd64` 换成 `darwin_arm64`。务必逐步确认命令成功。校验值可以发现文件损坏。独立验证发布者身份还需要可信的外部凭据。

```sh
version=v0.17.0
base="https://github.com/sky-bai/opsagent/releases/download/$version"
file="opsagent_$version"_linux_amd64.tar.gz
curl -fLO "$base/SHA256SUMS" && curl -fLO "$base/$file" &&
  awk -v f="$file" '$2 == f' SHA256SUMS | shasum -a 256 -c - &&
  tar -xzf "$file" && ./opsagent -case slow
```

Expect `orders-api`, a P95 increase from 120 to 3,200 ms and a database lead to investigate. Samples are synthetic. The program works without a model key. The SDK can be pinned in an external Go module with `go get github.com/sky-bai/opsagent/pkg/sdk@v0.17.0`.

The native archives include [mixed CRI logs](examples/cri#english), [business outcomes](examples/outcomes#english) and the [offline incident walkthrough](examples/incident) and its fictional files. From the unpacked directory, try `./opsagent diagnose --file examples/nginx/timed.jsonl --service orders-api --route /orders/:id --app-log examples/incident/app.jsonl --host-file examples/incident/host.json --db-snapshot examples/incident/db.json`. Linux live CPU and memory sampling requires procfs. Offline replay works on macOS too.

## Container · 容器

The [image](Dockerfile) runs on Linux amd64 as UID/GID 65532. For a fixed image, use the full `ghcr.io/sky-bai/opsagent@sha256:…` reference from the release notes. If registry access is unavailable, use the Docker archive from the same release. With the variables above, run the first block on a machine with access to GitHub and transfer the verified file to the Docker host.

```sh
image_file="opsagent_$version"_docker_linux_amd64.tar.gz
curl -fLO "$base/$image_file" &&
  awk -v f="$image_file" '$2 == f' SHA256SUMS | shasum -a 256 -c -
```

```sh
docker load -i opsagent_v0.17.0_docker_linux_amd64.tar.gz
docker run --rm --pull=never --network=none --read-only --cap-drop=ALL \
  --security-opt=no-new-privileges=true ghcr.io/sky-bai/opsagent:v0.17.0 -case slow
```

镜像仅用于离线回放，无 Shell、系统 CA 证书包和默认可写数据目录。外部配置需单独只读挂载。`-serve` 仅监听容器内的回环地址，端口映射无法把它变成外部服务。镜像不包含模型或真实监控数据。Apple 芯片的 Mac 优先选原生程序包。

## Upgrade · 升级与回退

**v0.17.0 · 从 v0.16.0 升级 / Upgrade from v0.16.0**

先把原生包解压到新目录。保留原有通知状态和用量计数。以下示例使用虚构数据，不需要业务源码、密钥或网络连接。

```sh
d=examples/fleet/burst
./opsagent fleet --file "$d/window.json" --auto-review \
  --burst-config "$d/config.json" --burst-file "$d/replay.json" \
  --notify preview --format text
```

应出现两个受影响接口，`/orders` 的 105 个慢请求中，37 个匹配到同一位置的超时。详情见[短窗回放](docs/fleet-burst.md)及[业务环节计时](docs/fleet-stages.md)。实际配置需单独审核。升级二进制不会自动启用补查、部署仓库或修改业务。

Extract the new archive separately and retain delivery state. The example should show two affected paths and 37 of 105 slow `/orders` requests matching one timeout site. Review collector permissions, the new urgent delivery reservation and stage telemetry before opting into live probes.

**v0.16.0 · 从 v0.15.0 升级 / Upgrade from v0.15.0**

解压到新目录，先用内置虚构数据核对以下三项。前两项仅需原生程序，第三项还需要 Bash 和 Git。均不请求模型或发送群消息。

Unpack into a new directory and run the synthetic examples below. The third demo also needs Bash and Git. All three work offline without a model or robot credentials.

```sh
./opsagent fleet --file examples/fleet/notify.json --auto-review --notify preview --format text

d=examples/fleet-verify
./opsagent fleet verify --dir "$d/windows" --reviews "$d/reviews" \
  --checks "$d/checks.json" --memory "$d/memory.json" --environment lab \
  --max-steps 3 --format markdown

bash examples/fleet-changes/replay.sh ./opsagent markdown
```

1. [钉钉预览](docs/fleet-notify.md)只显示一条 `orders` 告警。[Preview](docs/fleet-notify.md#english) shows one alert for `orders`.
2. [预测复盘](docs/fleet-verify.md)发现下一窗仍有 22 行错误，否定了错误会消失的预测。[Verification](docs/fleet-verify.md#english) finds 22 error lines in the next window, contradicting the prediction that errors would disappear.
3. [代码关联](docs/fleet-changes.md)在临时虚构仓库中定位到 `Submit` 调用的 `Validate`。用数量 1 和 2 对照回放，根因仍待确认。[Change analysis](docs/fleet-changes.md#english) identifies a change in `Validate`, called by the unchanged `Submit`. Compare quantities 1 and 2 to test the candidate.

**v0.16.0 通知验收 / Notification smoke test**

```sh
./opsagent fleet --file examples/fleet/notice-batch-windows.json \
  --auto-review --incident-review rules --notify preview \
  --notice-evidence examples/fleet/notice-results.json \
  --notice-advice examples/fleet/notice-advice.json
```

检查 `notification` 中的新告警与静音均为 1。只显示 `worker` 的待核查告警和预设建议。样例使用虚构的复核选择，没有云端调用。Expect one opening, one suppression and a predefined suggestion for `worker`. The fixture simulates an approved choice and makes no external calls.

**兼容性 / Compatibility**

通知默认关闭。启用前核对接收群和服务别名，使用加签机器人。为每个群的稳定输入流单独保存 `--notify-state`，与模型复核的 `--review-state` 分开。持续运行需外部调度器。告警和恢复共用每 30 分钟一次、北京时间每日六次的投递上限。

Notifications remain off by default. Confirm group access and service aliases before using a signed robot. Give each group's scheduled input stream its own persistent `--notify-state`, separate from `--review-state`. Alerts and recoveries share one attempt per 30 minutes and six per UTC+8 day.

[自适应复核](docs/fleet-adaptive.md)兼容旧账本。启用 `--adaptive` 后的预占会写入 `evidence_digest`，v0.13.0 会拒绝该字段。若需切换回旧程序，先用本版关闭该选项，待下次成功预占恢复旧字段后再切换。不要删除账本或让两个版本同时使用它。

[Adaptive review](docs/fleet-adaptive.md#english) reads existing ledgers. After an adaptive reservation, v0.13.0 rejects the added `evidence_digest` field. Before reverting, omit `--adaptive` on this version and wait for the next successful fixed reservation to restore the original fields. Keep the ledger and run only one version against it at a time.

**v0.13.0 · 业务异常核查 / Business investigation**　从原生压缩包解压目录运行，无需模型密钥。Run offline from the unpacked native archive.

```sh
./opsagent fleet --file examples/fleet/windows.json \
  --signals examples/fleet/signals.json --auto-review --format markdown
```

示例中，`payments` 的两个独立操作共重试 6 次，`shipping` 有一次任务未启动、一次启动后失败。程序建议检查重试是否放大了故障，根因仍待确认。

The example shows six retries across two payment operations, one missed shipping job and one failed run. Check whether retries amplified the failure. The root cause remains unconfirmed.

`--auto-review` 默认离线。自动付费复核须显式设置 `--review ollama-cloud`、`--review-state` 并提供密钥。`fleet daily` 从本地窗口导出目录生成日报，需要定时运行时请配置外部调度器。

`--auto-review` stays offline by default. Paid automatic review requires `--review ollama-cloud`, `--review-state` and a key. Run `fleet daily` on local window exports, using an external scheduler for recurring reports.

[按异常触发复核 / Review gates and limits](docs/fleet-hypotheses.md) · [日报命令与调度示例 / Daily reports and scheduling](docs/fleet-daily.md)

**v0.12.0 · 故障报告 / Local bug reports**　从原生包解压目录运行。无需模型密钥。Run offline from the unpacked native archive.

```sh
./opsagent fleet --file examples/fleet/windows.json --requests examples/fleet/requests.json \
  --traces examples/fleet/traces.json --follow-depth 3 --follow-file examples/fleet/follow.json \
  --events examples/fleet/events.json --evidence examples/fleet/evidence.json \
  --plan evidence-first --format markdown
```

虚构示例沿 orders、payments、catalog 三层核查。4 条输入包含 1 条重复记录，3 条独立事件归入 2 组。根因仍未确认。Expect three services, two groups, one duplicate and an unconfirmed root cause.

将 `--format markdown` 替换为 `--bug-report` 可保留 JSON 字段。`--sites` 需要额外提供已提交的 Go 仓库和带码表的请求文件。报告可包含内部别名和相对源码路径，对外分享前请复核。Use `--bug-report` for JSON with an embedded draft. Source lookup requires a local Git repository and a reviewed codebook. Redact local paths and aliases before sharing.

原生压缩包包含 [Fleet 离线演示](docs/fleet-rank.md)。解压后执行下列命令。The native archives include all inputs for this offline example.

```sh
./opsagent fleet --file examples/fleet/windows.json --requests examples/fleet/review.json \
  --traces examples/fleet/traces.json --inventory examples/fleet/inventory.json --repair --format text
```

**v0.11.0 · 多服务排查 / Fleet investigation**　先备份现有程序、配置和历史库。`fleet` 可以单独回放本地导出，不使用监控历史库。启用 `monitor --vl-investigate` 或 `--ai-investigate` 时使用新的私有 `--history`。前者需要应用事件和依赖字段的只读权限，后者从已采集的证据中选择核查方向。云端调用默认关闭，启用前请核对外发范围与预算。

Back up your binary, configuration and history. The standalone `fleet` command reads exports without opening a monitor database. Use a fresh private journal when enabling adaptive VictoriaLogs queries or model-led discovery checks. Authorize the additional read scope for the former and check payloads and budgets before enabling paid cloud calls. Keep the prior binary, flags and matching history together.

在[对应版本源码](https://github.com/sky-bai/opsagent/tree/v0.16.0)根目录运行离线示例。先读取虚构的末窗补证，最多核查三个方向，证据足够时提前停止。Run from the tagged source tree with Go 1.22+. Reuse one evidence export for up to three checks. The loop can stop early.

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --topology examples/fleet/topology.json --evidence examples/fleet/evidence.json \
  --requests examples/fleet/requests.json --repair \
  --plan evidence-first --rounds 3 --review off --format text
```

核对 `orders` 的失败样本和 `payments` 的成功对照。去掉 `--format text` 检查 JSON 的 `ranking` 和 `repairs`。Look for Redis evidence on the failed `orders` sample and a slow MySQL call only on the successful `payments` sample. Omit `--format text` to inspect the JSON. The sample leaves `root_cause` at `unknown`.

[业务码核对 / Business codes](docs/fleet-business.md) · [跨服务追踪 / Cross-service tracing](docs/fleet-trace.md) · [日志缺口 / Coverage gaps](docs/fleet-gaps.md) · [核查排序 / Ranking](docs/fleet-rank.md)

**v0.10.0 · 本地故障知识库**　升级前备份配置和历史库。维持 v0.9.0 原有接口初诊参数、不开启案例库时，可以沿用同范围历史。首次启用或停用案例库、更换环境时，使用独立的 `--history` 文件。案例文件只在启动时读取，调整修订或撤销案例后重启。模型引用默认关闭，需在已启用的云端复核上另加 `--ai-case-references`。请先确认允许外发固定信号与临时引用。

Back up your configuration and history. Unchanged v0.9.0 discovery settings can reuse their matching history. Use a separate journal when enabling or disabling retrieval or switching environments. Restart to load a revised casebook. Sharing fixed historical signals and temporary handles with an enabled model requires explicit opt-in. [Offline walkthrough · 离线示例](examples/casebook/README.md)

在解压目录运行以下命令。From an extracted native archive, check the two fictional cases and run the [offline evaluation](docs/casebook-acceptance.md#english) with Python 3.9+.

```sh
./opsagent casebook check --file examples/casebook/orders.json
./opsagent casebook search --file examples/casebook/orders.json \
  --env lab --service orders-api --as-of 2026-01-01T00:00:00Z --signals latency,http
python3 scripts/check-casebook.py ./opsagent
```


[用两个发布包验证升级与回退 · Offline upgrade check](docs/resources/monitor-upgrade.md)

**v0.9.0 · 接口诊断**　停写后备份原程序、配置与历史库。沿用原发现参数可以继续使用普通历史库。启用 `--discovery-rca`、改变关联字段或开启依赖采集时，请更换历史库。模型默认关闭。启用云端复核后，部分无效回答可能在进程预算内多请求一次。回退时恢复旧程序、原参数与配套旧库。请勿用旧版打开诊断库。

Stop writers and back up the program, configuration and history. Keep ordinary discovery settings unchanged to reuse existing history. Use a fresh file for sampling, trace correlation or dependency tracking. Optional cloud review can spend one additional budget slot on a rejected answer. Roll back with the original flags, binary and matching database. [Upgrade drill](docs/rca-acceptance.md#english)

在解压后的原生包中离线验证，无需密钥。Run this offline from an extracted native archive.

```sh
python3 scripts/check-discovery.py ./opsagent --rca
```

**v0.8.0 · 接口发现** 停止监控并备份程序和历史库。启用[自动发现](docs/discovery.md)、切换数据源、改变策略或做固定窗口回放时，请使用独立的新历史库。初次学习期间仍可触发绝对阈值告警。回退时恢复旧程序和配套备份。解压原生包后可用 Python 3 运行 `python3 scripts/check-discovery.py ./opsagent`，无需接入真实日志。

Stop monitoring and back up the binary and its history together. Start with a new private history file for [discovery](docs/discovery.md#english), a different source or policy, or a fixed replay. Absolute thresholds work while the baseline is learning. Restore both backups together on rollback. To try discovery offline, run `python3 scripts/check-discovery.py ./opsagent` from the extracted native archive.

**v0.7.0 · 多接口与趋势** 停止监控后，备份原程序和历史库。单接口沿用原配置时可继续读取旧库。趋势只可利用仍保留的分钟统计，过去未记录的其他接口请求无法补算。改用多接口、更换别名或方法路径、调整 `--cri-min-requests` 时另建历史库。仅调整接口顺序可沿用原库。原有服务、日志路径、窗口、延迟阈值、归档规则、消息模式和映射内容仍须与历史库匹配。旧程序可能无法读取新版写入的计数，回退时应同时恢复备份，并核对备份以后可能重复读取的范围。

Stop the monitor and back up both the executable and its history before upgrading. An unchanged single-route setup can reuse its database. Use a fresh history when switching modes, changing route identity or changing the sample minimum. Reordering routes is safe. Restore the matching backup on rollback and reconcile any replayed records. [Examples · 演练](docs/cri-follow.md)

**v0.6.0 · CRI** [增量窗口监控](docs/cri-follow.md)将读取位置与分钟统计一并保存在独立的 `--history` 文件中。固定文件监控和不带归档的 `tail` 仍支持原用法。开启 `--archive-prefix` 时，请给 `tail` 指定新的 `--checkpoint`，保留旧文件以便回退。Go 客户端请使用具名字段初始化 `CRIOptions` 和 `CRIResult`。

Use a dedicated history for `monitor --cri-follow` and a new checkpoint when enabling `tail --archive-prefix`. Keep previous files with the old binary. An in-place truncation can permanently remove unread bytes. If a gap is reported, preserve archives and reconcile them before starting a new observation history. The Go structs `CRIOptions` and `CRIResult` gained fields, so use keyed literals in clients.

**v0.5.0 · Nginx** 升级时先停止旧监控，保留旧程序、配置与历史库。请为新版 `monitor --nginx-file` 指定新的 `--history` 文件。新库不继承告警和冷却计时。旧记录可用 `./opsagent dashboard --history old.db` 只读查看。需要回退时把旧程序、原配置和原历史库配套使用。

Stop the old Nginx monitor and keep its binary, configuration and history together. v0.5.0 requires a fresh history file because earlier files lack the route and window identity. The new journal starts without previous alerts or cooldowns. Use `dashboard --history old.db` to browse the earlier events. See the [monitor guide](docs/monitor.md#english).

0.x interfaces may change. Keep the previous binary or digest and the matching configuration. Read the [changelog](CHANGELOG.md), unpack into a fresh directory and compare `-case slow -json` and `eval -check` before switching. Run your SDK tests against the pinned module. Roll back the binary and configuration together. Test persistence changes on a separate copy. There is no cross-version migration guarantee for task history.

## Maintainers · 维护流程

1. 在变更记录增加 `## vX.Y.Z`，说明兼容性与限制。核对许可、依赖、嵌入清单和敏感数据。通过 PR 检查，再等待 main 同一提交的 [CI](.github/workflows/ci.yml) 和[质量与安全检查](docs/quality.md)都通过。两项均为发布前置条件。
2. [CI](.github/workflows/ci.yml) 用临时版本 `v0.0.0` 调用 [build-dist.sh](scripts/build-dist.sh)，无发布权限。标准 Linux amd64 执行机需要官方 Go 工具链、Docker、GNU tar 和 jq。四个平台均编译和校验，自动执行覆盖 Linux amd64。原生程序包附带示例配置和许可文件。
3. 确认 main 的提交号和未使用的版本号。向源仓库推送指向该提交的新 `vX.Y.Z` 标签会触发[发布工作流](.github/workflows/release.yml)。仅从可信提交创建标签。发布作业重新构建，测试归档、导入、回放及 SIGTERM，推送版本镜像，按摘要拉回比对，然后创建带校验清单的 GitHub Release。
4. 首次发布单独检查 [GHCR 包可见性](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility)，用匿名客户端复核镜像和下载链接。若部分发布失败，先核对已有摘要和发布状态。保留已公开产物，修正内容使用新版本号，避免移动标签或覆盖用户已下载的版本。
