# 接口还慢吗？ · Is the API still slow?

虚构的 `checkout-demo` 要求 P95 低于 800 毫秒。09:10 这窗只比前一窗慢了
10 毫秒，为什么还要继续排查？在源码仓库根目录用 Go 1.22+ 运行下列命令。
依赖就绪后可完全离线回放，无需服务、账号或模型。

The fictional `checkout-demo` has a P95 target below 800 ms. At 09:10 the
increase is only 10 ms. Does the service meet its target? Run from the
source root with Go 1.22+ and dependencies available locally.

```sh
# 依次回放四窗，每窗先用默认规则，再加目标 / Replay both policies for each window
go test -count=1 -v ./examples/incidents/steady-latency

# 对同一份快照比较两次报告 / Compare the same snapshot with and without the target
go run ./cmd/opsagent -file examples/incidents/steady-latency/steady.json -json
go run ./cmd/opsagent -file examples/incidents/steady-latency/steady.json -json --api-p95-ms 800
```

| 窗口起点 UTC / Start | P95 (ms) | 默认 / Default | 加目标 / With target |
| --- | --- | --- | --- |
| 09:00 [目标内 / Below](below.json) | 300 → 400 | 无 / None | 无 / None |
| 09:05 [首次达到 / Onset](onset.json) | 400 → 800 | 延迟升高 / Rise | 延迟升高 + P95 达到绝对阈值 / Rise and target reached |
| 09:10 [持续偏慢 / Steady](steady.json) | 800 → 810 | 无 / None | 连续两窗 P95 达到绝对阈值 / Two windows at or above target |
| 09:15 [恢复 / Recovery](recovery.json) | 810 → 390 | 无 / None | 无 / None |

观察 `evidence[0].signals`。默认延迟规则要求当前 P95 至少为 500 毫秒且至少翻倍，
所以只在 09:05 触发。09:10 两窗都达到目标线，绝对阈值仍能提示偏慢。
09:15 的 P95 回到目标内，离线报告只读取 `api`，不会生成监控恢复事件。

Each row compares adjacent five-minute windows. The default latency signal
requires at least 500 ms and a doubling. Only 09:05 meets both conditions.
With the target enabled, inspect `evidence[0].signals` at 09:10. At 09:15
the signal clears. The offline replay reads only `api` and emits no monitor
recovery event.

每个当前窗有 400 次请求，5xx 为零。快照只有汇总值，无法重算分位数或确认慢因。
小样本的 P95 容易受个别请求影响，需核对后续窗口、请求构成和同窗调用链。

Each current window summarizes 400 requests with zero 5xx responses.
Small samples can make P95 sensitive to a few requests. These aggregates
cannot reproduce the percentile calculation or identify a cause. Check
later windows, the request mix and traces from the affected interval.
