# 同窗离线对照 / Matched offline replay

从仓库根目录构建当前程序，使用[虚构输入](../examples/fleet/investigate.json)回放。Python 3.9+，无需凭据、服务或第三方库。

```sh
go build -o ./opsagent ./cmd/opsagent
python3 scripts/compare-investigations.py --binary ./opsagent --file examples/fleet/investigate.json
```

可加 `--legacy-binary /path/to/trusted-v0.16.0/opsagent` 单独指定已验证的旧版程序。默认在同一本地程序中使用兼容的 `fleet` 命令。两条路径都强制使用 `--notify preview`，禁用云端调查，不读取限流状态。脚本只接收可信本机程序和普通文件。

## 输入约定

使用 [schema 1 事件导出](fleet-investigate.md)，不需要另外提供总量文件。每个服务与来源的指纹必须互斥，并覆盖该窗全部错误，包括未分类项。采集方必须保证这一点，脚本无法从计数识别重叠。不同指纹复用同一个服务的总行数和标注行数，每窗各计一次，指纹错误数相加。完全相同的重复窗口只统计一次。每组的指纹必须覆盖相同的观测窗，明确的零错误窗不能省略。计数不一致、错误总数超过标注量、某指纹缺窗时会拒绝对照。整个服务缺窗按缺失保留。服务与来源的组合最多 256 组，最多 288 个不同的窗口结束时刻。

## 怎样读结果

- 每行只有窗口相对分钟数、观测组数与决策计数。第一窗偏移为 0。没有任何服务的窗口不会补零。旧版每次使用同一组当前窗和紧邻前窗，缺失的前窗传入 JSON 的空值。服务名相同而来源不同的组分配不同临时别名。
- `legacy_candidates` 为旧版预览中达到门槛的服务组数。旧命令每次从空状态出发，无法回放已有告警、限流和恢复。不能将多个窗口的开启数相加当成真实群消息数。
- `service_replay` 使用新版调查引擎，将一组的所有错误合成单个指纹，观察连续状态的影响。它是辅助对照，不能代表 v0.16.0 的实际投递结果。原始候选数 `eligible` 必须逐窗与旧命令一致，否则拒绝输出。这一对照没有每个指纹的失败请求或跨服务证据。它也不使用旧版的可选取消静音、分级或建议输入。
- `fingerprint_replay` 使用完整的事件导出。`eligible` 是达到门槛的指纹数，`eligible_pairs` 是其中不同的服务与来源组合数。和旧版比较同一单位时用后者。两种调查回放在各自的空状态下开始，按窗口结束时刻独立模拟冷却和每日限额。事件明细、展示长度和错误分布都会影响差异。
- 每窗的 `opened`、`escalated`、`recovered` 为按模板裁剪后的候选数，`truncated` 另记省略数。只把 `would_send` 窗口里的项目计入 `simulated`。即使同窗有三项变化也只算一个拟发送窗口。`quiet`、`cooldown`、`daily_limit` 分别表示无可通知变化、冷却和每日限额。模型请求、已知用量和未知用量在两种离线路径下均为 0。无真实计费或投递记录，不足以评价误报率或生产节省。

虚构样例在旧版有三个服务候选窗。合并模式的连续对照模拟开启一次、升级一次。保留指纹时模拟开启两次、升级一次、恢复一次。最后一窗新增和恢复合并为一条模拟通知，共三个拟发送窗口。

脚本在私有临时目录内使用输入快照及生成的匿名窗口，正常退出后自动清理。输入中不得包含原始日志、实际请求标识、可识别的业务数据或密钥。快照上限为 8 MiB。运行 `python3 scripts/test_compare_investigations.py` 执行回归，默认离线使用本地 Go 模块缓存，也可设置 `OPSAGENT_COMPARE_BINARY` 指向当前版本。

## English

Run the example above with Python 3.9+ and a trusted local build. Optionally specify a verified v0.16.0 executable via `--legacy-binary`. Otherwise the baseline uses the compatible command in the current build. Both modes run local notification previews with cloud review disabled. Temporary input snapshots are removed on normal exit. Use anonymous exports only.

Provide a schema 1 file up to 8 MiB, 256 service/source pairs and 288 distinct observed timestamps. No separate totals file is required. Patterns must be disjoint and exhaustive, including unclassified errors. The exporter must establish this condition. Equal service exposure is counted once while error rows are summed. All patterns in a pair must share the same observation times. Identical duplicate windows count once. Missing adjacent windows stay unknown.

The legacy preview starts empty for each pair of adjacent windows. Compare the legacy eligibility count to the number of eligible service/source pairs per window. For a stateful control, the current engine also replays one combined fingerprint per pair, without per-pattern failure counts or request evidence. This control does not replicate historical deliveries. The original fingerprint replay keeps all supplied evidence. For both stateful runs, action counts in individual windows may be throttled. Only `would_send` actions contribute to `simulated`. A single simulated message may include several events. Rate limits use event time. Template truncation and missing inputs affect outcomes. No optional legacy cancellation filtering, cloud costs or production accuracy are measured here.
