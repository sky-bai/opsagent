# 告警排序与调用预算 · Monitor ranking

[English](#english) · [监控说明](monitor.md) · [本地开销](resources.md)

默认状态为 `ai_status: disabled`。即使环境变量里有密钥，`monitor` 也要显式带 `--ai` 才会读取模型凭据。`--live` 只允许采集，`--demo` 禁止模型和通知。`tail` 只汇总增量日志，不发起模型请求。

## 先在本机试三组虚构告警

从源码根目录执行。脚本使用 zsh 和 Go。首次构建可能需要下载 Go 依赖。以下命令不请求模型。

```sh
./scripts/deepseek-monitor.zsh --offline
```

每组都有连接池等待超时、上游错误和消费失败。三类事件的计数依次为 (20, 1, 1)、(1, 20, 1)、(1, 1, 20)。先核对输出中的 `samples` 和 `findings`。三条线索同时存在时，可以观察模型是否随证据改变优先级。出现次数本身不能证明根因。

确认有使用权限、网络可用且接受费用后，**任选一条**。脚本在终端隐藏输入 DeepSeek 官方平台的密钥，直接回车取消。无需粘贴到聊天、命令行参数或配置文件。

```sh
./scripts/deepseek-monitor.zsh          # 最多 1 次，请求第一组
./scripts/deepseek-monitor.zsh --suite  # 最多 3 次，每组独立进程 1 次
```

`ai_status: selected` 表示返回值通过验证。对比每组 `ai`、`alternative` 和本地 `findings`。`fallback` 时检查 `ai_reason`。`auth` 表示鉴权或访问权限失败，请确认密钥来自所选平台。`balance`、`rate_limit`、`timeout` 分别表示余额、限流和超时。`invalid` 表示回答无法通过本地验证。退出码为零只说明监控完成，云端分析仍可能失败。

## 在授权环境选择一家提供方

| 参数（需同时启用 `--ai`） | 环境变量 | 固定模型 | 唯一目标 |
| --- | --- | --- | --- |
| `--ai-provider deepseek` | `DEEPSEEK_API_KEY` | `deepseek-flash` | `https://api.deepseek.com/chat/completions` |
| `--ai-provider openai` | `OPENAI_API_KEY` | `gpt-5.4-mini` | `https://api.openai.com/v1/responses` |
| `--ai-provider ollama-cloud` | `OLLAMA_API_KEY` | `deepseek-v4.1-flash` | `https://ollama.com/api/chat` |

保留原先仅传 `--ai` 的行为，选择 Ollama Cloud。建议在启动参数中写明提供方。各平台凭据独立。缺少对应密钥时启动失败，不尝试其他平台。请用密钥管理工具注入所选环境变量。启用前确认服务商支持部署地区并获得数据外发授权。参阅 [OpenAI 支持地区](https://help.openai.com/en/articles/7947663-chatgpt-and-openai-api-supported-countries-and-territories)、[结构化输出](https://developers.openai.com/api/docs/guides/structured-outputs)、[DeepSeek JSON 输出](https://api-docs.deepseek.com/zh-cn/guides/json_mode)。

下例要求 `events.jsonl` 是已授权、包含最近完整分钟数据的固定应用日志导出。持续运行时定期原子替换导出。首次联调建议用 `--once`。

```sh
./opsagent monitor --live --service orders-api --app-log events.jsonl \
  --ai --ai-provider deepseek --ai-budget 3 --ai-max-output-tokens 256 --once
```

只发送[白名单](../internal/app/monitor_evidence.go)中的固定来源、数值、相对时间、缺失来源和候选说明。服务名、请求 ID、实例、队列、原始日志、精确时间和文件路径不进入模型输入。聚合指标也可能敏感。OpenAI 请求使用 `store: false`，数据留存仍取决于服务商政策。每次只请求一个固定 HTTPS 地址，不跟随重定向，超时 15 秒，响应上限 64 KiB。不自动重试或切换提供方。

模型只返回主候选、支持证据、反证、历史引用和备选的标识。监控没有提供反证和历史记录时，这两项必须是空字符串。Go 检查字段、候选、引用和互斥关系，再从本地查回建议。未通过时保留规则结果。模型无法发送通知、修改服务器或执行命令。

## 预算和用量怎么读

- `--ai-budget` 默认 3，允许 1–100。每个 `monitor` 进程独立计数，退出即结束。重启会获得新预算，即使用了 `--history`。定时反复启动 `--once` 也会重置预算。多实例及其他命令不共享这份额度。
- `--ai-max-output-tokens` 默认 256，允许 64–1024。它限制单次请求的生成量。输入 Token、模型单价和供应商计费规则各不相同。**本地预算不保证账单金额上限**。如需金额限制，请另行设置平台侧费用控制和提醒。
- 仅变化后的异常、冷却期结束且仍待处理的异常才有机会请求。重复信号、健康、纯缺失和恢复不请求。发送前原子占用一次名额，重复事件 ID 被拒绝。发起后超时、失败、取消仍计一次。发起前已取消不扣次。进程崩溃时，外部请求与本地历史写入无法保证同时完成。
- `ai_budget.attempts` 为本进程已预留次数，`remaining` 为剩余次数。`attempts = known_requests + unknown_requests + in_flight`。耗尽后输出 `ai_status: budget` 和原有规则。跳过的轮次仍可看到本进程累计值。
- `usage` 仅在本次有可信用量时出现。`ai_budget` 中的 `prompt_tokens`、`completion_tokens` 和 `total_tokens` 只累计已知用量。失败或回答无效时仍可能有用量。字段缺失或数字不一致计入 `unknown_requests`，不能据此推断该次免费。历史记录保留当时快照，不包含密钥或模型原文。

## English

Monitoring is offline by default. `--live` allows collection only. Add `--ai --ai-provider deepseek`, `openai` or `ollama-cloud` after checking authorization, regional availability and cost. The table lists the only allowed endpoints and environment variables. Legacy `--ai` alone selects Ollama Cloud. Missing credentials fail startup. The monitor never follows redirects, retries automatically or switches providers.

The synthetic zsh script above uses three sets of counts for connection pool timeouts, upstream errors and consumer failures. `--offline` runs all three without a model. The default prompts silently for a DeepSeek API key and makes at most one potentially billable request. `--suite` makes up to three, one per process. Press Enter to cancel. Check `ai_status` and `ai_reason` even on a zero exit code.

Only approved numeric aggregates, relative timing, missing source names and fixed candidates leave the process. The model ranks candidates. Go validates the references and uses local findings only. Unchanged alerts, healthy rounds, missing-only events and recoveries do not trigger ranking. Calls time out after 15 seconds. Invalid answers, errors and exhausted budgets leave rule findings available.

`--ai-budget` limits attempts per monitor process (default 3, range 1–100). Restarts, separate invocations and replicas each have independent limits. `--ai-max-output-tokens` caps generation per request (default 256, range 64–1024). An admitted attempt consumes a slot even if it fails. `usage` describes the current call when known. `ai_budget` sums verified counts and tracks unknown usage and outstanding calls separately. Unknown usage may still be billed. Local limits do not cap input costs or the provider invoice.
