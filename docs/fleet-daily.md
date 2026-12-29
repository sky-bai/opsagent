# 每日故障报告 / Daily incident report

[English](#english) · [多服务窗口格式](fleet.md) · [虚构窗口](../examples/fleet/windows.json)

将同一环境的固定窗口导出单独放在一个目录中。每份文件使用 `fleet --file` 的 schema 1 输入格式。只读本地文件，无需模型、凭据或联网。报告写入标准输出，默认 Markdown。传入 `--format json` 可取得相同统计。

## 离线演示

从源码仓库根目录运行。临时演示目录只放窗口文件，其他样例属于不同输入协议。

```sh
samples=$(mktemp -d)
cp examples/fleet/windows.json "$samples/first.json"
cp examples/fleet/windows.json "$samples/repeated.json"
go run ./cmd/opsagent fleet daily --dir "$samples" --date 2026-01-01 --tz UTC
go run ./cmd/opsagent fleet daily --dir "$samples" --date 2026-01-01 --format json
```

例子出现 7 个服务来源组合，共 23 行错误。`payments` 有 11 行，`orders` 有 7 行。重复导出不会把数字翻倍。输入只覆盖当天最初 15 分钟，故整日状态为 `partial`。

## 每天生成

`--date` 使用 YYYY-MM-DD，省略时取目标时区的前一个自然日。`--tz` 默认 UTC，也可选择系统支持的 IANA 时区。以下示例在调度器和报告同为北京时间时，每天 00:15 生成前一天的报告。使用受信任的专用目录，在采集完成后再调度。程序不会安装计划任务。

```cron
15 0 * * * umask 077 && /opt/opsagent/opsagent fleet daily --dir /srv/ops/windows --tz Asia/Shanghai > /srv/ops/reports/yesterday.tmp && mv /srv/ops/reports/yesterday.tmp /srv/ops/reports/yesterday.md
```

示例保留最近一次成功生成的日报。输出目录需事先创建，且与输入分离。若延迟到达的观测需要补算，使用明确日期重新生成。对外分享前复核服务和来源别名。

## 统计口径

- 按当地午夜到次日午夜的左闭右开区间计算，夏令时可能改变当天分钟数。只计入完整落在当天的窗口。跨越当地午夜的单个窗口无法按比例分配，拒绝此类输入。多窗口文件可跨天。
- 以服务别名和来源别名组成一行，要求两者在整个目录中具有稳定含义。仅列出与当日相交的输入中存在的组合。按错误行数降序排列，同分按服务、来源排序。峰值为单窗口错误行数，窗口长度不同会影响比较。错误行数不能直接换算为请求数或独立事故数。不同来源可能记录同一事件。
- 同一组合且起止时刻、计数完全一致的重复观测只计一次。相同时间计数冲突或观测区间部分重叠时整份报告失败。`null` 表示缺观测，其他文件可补齐。有观测且为零行的窗口单独计数。首尾未观测时段也属于缺口。
- `no_data` 表示未找到当天的服务来源组合。`partial` 表示任一组合有缺失分钟或日志级别未全标记。`complete` 仅表示出现的组合覆盖当日且日志级别标记完整。无日志或未列出的服务仍需核实采集和流量。
- 目录不递归，最多 2,048 个条目。只解析扩展名为 `.json` 的本地普通文件。拒绝符号链接和非普通 JSON 文件。每份至多 256 KiB，合计至多 32 MiB，每天最多 256 个服务来源组合。使用只读快照，定期归档旧输入。所有 JSON 文件都必须通过校验。

## English

Run the offline example above from the source tree. Store only schema 1 fleet window exports in a private, stable directory for one environment. Use `--format json` for automation. By default the report covers the previous calendar day in UTC. Choose an IANA location with `--tz` or regenerate a specific day with `--date YYYY-MM-DD`. Schedule the command externally after ingestion. It writes to stdout and never sends a report or queries a model.

Each service and source pair has its own timeline. Identical observations count once. Nulls can be filled by later exports. Conflicts, overlapping observations and individual windows crossing midnight fail the run. The report distinguishes missing time, zero lines and incomplete level labels. Error counts are log lines. Multiple sources can describe the same event. A complete day only describes pairs present in the inputs. Missing services and traffic must be checked independently.

Use up to 2,048 directory entries, 256 KiB per JSON file, 32 MiB total and 256 pairs per day. Keep reports outside the input directory. Review aliases before sharing.
