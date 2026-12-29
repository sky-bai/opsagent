# 部署时间与异常窗口 / Rollout timing

[English](#english) · [部署证据](fleet-repair.md) · [业务码返回点](fleet-sites.md)

## 变更清单

在 `fleet` 命令中搭配 `--changes changes.json`、`--deployments` 和 `--repo`。还需提供 `--frames`，或通过 `--requests` 与 `--sites` 查找可能返回业务码的位置。每次只分析一个可信本地仓库。以下虚构清单使用 5 分钟窗口，服务名和来源须与窗口导出一致。

```json
{
  "schema": 1,
  "start": "2026-01-01T00:10:00Z",
  "end": "2026-01-01T00:15:00Z",
  "rollouts": [
    {
      "service": "orders",
      "source": "app",
      "base": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      "deployed_at": "2026-01-01T00:05:00Z"
    }
  ]
}
```

- `start` 和 `end` 必须对齐日志导出的最后一个窗口，左闭右开。每个服务最多一条记录，单文件 1–16 条，普通文件上限 256 KiB。
- `base` 是人工核对过的上次部署提交，填写完整的 40 位小写十六进制 Git ID。`deployed_at` 是新版本接管该服务流量的时刻，使用带时区时间，须早于 `end`。请先核实基线归属和发布记录。滚动发布、灰度切流或并行部署无法明确单次切换时刻时，不要将多个版本合并成一次切换。
- 当前提交来自末窗镜像摘要与构建清单的映射。仅 `digest_matched` 可以提供版本依据。缺少映射、只有标签、版本混用或标签冲突会得到 `unverified_version`。在末窗内部上线会得到 `mixed_version`，因为栈帧可能来自任一版本。与基线相同则为 `same_revision`。仅 `ready` 可继续核对 Git 区间，仍须确认对象存在及祖先关系。

## 如何读 timing

示例中切换发生在 00:05 边界，比较 00:00–00:05 和 00:05–00:10 两窗。末窗 00:10–00:15 只用于绑定清单和最新故障线索。不会跳过缺口去寻找更符合预期的数据。

| 值 | 含义 |
|---|---|
| `no_baseline` | 上线早于或恰在导出起点，没有发布前窗口。 |
| `mixed_window` | 上线落在窗口内部，不能把聚合计数拆给两个版本。 |
| `missing`、`partial` | 相邻窗口缺失或日志级别标注不全。 |
| `low_sample`、`volume_shift` | 任一窗少于 20 行，或后窗行数不在前窗的 80%–120% 范围。 |
| `preexisting` | 可比的发布前窗口已有错误行。 |
| `no_onset` | 两个可比窗口都未见错误行。 |
| `aligned` | 可比的前窗无错误行，后窗出现错误行。 |

`before`、`after` 给出相邻窗口的日志行数、标级行数和错误行数，缺测侧省略。日志量只用于粗略筛选，不能替代业务请求数。`aligned` 仅说明这对窗口的先后关系，不能证明首次发生、故障持续、根因或是哪一个提交导致了回归。即使时间相符，仍需核查服务版本和真实请求路径。

## English

Use the schema above with `fleet --changes changes.json`, `--deployments`, `--repo`, and either `--frames` or both `--requests` and `--sites`. Supply a regular file up to 256 KiB and one trusted repository per run. Use 1–16 distinct services, exact source aliases and the last exported window [start, end). Each base is an independently verified previous build commit (40 lowercase hexadecimal characters). Supply a timezone-aware traffic cutover before the end. Exclude ambiguous canaries or gradual transitions.

Only a digest-to-build mapping can identify the deployed commit. A missing mapping, mutable tag alone, mixed builds or a conflict yields `unverified_version`. A switch inside the last window yields `mixed_version`. Identical revisions yield `same_revision`. Only `ready` proceeds to Git checks.

Compare only the adjacent windows at the cutover. In the example that means 00:00–00:05 and 00:05–00:10 UTC. A missing prior window at the export boundary gives `no_baseline`. A cutover inside a window gives `mixed_window`. Missing observations, partial severity coverage, fewer than 20 lines or a post/pre volume ratio outside 0.8–1.2 yield `missing`, `partial`, `low_sample` or `volume_shift`. For comparable windows, `preexisting` means errors already occurred before deployment, `no_onset` means neither window showed errors, and `aligned` means errors appeared only in the second window. Log counts and timing alone cannot establish causation.
