# HTTP 200 也可能包含业务失败

[English](#english) · [运行开销](../../docs/resources.md) · [回到 OpsAgent](../../README.md)

仓库里有两份虚构的业务结果导出。订单和标签服务都返回代码 `42`，在各自的字典里分别表示失败和成功。在源码根目录构建 `go build -o opsagent ./cmd/opsagent`，或使用包含本目录的原生包。v0.4.0 不包含本功能。

```sh
./opsagent diagnose --source outcomes --service orders-api \
  --file examples/outcomes/orders.jsonl --outcome-map examples/outcomes/orders-map.json --json
./opsagent diagnose --source outcomes --service labels \
  --file examples/outcomes/labels.jsonl --outcome-map examples/outcomes/labels-map.json
```

| 服务 | 成功 | 失败 | 取消 | 未知 | HTTP 200 中的业务失败 | HTTP 5xx | 业务失败率 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| orders-api | 2 | 2 | 1 | 1 | 1 | 1 | 2 / 4 = 50% |
| labels | 1 | 0 | 1 | 0 | 0 | 0 | 0 / 1 = 0% |

`failure_rate = failure / (success + failure)`。分母为 `decidable`，为零时输出 `null`。HTTP 状态独立统计，同一个请求可以同时出现在业务失败和 5xx 中，不能把它们相加。每行计一次，调用方需确保一行对应一次完成的请求，避免重复采样。取消没有说明后台任务最终是否完成。

## 输入约定

- `--file` 读取单服务 JSON Lines，最多 8 MiB，单行小于 16 KiB。每行都要有带时区的 RFC3339 `time`、与参数一致的 `service`、100～599 的整数 `status`。请在导出时删除原始正文、令牌、账号和请求标识。额外字段不会参与分类或输出。
- 可选字段二选一。`outcome` 直接指定 `success`、`failure`、`cancelled` 或 `unknown`。`result_code` 为短字符串或十进制 JSON 整数。没有分类字段、没有配置映射或代码未命中均记为未知。未知的 `outcome`、重复键、双重分类、跨服务或错误类型会使整份导出失败，窗外记录也会校验。
- `--outcome-map` 接受最多 64 KiB 的 JSON 对象，只含 `service` 和非空 `codes`，见[订单映射](orders-map.json)。键长 1～64 个 ASCII 字符，以字母或数字开头，可含点、下划线、短横线，也允许负整数字符串。整数 `42` 和字符串 `"42"` 匹配同一个键，`"042"` 单独匹配。无表达式、脚本或通配符。服务名不匹配时检查输入与映射，不能把两个服务的结果码字典混用。
- `--duration` 默认 30 分钟，`--end` 为不含的结束时刻，省略时取最新记录所在秒的下一秒。空文件或所选窗口无记录时返回错误。非空但没有可判定记录时仍给出分类统计。

## 联合回放和监控

```sh
./opsagent diagnose --service orders-api --file examples/nginx/timed.jsonl \
  --end 2026-01-08T10:00:00+08:00 --duration 30m \
  --outcome-log examples/outcomes/orders.jsonl --outcome-map examples/outcomes/orders-map.json
```

Nginx 确定当前窗口。`--route` 和 `--method` 仅过滤 Nginx，业务结果始终按服务汇总，两个来源的覆盖范围可能不同。先核对时间、样本和预期拒绝，再调查同一请求。缺少有效的 Nginx 基线时仍可查看业务汇总。

`monitor --live --service orders-api --outcome-log … --outcome-map …` 需要当前窗口内的固定导出，以上历史样例会过期。监控在启动时读取映射，逐轮重新打开日志。使用原子替换更新日志。变更映射需重启并新建历史库，即使仅修改了文件空白。无需数据库、模型或通知凭据。

- 显式接入业务结果后，至少一条业务失败会形成核查信号。业务结果导出中的 5xx 比例达到 1% 时单独提示。业务失败可能是预期拒绝，信号不代表系统故障。
- 仅有取消和未知时，业务结果不足以确认恢复。无其他异常时状态为 `incomplete`，`--once` 返回非零。可判定样本恢复且各来源均无异常后才报告 `recovered`。启用外部通知时采集不完整也可能通知。

## English

Run the first two commands from the repository root after building the CLI. Compare the same result code in two service-specific maps. The six order rows include two successes, two failures (one HTTP 200), one cancellation and one unknown. One of the failures also has HTTP 503. Failure rate is 2/4. Only successes and failures count toward the denominator. Zero decidable rows yield JSON `null`.

Each JSONL record requires RFC3339 `time`, the same `service` and integer HTTP `status`. Supply either an explicit `outcome` or a `result_code` to look up in a local `--outcome-map`. Use one row per completed request. Absent or unmapped codes count as unknown. Invalid classifications, conflicting fields, duplicate keys, mismatched services and empty windows fail closed. Use only sanitized exports. Limits are 8 MiB per file, less than 16 KiB per line and 64 KiB per map.

The third command joins service-level counts to the current Nginx window. Route filters only affect Nginx. Monitor mode needs a fresh file, rereads it each round and loads the mapping once at startup. Use a new history file after changing the mapping. One classified failure or at least 1% HTTP 5xx prompts investigation. A window with no decidable business results cannot clear a prior alert. Check expected business rejections separately.
