# 本地故障核查报告 / Local bug report

[English](#english) · [分诊入口](fleet.md) · [证据分级](fleet-confidence.md)

在源码根目录使用虚构样例运行。默认离线，命令只向标准输出写入 Markdown。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json \
  --requests examples/fleet/requests.json --traces examples/fleet/traces.json \
  --follow-depth 3 --follow-file examples/fleet/follow.json \
  --events examples/fleet/events.json --evidence examples/fleet/evidence.json \
  --plan evidence-first --format markdown
```

1. [递归核查](fleet-follow.md)从 orders 追到 payments 和 catalog。每层记录来源、状态和停止原因。只有同编号时保留线索标记。
2. [归并](fleet-clusters.md)的 4 行输入中有 1 行重复。3 条独立事件归入 2 组。Markdown 最多列前 10 组，JSON 保留全部组。
3. 核对服务的样本、触发条件、反例和缺口，再阅读建议。示例未提供源码，代码位置保持未知。可按[候选位置指南](fleet-sites.md)提供 `--sites --repo` 和含码表的 `--requests`。扫描截断时先缩小排查范围并核实版本。
4. 在隔离环境复现，分别回归成功、预期拒绝和异常路径。报告只列待验证步骤，不会运行修复、执行回归或自动发工单。

如需结构化数据，将 `--format markdown` 换为 `--bug-report`，JSON 的 `bug_report` 内含相同正文和独立的 `confidence`、`repairs` 等同级字段。`--format text --bug-report` 在文本结果中附加报告。云端预览使用 JSON 或 text，`--format markdown --review preview` 会被拒绝。

报告可包含服务别名、时间、相对文件路径、函数和行号，只限内部审核。分享前再次脱敏。即使明确启用云端复核，也不会上传报告、源码、事件标识或指纹。新增外发字段仅为事件组数、去重事件数、已核查服务数和其中仅有线索的数量。读取静态文件不触发采集器。

## English

Run the synthetic example above from the source tree. The default is offline. `--format markdown` writes a review draft to stdout. Replace it with `--bug-report` to keep structured JSON alongside the Markdown field. Use JSON or text for `--review preview`.

Three distinct events form two groups after one duplicate is removed. The follow-up visits three services. No source repository is supplied, so code sites stay unknown. Verify candidate sites, deployments, counterexamples and reproduction steps before filing. No ticket, patch or regression test is executed. Reports can contain local aliases, paths and function names. Redact them before sharing. Optional cloud review receives only approved counts and fixed vocabulary, never the report or source.
