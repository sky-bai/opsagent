# 用历史故障复盘辅助核查 · Reviewed incident casebook

[English](#english) · [虚构样例](orders.json) · [接口发现](../../docs/discovery.md) · [离线验收 / Evaluation](../../docs/casebook-acceptance.md)

从 v0.10.0 起可在原生安装包中运行。解压后在安装包根目录把下方的 `go run ./cmd/opsagent` 换为 `./opsagent`。

## 用一条反例理解命中条件

虚构订单接口出现延迟升高与 HTTP 5xx。案例 KB-0001 需要这两个信号，KB-0002 需要延迟升高与 MySQL 的直接证据。运行下面的命令看历史原因与核实依据。将信号改为 `latency` 时，两案都不应命中。

```sh
go run ./cmd/opsagent casebook check --file examples/casebook/orders.json
go run ./cmd/opsagent casebook search --file examples/casebook/orders.json \
  --env lab --service orders-api --as-of 2026-01-01T00:00:00Z --signals latency,http
```

预期校验 2 条。查询返回 `historical_cases[0].id = KB-0001`、修订 2 和下一步核查建议。历史原因只描述过去的故障，当前 `root_cause` 保持 `unknown`。两个窗口信号同时出现也不能证明它们发生在同一条请求上。

## 解释未命中与巡检（v0.10.0 之后的源码功能）

在仓库根目录离线运行以下示例。它们只读本地文件，不启动监控或请求模型。

```sh
go run ./cmd/opsagent casebook search --file examples/casebook/orders.json \
  --env lab --service orders-api --as-of 2026-01-01T00:00:00Z --signals latency --explain
go run ./cmd/opsagent casebook audit --file examples/casebook/orders.json \
  --env lab --service orders-api --as-of 2029-12-02T00:00:00Z --within-days 30
```

第一条只提供慢请求信号。`explanation.reason` 为 `missing_signals`。查看 `incomplete[].missing_signals`，KB-0001 还需 `http`，KB-0002 还需 `mysql`。应回到当前故障核实这些信号。其余结果包括 `no_scoped_cases`（此环境和服务下没有案例）、`no_active_cases`（范围内均已失效或尚未生效）、`matched`（至少一条命中）。`matched` 统计全部命中，`omitted` 表示超过前三条的数量。已失效的案例只计数。注意搜索仍会输出命中案例的历史正文，分享前请脱敏。

第二条会得到两条 `expiring_soon`。巡检窗口为未来 1 至 365 天，默认 30 天，每天 24 小时，含窗口结束时刻。有效期为 `[reviewed_at, valid_until)`，当前快照的撤销状态优先。`overlapping_coverage` 按完全相同的有效信号集合分组，忽略顺序。检查 `entries[].check` 判断检查方向是否不同，巡检不会合并或删除案例。巡检只列出指定范围的编号、修订、时效和固定检查信息，省略历史正文。

比较开启引用前后的实际请求与词元用量，见[复核成本对照](../../docs/review-quality.md#cost)。

## 用于监控

在 Linux 或 macOS 的仓库根目录运行。下方是用虚构 CRI 日志做一次离线演练的完整命令。`--live` 在此只读取临时生成的本地文件，未配置模型或通知。用最近一个完整五分钟窗口，当前时间需在样例有效期内。

```sh
work=$(mktemp -d)
python3 - "$work/requests.log" <<'PY'
from datetime import datetime, timezone, timedelta
import json, sys
now = datetime.now(timezone.utc)
at = now.replace(minute=now.minute // 5 * 5, second=0, microsecond=0) - timedelta(minutes=1)
with open(sys.argv[1], "w") as out:
    for i in range(20):
        print(at.isoformat(), "stdout F", json.dumps(dict(
            message="request.done", method="GET", path=f"/orders/{i}",
            duration=1800, status=503)), file=out)
PY
go run ./cmd/opsagent monitor --live --once --service orders-api \
  --cri-follow --cri-file "$work/requests.log" --archive-prefix rotated- \
  --cri-discover --cri-request-message request.done --api-p95-ms 1000 \
  --discovery-rca --history "$work/with-cases.db" \
  --casebook examples/casebook/orders.json --casebook-env lab
```

查阅 `discovery.routes[].rca.case_recall`。预期 `status=matched`，只有一条引用。没有满足条件的案例时返回 `no_match`。仅观察、样本不足或没有可用信号时返回 `insufficient`。未启用、没有初诊或报告超过原有 128 KiB 上限时省略该字段。原观察、告警与预算优先保留。相同参数也可附加到已授权的 VictoriaLogs 初诊命令。

- 使用 `--discovery-rca`，同时提供 `--casebook` 和 `--casebook-env`。首次启用、停用或切换环境时需要独立历史库。案例库和历史库分开保存。启动时校验并读取一次，配置有误会在监控开始前报错。更新或撤销后重启才生效。新查询按新内容处理，已保存的历史引用不会被改写。
- 只检索有样本的告警接口。请求数至少要达到 5 和该路由最低样本数中的较大值。信号来自本轮本地证据。仅有服务窗口指标、未关联的调用或与窗口冲突的依赖信号不能支持对应的依赖案例。
- 每个案例的必要信号须全部出现。先按信号数降序，再按审核时间从新到旧、编号升序取前三条。该排序体现具体程度与时效。没有向量相似度、模型生成或额外日志查询。
- 结果只带编号、修订、命中信号、程序内置的只读核查建议和可选的模型引用标记。本地通知完成后检索，再进行可选的模型复核，旧案正文不会被输入模型或写入监控历史。显式执行 `casebook search` 会输出历史叙述，请留意终端与重定向文件权限。

## 在面板区分历史和当前证据

在桌面面板的最新窗口或事件详情中展开「排查证据」。先看当前观察、样本和证据缺口，再看「历史参考」。例如 KB-0001 修订 2 命中 HTTP 错误与请求耗时，只能提示核对网关和应用的响应位置。只有模型确实选择了该引用且通过本地校验时，才会显示「AI 已引用」。当前根因仍待确认。

`discovery.casebook_status` 用 `disabled` 表示未开启，用 `enabled` 表示已开启，`omitted` 表示空间不足。极限空间下状态本身也可能省略。旧报告没有这个字段时，面板会读取已有的接口检索结果，没有结果则显示未记录。通知不包含历史详情。

在「事件历史」中输入完整案例编号（如 `KB-0001`），可查找当前已加载事件里的本地命中和 AI 引用。搜索忽略大小写和首尾空格，不会把 `KB-00010` 算作命中。选择接口状态后，同一接口必须同时满足编号和状态条件。列表提示显示匹配的接口，每个事件只显示一次。搜索不会查询案例正文或临时引用。

## 可选的模型引用

仅配置 `--ai` 与本地案例库时，模型请求保持原样。只有同时提供 `--ai-case-references --ai --discovery-rca --casebook <file> --casebook-env <env>`，才会在原有白名单之外发送历史命中的固定信号和本次随机引用。开启前确认获准外发并了解[费用和限制](../../docs/monitor-ai.md)。无命中会跳过该接口，不消耗请求预算。该开关不允许对固定回放发起模型请求。

引用只属于核查步骤对应的候选。模型可以不引用，但仍须提供当前证据。首次校验失败时，最多在原预算内纠正一次，复用本次临时编号。下一次决策会换一组编号。只有通过校验的引用会在本地加上 `cited: true`，临时编号不写入历史。

以下测试在仓库根目录运行，用虚构数据和模拟响应验证引用归属、跨窗口重放、超时、预算与桌面显示，无需模型密钥。

```sh
go test -count=1 -run '^TestCasebook' ./internal/app
node --test internal/dashboard/stream.test.js
```

## 案例库约定

只加载可信的脱敏本地普通文件。`schema` 为 1，`cases` 可空，最多 128 条，整个文件最多 64 KiB。每个编号保留一份当前修订。拒绝重复编号、重复或未知字段和空值。不要用真实工单号作编号。

| 字段 | 含义 |
| --- | --- |
| `id`、`revision` | `KB-` 后接 4 至 10 位数字，修订为 1 至 999999 的整数。修改内容时由维护者递增修订并保留原文件版本。 |
| `environment`、`service` | 大小写精确匹配的非敏感标签。调用方声明环境，标签过滤不能替代操作系统权限。 |
| `status`、`reviewed_at`、`valid_until` | 仅 `confirmed` 可命中。审核时间 ≤ 窗口结束时间 < 到期时间，使用 RFC3339。`revoked` 始终排除。人工审核真实性由维护者负责。 |
| `past_cause`、`verified_by` | 非空历史原因及核实依据，各最多 1024 字节。不自动采纳模型回答或告警。 |
| `signals`、`check` | 必要信号非空且不重复。下一步检查从下表选择一种，对应信号必须在本案例中。 |

| 当前信号 | 检查代码 | 核查内容 |
| --- | --- | --- |
| `latency` | `compare_stages` | 相对或绝对 P95 告警，比较分段耗时 |
| `http` | `compare_status` | HTTP 5xx 告警，核对网关和应用响应 |
| `business` | `check_outcomes` | 业务失败告警，核实成功码与失败分类 |
| `application` | `check_errors` | 请求内关联错误与处理结果 |
| `mysql` | `check_db_wait` | 请求内慢调用或等待，核对重叠区间 |
| `redis` | `check_cache` | Redis 慢调用或等待，核对回源 |
| `rabbitmq` | `check_queue` | 消息发布确认与请求时间 |

## English

In an extracted v0.10.0 native archive, replace `go run ./cmd/opsagent` with `./opsagent` in the examples above. Run the first block from the repository root to check two fictional reviews and find KB-0001. Change the signals to `latency` alone and expect an empty list. The second block generates a local CRI file on Linux or macOS and runs a single discovery window without external services.

Use a trusted, sanitized JSON file with `schema: 1`, up to 128 cases and a total size of 64 KiB. Keep one revision per ID. Only confirmed cases with matching service and environment, all required signals, and `reviewed_at <= window end < valid_until` qualify. Revoked cases never qualify. Rank by required signal count, review recency and ascending ID. Only the top three are returned. This is deterministic retrieval. No embedding or generation provider is required.

Pass both flags with `--discovery-rca`. Use separate history when enabling, disabling or changing the casebook environment. Restart after replacing the file. Old journal entries retain their original citations. Scope labels are operator input, not authorization. Only the local search command displays past narrative. Monitor reports contain scoped IDs, revision numbers, matching signals and fixed read-only checks. A historical match does not establish causation or change alerts or notifications. Expand the evidence panel on the latest window or an event to see separate historical references. Disabled retrieval, insufficient evidence, no match, size omissions and legacy reports without results have distinct messages.

In event history, enter a full case ID such as `KB-0001` to find local matches and AI citations in the loaded events. Case and surrounding spaces are ignored. `KB-00010` is a different ID. With a route status filter, the same route must match both conditions. Each event appears once with a matching route in its hint. Search excludes past narratives and temporary handles.

Model inputs stay unchanged unless you also set `--ai-case-references` with `--ai`, `--discovery-rca` and both casebook flags. Get approval before sending matched signal names and per-decision handles. No match skips that route. Each handle belongs to one candidate and expires after the decision, including at most one budgeted correction. The model can omit the handle but must cite current evidence. Only validated references get `cited: true` locally. Stable IDs, narrative and checks stay local. Run the Go and Node commands above with synthetic data and mock responses. No API key is required.

### Inspect a casebook offline (source builds after v0.10.0)

Run the two commands in the inspection section above. `search --explain` adds scoped state counts, missing signals for active cases and the count excluded by the three-hit limit. In this example latency alone lacks HTTP evidence for KB-0001 and MySQL evidence for KB-0002. Search still prints the narratives of hits. `audit --within-days 30` lists both cases expiring by the inclusive horizon (1–365 days of 24 hours, default 30). Active time is `[reviewed_at, valid_until)` and snapshot revocations take precedence. Identical active signal sets are grouped for manual inspection, even across check directions. Audit never prints narratives or changes the book. See [review cost comparison](../../docs/review-quality.md#cost).
