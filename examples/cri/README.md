# 单服务容器日志与断点续读

[English](#english) · [虚构请求](requests.cri) · [结果码映射](../outcomes/orders-map.json)

在仓库根目录用 `go build -o opsagent ./cmd/opsagent` 构建，或在包含本示例的解压目录运行。全程只需要本地文件，无需集群权限、网络和模型。

## 一次分析一个时间窗

```sh
./opsagent diagnose --source cri --file examples/cri/requests.cri \
  --service orders-api --method POST --route /orders/:id \
  --outcome-map examples/outcomes/orders-map.json \
  --end 2026-01-08T09:35:00+08:00 --duration 5m --api-p95-ms 1500 --json
```

四行中有三条 POST 请求，另外一条 GET 被筛除。窗内两条来自标准输出，一条来自标准错误。三次耗时为 120、2200、230 毫秒。按升序取第 ⌈0.95 × 3⌉ 条，P95 为 2200 毫秒，达到阈值。其中一次 HTTP 200 对应业务失败。一次取消不计入分母，业务失败率为 1/2。小样例只演示算法。

- 只支持 [Kubernetes CRI 日志格式](https://github.com/kubernetes/design-proposals-archive/blob/main/node/kubelet-cri-logging.md)的一个子集。每行由带时区的 RFC3339 时间（最多纳秒）、`stdout` 或 `stderr`、`F` 和一个 JSON 对象组成，用空格分隔。以外层时间为准，统一换算为 UTC。标准错误流本身不代表请求失败。
- JSON 必填 `service`、`method`（大写）、`route`（预先生成的模板）、`duration_ms`（0 至 86400000 的整数）和 `status`（100 至 599）。可选 `outcome` 或 `result_code`，详见[业务结果](../outcomes)。只取所需字段。不要提供生产原文、具体用户路径、查询参数或凭据。
- 一个文件只允许一个服务。先验证每行，再精确筛选方法与模板，最后使用左闭右开时间窗。省略 `--end` 时取最后一个匹配时间所在秒的下一秒，默认窗长 30 分钟。固定文件最多 8 MiB，每行内容小于 16 KiB。无匹配记录会报错。CRI 只按显式设置的 P95 绝对阈值判断延迟。
- 使用 `monitor --live --once --service orders-api --cri-file PATH --window 5m` 可检查最近完整分钟对齐的窗口。需使用时间足够新的固定导出。样例时间固定，请用上面的 `diagnose` 回放。禁止叠加其他日志来源。缺数据或没有可判断业务结果时，监控保留缺失标记，不会仅凭这一窗宣布恢复。

## 从上次读完的字节继续

Linux 或 macOS 下，在同一终端执行以下命令。用专用临时目录演示，实际重启续读请指定持久、可信、仅当前用户可写的本地目录。

```sh
work=$(mktemp -d)
head -n 2 examples/cri/requests.cri > "$work/requests.log"
read_orders() {
  ./opsagent tail --source cri --service orders-api --file "$work/requests.log" \
    --outcome-map examples/outcomes/orders-map.json --checkpoint "$work/orders.cursor"
}
read_orders
read_orders
tail -n 2 examples/cri/requests.cri >> "$work/requests.log"
read_orders
mv "$work/requests.log" "$work/previous.log"
head -n 1 examples/cri/requests.cri > "$work/requests.log"
read_orders
```

四次独立启动依次得到 2 条、没有新增（`result: null`）、2 条、1 条（`gap: "rotated"`）。每轮只输出一行汇总 JSON。`tail` 也可读 `--source outcomes` 的业务结果 JSONL，后者不接受方法、模板或延迟参数。增量批次没有固定时窗，不能把空批次当作恢复，也不能直接平均多批的 P95。

| 输出或情形 | 行为 |
| --- | --- |
| `start_offset`、`end_offset` | 本次消费的字节区间，包含起点、不包含终点。首次从零开始。所有完整行都被筛掉时仍推进，`matched` 为 0，时间为零值。 |
| `more: true` | 还有字节超出本轮预算。默认每轮最多读取 1 MiB 新数据，`--max-bytes` 可设 1 至 8388608 字节，包含换行。另有少量固定大小的检查点和边界校验读取。首行超预算时报错，请核对行长和预算。 |
| `partial: true` | 到达文件末尾，末行缺少 LF。只处理前面的完整行，下一轮重读未完成部分。 |
| `P` 标签、损坏行、重复 JSON 键或服务不符 | 即使在窗外也拒绝整份输入。增量模式拒绝整个当前批次，位置不变。请先在上游重组分片或修正导出。 |
| `gap: "rotated"` 或 `"truncated"` | 文件身份变更、长度缩短至偏移之前或边界摘要变化，回到零点。不会追读旧文件，可能漏掉旧尾部或重读内容。保留旧文件，按需单独核对。相同文件截断后迅速回长，若旧位置前最多 256 字节相同，可能无法识别。 |
| 文件暂时消失、权限不符、检查点损坏或绑定变化 | 报错退出，保留原检查点。修复后重试。确认需要从头重放时另选新检查点。 |

省略 `--every` 只处理一批。指定 `--every 5s` 时，每轮结束再等 5 秒，最长可设 24 小时。解析和标准输出写入成功后，程序重新检查文件，使用同目录临时文件同步后原子替换检查点。输出后、提交前中断可能造成重复，消费者应能处理重放。进程不确认下游是否已持久化。

检查点是 121 字节的私有二进制文件（`0600`）。仅保存版本、设备和 inode、偏移、来源绑定与边界摘要、校验和。绑定包含绝对日志路径、格式、服务、方法、模板和映射文件内容。检查点不保存日志原文或路径明文。轮次执行时会独占检查点父目录的文件锁，并发读取不同来源请各用独立目录。不要共用一个检查点或使用符号链接。检查点本身被删除后程序会当作首次运行。

## English

Build with `go build -o opsagent ./cmd/opsagent` at the repository root. Run the first command above for a fixed window. Three POSTs match, two on stdout and one on stderr. P95 is 2200 ms. One HTTP 200 hides a business failure. The cancellation is excluded, so one of two decidable requests failed.

Only single-service local CRI exports are supported. Each line needs an outer RFC3339 timestamp with zone, `stdout` or `stderr`, the complete tag `F` and a JSON object separated by spaces. Use `service`, uppercase `method`, route template `route`, integer `duration_ms` (0 to 86400000), integer `status` and optionally `outcome` or `result_code`. See [business outcomes](../outcomes#english). Filters match exact templates and methods before the UTC half-open window is applied. Validate every line, even outside the window. A partial CRI tag `P`, invalid JSON, duplicate keys or mixed services fail the entire input. Reassemble fragments upstream. Fixed exports must be at most 8 MiB and lines under 16 KiB. Only an explicit absolute P95 threshold triggers a CRI latency signal.

The second example runs `tail` four times on Linux or macOS. Expect 2 rows, null, 2 rows, then 1 row with `gap: "rotated"`. Use `--source outcomes` for business JSONL without CRI filters. Each run reads a single batch unless `--every` is set (5s to 24h). Counts cover complete LF-terminated rows in [start_offset, end_offset). Filtered rows advance the cursor. Empty batches give no evidence of recovery. `more` means data beyond the budget (default 1 MiB, maximum 8 MiB). `partial` leaves an unfinished last line for the next read. A row over budget fails the batch.

Use a separate trusted persistent local directory per concurrent consumer. A nonblocking directory lock protects the private 0600 checkpoint. It stores file identity, offset and digests, with no raw logs or plaintext paths. Changing the source path, service, format, filters or mapping requires a fresh checkpoint. Keep it across restarts. Missing logs or invalid checkpoints fail closed. A missing checkpoint starts from zero. Output precedes atomic checkpoint replacement, so interruption can replay a batch. Rotation or detected truncation resets the offset with a gap warning. The old file is not drained. A truncate-and-regrow that preserves the last 256 bytes before the cursor can go unnoticed.
