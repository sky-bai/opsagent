# 就绪服务的日志覆盖率

[English](#english) · [日志窗口格式](fleet.md) · [示例数据](../examples/fleet/windows.json)

`fleet --inventory` 用就绪身份清单回答“应该有日志的服务中，有多少实际看到了日志”。原有 `coverage` 仍按日志来源统计。两个指标都保留，方便查找重复采集和没有接入的服务。

## 离线复现

在仓库根目录执行下列命令。演示只使用虚构别名，默认不访问集群或模型。临时目录里会留下一份示例清单。

```sh
demo="$(mktemp -d)"
cat > "$demo/inventory.json" <<'JSON'
{
  "schema": 1,
  "start": "2026-01-01T00:00:00Z",
  "end": "2026-01-01T00:15:00Z",
  "ready": ["shop", "billing", "index", "notifications", "exports"],
  "mappings": [
    {"identity": "shop", "service": "orders", "kind": "container"},
    {"identity": "shop", "service": "catalog", "kind": "direct"},
    {"identity": "billing", "service": "payments", "kind": "otel"},
    {"identity": "index", "service": "search", "kind": "direct"},
    {"identity": "notifications", "service": "mailer", "kind": "container"}
  ]
}
JSON
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --inventory "$demo/inventory.json" --format text
```

去掉 `--format text` 可查看 JSON 的 `inventory.identities` 明细。示例把 `orders` 和 `catalog` 假设为 `shop` 的两条采集路径，统计时每窗最多贡献一次。5 个就绪身份中已映射 4 个，至少一窗有日志 4 个，末窗有日志 2 个，每窗都有日志 1 个。末窗 `index` 缺观测，`notifications` 采样为零，`exports` 虽然与一个来源同名，仍未映射。未映射来源为 `exports` 和 `shipping`。

## 清单约束

- `schema` 固定为 1。带时区的 `start`、`end` 必须与整份日志汇总的起止时刻相同，含起点、不含终点。若就绪集合有变化，按就绪集合稳定的时段拆分导出。使用固定的本地普通文件，最大 256 KiB。
- `ready` 包含 1–1024 个唯一就绪身份。同一逻辑服务的多个副本使用同一个身份。身份采用区分大小写的别名，格式为 `^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`。别名会出现在本地报告中，请先脱敏。
- `mappings` 必填，允许空数组，最多 1024 条。`identity` 必须在 `ready` 中。`service` 必须精确匹配窗口文件里的 `services[].service`。可重复的 `services[].source` 标签不能充当映射键。`kind` 指定 `container`（容器）、`direct`（直写）或 `otel`（OpenTelemetry）。
- 只使用明确映射，完全重复的记录自动去重。同一别名对应不同身份或不同来源类型时，命令报告歧义并停止。请先拆分混合来源。未分配的来源保留在 `unmapped_sources`，不进入身份覆盖率分子。

## 读懂结果

`inventory.windows` 与 `identities[].windows` 按时间从早到晚排列。同一身份同一窗按下表顺序归入首个匹配状态，四类计数之和等于 `ready`。

| 状态 | 条件 |
|---|---|
| `covered` | 任一已映射来源有日志行，含错误行或未标级别的行 |
| `empty` | 至少有一次有效观测，但所有已观测来源均为零行 |
| `missing` | 已配置映射，但全部来源都缺观测，窗口值为 `null` |
| `unmapped` | 没有为该就绪身份指定任何来源 |

`mapped` 统计有映射的身份数。分别用 `covered_any`、`covered_latest`、`covered_all` 除以 `ready`，可得至少一窗、末窗、每一窗有日志的身份占比。未映射身份也在分母里。零行可能是没有流量，也可能是过滤或采集问题。非零行只说明看到了日志，无法证明服务健康、采集完整或所有来源都可用。请对照原始分窗计数定位缺失的采集路径。

## English

Run the [offline example above](#离线复现) from the repository root with the bundled fictional windows. The command leaves an example inventory in a temporary directory. Remove `--format text` for JSON. The default command needs no cluster or model access.

Use `--inventory` for a fixed set of ready service identities. Keep one identity per logical service across replicas. Split exports if readiness changes during the interval. Use a regular local file up to 256 KiB, `schema: 1` and timestamped `start` and `end` with time zones matching the **entire** fleet interval, inclusive start and exclusive end.

- Supply 1–1,024 unique `ready` aliases matching `^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`. Use anonymized names because the local report includes them.
- Supply a `mappings` array with 0–1,024 entries. Each `identity` belongs to `ready`. The `service` key matches a unique `services[].service` alias exactly. Multiple series may share a `source` label. The `kind` is `container`, `direct` for direct writes, or `otel` for OpenTelemetry.
- Exact duplicates coalesce. Assigning one alias to multiple identities or kinds fails the command. Split mixed inputs before mapping. No names are inferred. Unassigned aliases appear in `unmapped_sources`. The original source-based `coverage` stays available.

Each identity contributes once per window. In chronological order, `inventory.windows` gives counts and `inventory.identities[].windows` gives individual states. Any positive line count means `covered`, regardless of severity. A successful read with zero lines and no positive reads means `empty`. All mapped samples absent means `missing`. An identity without a mapping is `unmapped`. Zero rows can reflect idle traffic or collection gaps. Positive rows do not prove health or complete ingestion.

Divide `covered_any`, `covered_latest` or `covered_all` by `ready` for coverage in at least one window, the latest window or every window. The example maps four of five identities. Four have logs at least once, two in the latest window and one in every window. The two paths for `shop` count once. In the latest window `index` is missing and `notifications` is empty. Even though `exports` shares a name with a ready identity, it remains unassigned along with `shipping`.
