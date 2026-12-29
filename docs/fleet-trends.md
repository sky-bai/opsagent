# 跨窗错误趋势 / Error trends across windows

[English](#english) · [窗口格式](fleet.md) · [虚构样例](../examples/fleet/windows.json)

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json --trends --format text
```

`--trends` 对同一来源的相邻两窗比较错误行数和错误行占比，再从末窗向前数连续高位窗口。上例中 `orders` 从 0/96 变成 2/80，基数过小，返回 `low_sample`。`payments` 前一窗缺失，不能跳过它比较。`shipping` 从 4/100 变成 0/20，先核对日志量为何下降了 80%。

省略 `--format text` 可查看 JSON 中的 `trends`。`previous` 和 `current` 保留错误、标注和总行数，缺窗显示 `null`。`latest` 仅在末窗错误数大于零时附带。请按 `current` 区分显式零和缺失。`high_windows` 只数末尾连续可用、至少 20 行、至少 5 行错误且占比不低于 1% 的窗口。一次下降后仍可能处于高位。

## 判据

从上到下取首个满足的条件。错误行占比为错误级别日志行数除以总日志行数。窗口按输入数组从旧到新排列，服务之间不合并。

| kind | 判据 |
| --- | --- |
| `missing`、`empty`、`partial` | 任一窗缺失、零行或级别未全部标注。暂停比较。 |
| `volume_drop` | 总行数下降至少 80%，先查流量和采集。 |
| `low_sample` | 任一窗不足 20 行。 |
| `spike` | 错误增加至少 5 行，同时占比从零升高或至少翻倍。 |
| `recovering` | 前窗至少 5 行错误、末窗 0 行错误。继续确认实际请求结果。 |
| `declining` | 前窗至少 5 行错误、末窗仍有错误，行数减少且占比至少减半。 |
| `sustained` | `high_windows` 至少为 2。 |
| `low_sample` | 有错误，但两窗各自均不足 5 行错误。 |
| `steady` | 其余情况。 |

例如错误从 4/1,000 升至 40/10,000，占比仍为 0.4%，结果为 `steady`。从 5/100 到 10/100 则为 `spike`。这些阈值用于排查分流。日志重复、采样策略变化和业务拒绝都会影响结果，仍应独立核查请求失败率和根因。

## English

Use the command above or omit `--format text` for JSON. Each trend compares the last two adjacent windows for one service. Inspect `previous` and `current` to distinguish a missing window (`null`) from an observed zero. The optional `latest` count appears only for positive errors. A window counts towards the trailing `high_windows` streak when fully labeled, with at least 20 lines, at least five errors and an error share of at least 1%.

Missing, empty, partially labeled or very small windows block comparisons. A drop of at least 80% in total lines takes precedence over a recovery signal. A spike requires at least five extra errors and an error share that doubles or rises from zero. After at least five errors, zero suggests recovery. Fewer positive errors at half the share or lower indicate decline. Otherwise two or more consecutive high windows indicate sustained activity. If errors exist but neither window reaches five errors, the sample is small. Remaining cases are steady.

The share measures error lines among all lines. Check request outcomes separately. In the example, `orders` has two recent errors, `payments` has a missing window and `shipping` lost 80% of its volume. None establishes a business incident or proves recovery.
