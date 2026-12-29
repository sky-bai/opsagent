# 多服务核查排序 / Fleet investigation ranking

[English](#english) · [分窗输入](fleet.md) · [业务码](fleet-business.md) · [跨服务追踪](fleet-trace.md) · [覆盖缺口](fleet-gaps.md)

## 离线复现

从 v0.11.0 原生压缩包解压目录执行。源码目录可将 `./opsagent` 替换为 `go run ./cmd/opsagent`。示例数据均为虚构。

```sh
./opsagent fleet --file examples/fleet/windows.json \
  --requests examples/fleet/review.json --traces examples/fleet/traces.json \
  --inventory examples/fleet/inventory.json --repair --format text
```

去掉 `--format text` 可查看 `ranking`。样例中 orders 的核查分为 36，四项分别为 4、13、4、15。payments 的业务失败属于码表中明确的拒绝，保留错误日志的核查分 4。摘要和队列都将 orders 放在首位。根因仍待核实。

## 如何计分

只提供窗口时沿用原有队列。提供有效请求结果、追踪结果或就绪清单时，对每个来源计算下列四项，降序排列。同分保留原队列的确定性顺序。15 分起标为 `first`，1–14 分标为 `next`，零分保留原有观测提示。分数用于安排排查工作，不能用作故障概率或生产告警等级。

| 分项 | 上限 | 计算规则 |
|---|---:|---|
| 失败率 | 40 | 分子为去除已知业务拒绝后的失败请求数，分母为所有去重样本，含未知。取 Wilson 下界（z=1.96）乘 40 四舍五入，降低小样本影响。 |
| 范围 | 25 | 每个待核查失败请求加 3 分，最多 15 分。完整关联的不同下游来源各加 5 分，最多 10 分。只有相同编号时不加分。 |
| 持续 | 20 | 末窗报错加 4 分，此前每个连续报错窗按分钟加分，额外最多 16 分。缺窗和无错窗会中断连续计数。 |
| 证据 | 15 | 有待核查失败时取最强一项。未定性失败 3 分，HTTP 错误 8 分，码表疑似故障 10 分，失败请求内确认依赖错误 15 分。 |

样本可能有选择偏差。持续分使用连续报错窗口的长度，无法推断精确故障时长。下游来源数不等于受影响用户数。混有业务拒绝时，汇总证据无法区分每次失败的归属，因此不加下游范围分，依赖证据也不用于提分。

## English

Run the command above from an extracted native archive. All inputs are synthetic. Remove `--format text` for JSON. With only windows, the original ordering remains. With inventory, outcomes or traces, `ranking` and `priorities` share a stable order. The example ranks orders at 36 points and payments at 4. Root cause stays unknown.

The local score combines a shrunken sample failure ratio (40), failed requests and distinct verified downstream sources (25), consecutive error windows (20) and evidence strength (15). The ratio uses the Wilson lower bound with z=1.96 on failures excluding reviewed rejections over all samples, including unknowns. It is a scheduling heuristic. Do not infer population impact from a biased sample. Matching request IDs alone never add downstream points. Mixed rejection samples exclude downstream and dependency boosts. A missing window breaks the streak. Scores from 15 indicate `first` and 1–14 indicate `next`. Ties preserve the original queue.
