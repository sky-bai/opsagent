# 自动监控与事件历史 · Incident monitor

[English](#english) · [短采样](../examples/sources) · [云监控](../pkg/aliyuncms) · [群通知](../pkg/notify)

## 先看一个完整周期

在源码根目录执行第一行。使用 v0.4.0 原生包时，解压后从第二行开始。以下演练只读内置虚构数据，不需要密钥。

```sh
go build -o ./opsagent ./cmd/opsagent
./opsagent monitor --demo --every 5s --dashboard 8787 --history demo.db
```

打开 [本机控制台](http://127.0.0.1:8787/)。当前页每 5 秒刷新一次，切到后台或焦点停留在历史列表时暂停自动刷新。选中事件可查看证据和验证建议。所有时间均为 UTC。按 Ctrl+C 停止。之后运行 `./opsagent dashboard --history demo.db --port 8787` 只读浏览已保存的历史。不要把该端口转发到公网。

| 轮次 | 输入 | 结果 |
| --- | --- | --- |
| 1 | API P95 升至 3200 ms，7 个事务等锁，Redis 命中率 67% | `alert`，保存告警与验证建议 |
| 2 | 同样的异常信号 | `changed=false`，不重复入库或外发 |
| 3 | API 与缓存恢复，MySQL 未能采集 | `incomplete`，保留证据缺口 |
| 4 | 三个来源均已取得且无异常 | `recovered`，保存恢复记录 |

重复演练会从第一轮重新开始。只想检查输出时执行 `./opsagent monitor --demo --once`。`--demo` 禁止云端分析、群通知和真实数据源。终端每轮打印一行 JSON，注意保护输出重定向文件。

![虚构订单服务的告警、规则建议与证据](assets/monitor.png)

## 切换到授权测试环境

使用可信主机上的原生程序，在私有目录中运行，给每个服务和环境使用独立的进程及历史库。按需选取下列输入。`--live` 允许采集。模型和群通知各自需要额外的显式开关。

```sh
./opsagent monitor --live --service orders-api --sources mysql,redis \
  --every 1m --dashboard 8787 --history orders-test.db
```

| 来源 | 参数和边界 | 触发示例 |
| --- | --- | --- |
| MySQL | `--sources mysql`，实例级 InnoDB 只读汇总，PROCESS 是敏感全局权限 | 最老事务 ≥ 60s，或最长等锁 ≥ 1s |
| Redis | `--sources redis`，两次 INFO 相隔 1s，无访问或计数回退视为缺失。maxmemory 为 0 时需 `--memory-limit-bytes` | 内存预算使用率 ≥ 90%，或命中率 < 80% |
| RabbitMQ | `--sources rabbitmq`，同一队列两次 GET 相隔 10s，仅适用于手动确认 | 积压增长，或发布速率高于确认速率 |
| 阿里云 | `--sources aliyun`，一个 ECS 实例最近的 60 秒 CPU 平均值，5 分钟内有效 | 取整后 ≥ 90% |
| Nginx | `--nginx-file access.jsonl`，可加 `--route '/orders/:id'` | P95 ≥ 500ms 且至少翻倍，或 5xx 占比 ≥ 1% |
| 应用事件 | `--app-log app.jsonl`，读取当前窗口匹配服务的分类事件 | 连接等待超时、上游或消费错误 |

源码版可用 `--cri-file PATH` 检查最近一窗[单服务容器日志](../examples/cri)，支持 `--method`、`--route`、`--outcome-map` 和 `--api-p95-ms`。每轮读取固定导出，不能与其他日志来源同用。缺少可判定结果时保留缺失标记。改变过滤条件或窗口后请另用历史库。只想消费追加的完整行时用 `tail`，它不会触发监控状态变更、通知或模型分析。

源码版还可加 [`--outcome-log` 和 `--outcome-map`](../examples/outcomes) 检查业务失败。映射在启动时加载，监控只保留汇总计数。若启用云端分析，计数和候选说明也可发往模型。另见[运行开销](resources.md)。

前三种来源沿用[短采样的环境变量与权限](../examples/sources)。默认 TLS，`--plain-loopback` 仅供隔离测试中的字面回环 IP，不能关闭云服务证书校验。阿里云需[指定地域、实例和 RAM 凭据](../pkg/aliyuncms)，请求会消耗 API 配额。凭据请由密钥管理工具注入，勿写入终端参数或 Git。

```sh
./opsagent monitor --live --service orders-api --nginx-file access.jsonl \
  --app-log app.jsonl --window 5m --sources mysql,redis,aliyun --once
```

日志为[固定导出](../examples/incident)，单文件最多 8 MiB。请在可信目录生成新文件并原子替换，程序每轮重新打开。以本轮开始前最近的整分钟为不含的结束点。`--window` 是每窗时长，默认 5 分钟，范围 1 分钟至 24 小时。Nginx 需连续两窗均有匹配请求且基线 P95 大于零。应用日志需当前窗至少一个匹配事件。没有数据不能证明服务健康。云端指标取云端时间，两次读数保留实际间隔。各来源的时间覆盖不同，不能据此证明某个请求的根因。

源码版使用 `--nginx-file` 时可加 `--api-p95-ms 1500`。只有当前窗达到目标和连续两窗达到目标是两种不同信号。信号不变时，数值波动不会单独触发新告警。所有数据源完整且无异常后才报告恢复。更改、启用或关闭阈值时请换用独立的 `--history` 文件，以免把策略变化当成恢复。[离线验证](guide.md#持续偏慢的接口源码版)

## 模型与通知如何工作

在前面的真实监控命令末尾按需追加下列参数。首次接入时建议先运行 `--once` 检查采集权限，随后使用新的历史库启用外发。

- 源码版用 `--ai --ai-provider deepseek --ai-budget 3 --ai-max-output-tokens 256` 指定提供方和预算。可选 `deepseek`、`openai` 或 `ollama-cloud`。显式选择 `ollama-cloud` 时使用 1214 版，默认开启 `max` 思考。仅传 `--ai` 沿用原模型和关闭思考的配置。进程重启后重新计数。正常、纯缺失、恢复和重复轮次不请求模型。详见[三组虚构告警、提供方和用量说明](monitor-ai.md)。
- 发送固定来源名、指标数值、时间跨度与距今时长、缺失来源和规则生成的候选。服务标签、实例标识、队列名、密钥、日志原文和本地路径均不进入提示词。聚合数据也可能敏感。模型仅排序候选，输出须引用有效证据。超时、非法引用或额度耗尽时保留规则建议。系统不会执行模型生成的命令。
- `--notify feishu`、`--notify dingtalk` 或 `--notify wecom` 选择一个[群机器人](../pkg/notify)。需配置 `OPSAGENT_NOTIFY_WEBHOOK`，支持的加签方式另用 `OPSAGENT_NOTIFY_SECRET`。通知会包含服务标签、时间、异常信号、缺失来源和验证建议。请先取得接收方授权。
- 每轮并发读取选定来源，完成后再等待 `--every`（默认 1m，5s–24h）。检测到异常且部分采集失败时仍输出 `alert` 和 `missing`。当所有来源均可用并且信号清零后才记录恢复。缺失原因排查可单独运行 `sample --live`，或检查授权、日志覆盖和云端指标时间。
- 相同信号和缺失集合持续出现时只更新最近检查。新变化受 `--cooldown`（默认 10m，1m–24h）限制，冷却结束仍有异常时处理待发状态。已成功发出告警的渠道可立即收到恢复。发送失败记为 `failed`，不自动重发。外部调用和本地历史写入之间没有原子事务，进程崩溃后可能重复或漏发，请勿作为唯一告警渠道。
- `--once` 采集缺失或通知失败时先输出 JSON 后非零退出。云端分析失败仍有规则结果，查看 `ai_status`。持续模式按轮次继续。Ctrl+C 或 SIGTERM 停止，历史写入失败会停止运行。

## 保存与访问

默认仅在内存保留最近 100 条变更。`--history` 使用独立的本地 bbolt 文件（0600），每个文件限同一服务标签和同一来源集合。不要与 `-serve -db` 任务库共用，切换实例、环境、路由或通知目标时请换文件。只持久化状态变化和冷却信息，正常心跳不写盘。旧记录从索引删除不等于安全擦除。请限制本地文件、备份及输出日志的访问权限。

控制台默认关闭，启用时只监听 `127.0.0.1`，只提供静态资源和只读的 `GET /api/incidents`。未提供多用户登录，能访问回环端口的本机进程可读到聚合指标。只在可信、单用户环境运行。

## English

Run the [four-round local demo](#先看一个完整周期) from a native archive or a source checkout. Open [the local dashboard](http://127.0.0.1:8787/). The demo creates one alert, suppresses a duplicate, records a missing source and then recovers. It never sends data. After stopping the monitor, use `./opsagent dashboard --history demo.db` to browse the latest 100 recorded transitions. The UI is in Chinese, with UTC times and a read-only JSON endpoint at `/api/incidents`.

For authorized tests, select `monitor --live --service orders-api --sources mysql,redis,rabbitmq,aliyun` or a subset. See the [reader settings](../examples/sources#english) and [ECS settings](../pkg/aliyuncms). Optionally supply `--nginx-file` and `--app-log` as fixed exports, replaced atomically. Windows end at the last whole minute. Each source retains its observation time. A missing source cannot clear an alert. Timing alone cannot establish causation.

In a source build, add `--api-p95-ms 1500` with `--nginx-file` to distinguish one high window from two. A timing change alone does not repeat the same signal. Use a new history file when enabling, disabling or changing the threshold. [Replay locally](guide.en.md#sustained-api-latency-source-checkout).

Use `--cri-file PATH` in a source build for [single-service CRI exports](../examples/cri#english). Each round checks a recent fixed window with optional `--route`, `--method`, `--outcome-map` and `--api-p95-ms`. Use one log source and separate histories for different filters and windows. For appended lines use `tail`, which emits batch summaries without monitor transitions, notifications or AI.

A source build can also [monitor business results](../examples/outcomes#english) with `--outcome-log` and an optional `--outcome-map`. With cloud ranking enabled, aggregate counts and candidate descriptions may be transmitted. [Runtime footprint](resources.md).

The next round starts one minute after completion by default. Use `--once` for JSON output and a nonzero exit on missing inputs or failed delivery. Use a separate private history file for each environment and target. The loopback dashboard has no login. Keep the port and reports private.

Cloud ranking and notifications are disabled by default. Source builds support [DeepSeek, OpenAI and Ollama Cloud](monitor-ai.md#english) with `--ai --ai-provider NAME`. Legacy `--ai` selects Ollama Cloud. Only validated choices can prioritize checks. The default budget is three attempts per process. Restarting resets it. Cloud requests may cost money. With `--notify`, an authorized [chat robot](../pkg/notify) receives a service label, time, symptoms and verification guidance. Changed alerts share a ten-minute cooldown. Delivery failures are recorded without automatic retry. This tool cannot guarantee exactly-once delivery.
