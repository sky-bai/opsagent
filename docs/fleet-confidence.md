# 根因假设的证据强度 / Evidence grades

[English](#english) · [报告示例](fleet-bug.md) · [请求对照](fleet-repair.md)

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --requests examples/fleet/requests.json --confidence
```

`confidence` 按服务和假设分别列出 `support`（支持）、`counter`（反例）和 `missing`（待补）。例如订单服务的 Redis 错误和慢调用在同一个失败请求里，只算一次关联。成功请求只有关键词，不计关联。失败和对照各一条，所以证据为 `moderate`。支付服务的 MySQL 慢调用仅出现在成功组，证据为 `insufficient`。

| level | 依赖假设的判据 |
| --- | --- |
| insufficient | 没有可关联的失败请求。日志关键词、成功组命中和时间不确定的事件可以指导下一步核查。 |
| weak | 失败请求内有关联，但只有慢调用、没有成功对照、混有已知业务拒绝，或失败组关联率不高于成功组。 |
| moderate | 失败请求内至少有一次依赖错误，有成功对照、没有已知拒绝且失败组关联率更高。存在混合信号、小样本或证据缺口时至多到此。 |
| strong | 再要求失败和成功各至少 3 个独立请求，失败全部关联、成功无关联，失败关联均为错误，没有慢调用混入、未分类业务失败、未知结果、未关联、区间不符、精度不足或未知结果事件。 |

依赖关联率按该组关联请求数除以该组请求数计算。服务、请求别名和有效时间区间必须匹配。两组都没有的样本不补零。业务层观察独立处理，HTTP 失败或疑似异常码最多给出 `weak`，符合预期的拒绝和孤立的错误行本身不足以判为缺陷。没有可评估的假设时 JSON 可省略 `confidence`。

这些是样本内的保守规则，阈值没有经过概率校准。未上报的事件、抽样偏差和共同原因仍可能影响结论。核查顺序、模型选择和历史命中不参与分级。即使达到 `strong`，`root_cause` 仍为 `unknown`。需核对版本、调用链和可复现的错误传播路径。

## English

Run the example above with `--confidence`. The local report separates support, counterexamples and gaps per service and hypothesis. A keyword alone is insufficient. Linked failures are weak without controls, with slow calls alone, with expected rejections or without a higher match rate than controls. Moderate requires a linked error and a higher match rate than controls, without known rejections. Strong additionally requires at least three distinct requests in each group, errors in every failure, no matched controls, no mixed slow signals, no unclassified failures and no observed linkage or outcome gaps. Application signals are at most weak.

These are sample-level heuristics. They do not express a probability or establish causation. Check deployment versions, traces and reproducibility independently. Model selection and priority cannot raise the grade.
