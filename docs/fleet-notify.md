# 多服务钉钉告警与恢复 / DingTalk alerts and recovery

[English](#english) · [窗口格式](fleet.md) · [趋势判据](fleet-trends.md) · [虚构样例](../examples/fleet/notify.json)

`fleet` 默认关闭通知。仅配置机器人凭据不会发送消息。从 v0.15.0 开始提供。以下命令在源码根目录运行，在原生安装包中将 `go run ./cmd/opsagent` 换成 `./opsagent`。

## 离线查看群消息

```sh
go run ./cmd/opsagent fleet --file examples/fleet/notify.json --auto-review --notify preview --format text
```

预览使用本地窗口，不读机器人凭据、不写投递状态、不联系钉钉。保留默认的 `--review off`，省略外部采集器和 `--notify-state`。预览没有已发告警的历史，实际发送时可能会去重。

从最新源码构建后，可选参数 `--notice-evidence` 支持[逐服务核查零星取消](fleet-notice-evidence.md)。同窗多个服务可以共用一份汇总证据文件。只有完整证据才能跳过新告警，局部统计仅补充错误分类。群限流和恢复规则保持不变。

## 何时提醒

| 观察结果 | 群通知 |
| --- | --- |
| 末窗至少 20 行错误，或[趋势](fleet-trends.md)为 `spike`、`sustained` | 首次触发时提醒。同一窗口有多项变化时合并为一条 |
| 同一事件持续或重复处理同一窗口 | 不重复提醒 |
| 已告警后连续三个有效窗口无错误 | 发送恢复提醒。缺窗、零行、级别标注不全、日志量骤降都不能作为恢复证据 |

恢复需要同一服务连续三个相邻窗口各有至少 20 行、级别标注完整、错误为零，且日志量没有比前一窗下降 80% 或更多。中断后重新计数。

例如两行错误本身达不到提醒门槛。一个请求可能写多行日志，判断用户是否受影响还要核对独立请求的执行结果。恢复提醒仅表示日志信号恢复。

## 样例输出

```text
OpsAgent · 新告警 1 · 恢复 0
2026-01-01 00:10 UTC · 最近 5 分钟
告警 orders · 32 行错误 / 1200 行日志
orders 待验证 · 同一失败可能重复打印。核对按请求去重的失败数，排除独立失败同步增长。
请按请求核对业务结果，错误行数不代表失败请求数。
```

样例同时包含一个只有 2 行错误的服务。通知只列出达到门槛的服务。核查建议取自本地固定文案，不会转发模型原始回复。这里的 `--auto-review` 使用本地规则。

复现告警、去重、缺窗、恢复与加签测试时使用模拟发送器和虚构密钥。

```sh
go test -count=1 -run 'TestFleetNoti|TestMessages' ./internal/app ./pkg/notify
```

## 已有加签群机器人的配置

仅当接收群和数据范围已获授权时才启用真实投递。使用[已有钉钉群机器人](https://open-dingtalk.github.io/developerpedia/docs/learn/bot/webhook/overview/)，通过凭据管理工具向进程注入 `OPSAGENT_NOTIFY_WEBHOOK` 和 `OPSAGENT_NOTIFY_SECRET`，两者缺一不可。使用原始机器人地址，不带额外参数或预计算签名。校准机器时钟。群如有关键词限制，确保允许 `OpsAgent`。

- 消息仅展示稳定的服务别名、时间、统计与预设核查建议。别名不得含内部地址、个人信息或客户标识。不要把地址或密钥写入命令行、日志、聊天或仓库。
- 每个输入流、机器人和接收群使用独立的私有状态目录。保留同一状态文件，勿与 `--review-state` 共用。服务别名、来源或窗口长度改变时先检查未恢复事件，再切换状态文件。
- 下例会在达到门槛时发送真实消息。将路径替换为当前窗口导出与已有的私有目录。持续通知需要调度器每个新窗口调用一次。不能与外部采集器或 `--review preview` 混用。

```sh
./opsagent fleet --file /path/to/current-windows.json \
  --notify dingtalk --notify-state /path/to/private/dingtalk.json
```

同一群的所有服务应共用一个通知状态文件。新告警与恢复合计每 30 分钟最多尝试发送 1 条，北京时间每日最多 6 条。按发送时间计算，跨午夜仍遵守 30 分钟间隔。失败也占用额度。限流期间继续检查每个窗口，额度恢复后只合并发送当时仍符合条件的变化，短暂异常可能仅留在本地。不要在重启时删除状态文件。

同窗多服务变化合并为一条，长消息只展示部分服务和剩余数量。JSON 中的 `notification.status` 可为 `preview`（预览）、`quiet`（无需投递）、`replayed`（旧窗或重复）、`cooldown`（冷却）、`daily_limit`（日限额）、`sent`（接口受理）或 `failed`（失败）。投递前先登记窗口，失败时输出报告且退出码非零。同窗不重试，冷却结束且仍达到门槛时可再告警。超时时消息可能已经送达，请先核对群记录。仅已确认受理的告警进入恢复跟踪。移除两个通知参数即可关闭。

## English

Available in v0.15.0. Use the first command for a local preview. In the native archive replace `go run ./cmd/opsagent` with `./opsagent`. The synthetic orders service produces one alert, while two errors on another service do not trigger a message. No credentials, network or state file are used. Preview starts with no open incidents. The tests exercise signed requests, delivery failures and recovery offline.

In builds from the latest source, use [`--notice-evidence`](fleet-notice-evidence.md) for optional per-service checks. A single file can cover multiple services in the same window. Only complete evidence can suppress a new alert. Partial counts add context. Group limits and recovery rules still apply.

Delivery is opt-in. For an authorized existing DingTalk group, inject both `OPSAGENT_NOTIFY_WEBHOOK` and `OPSAGENT_NOTIFY_SECRET` through a credential manager. The last command can send a real message. Use stable non-sensitive aliases and separate private state per stream and destination. Never include credentials in arguments. Run once per new window. External collectors and cloud preview cannot be combined with notifications.

A spike, sustained elevated errors or at least 20 error lines opens an alert. Changes are batched into at most one message per window. Repeated windows are skipped. Recovery requires three consecutive fully labeled windows with at least 20 lines each, no errors and no volume drop of 80% or more. Missing data breaks the streak. This indicates a change in log signals only. A timeout can occur after delivery. Failed sends are not retried in the same window.

Share one persistent notification state file across all services in the group. Alerts and recoveries share a 30-minute minimum interval and six attempts per UTC+8 calendar day, including failures. Midnight does not bypass the interval. Recheck the latest window before sending. Transient changes during throttling may stay local.
