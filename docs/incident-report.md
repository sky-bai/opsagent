# 自动故障分析报告 · Incident report

[English](#english) · [接口发现](discovery.md) · [模型与预算](monitor-ai.md#model-led-investigation)

源码预览，v0.10.0 未包含此功能。给 CRI 或 VictoriaLogs 发现命令添加 `--discovery-rca --incident-report`。当窗口为 `ready` 且存在本窗告警时，OpsAgent 在事件 JSON 中生成一份 `incident_report`。报告在本地生成，无需密钥，不额外查日志、请求模型或通知第三方。只有观察项、未恢复旧告警或数据不完整时不生成。历史记录接近大小上限时，优先保留原始观测，报告可能省略。

## 离线试读

从源码根目录执行，需要 Go、已缓存的模块和 Python 3。复用[虚构日志生成器](../scripts/check-discovery.py)，临时文件会自动清理。`--live` 在这里仅允许读取本地虚构文件。若恰好跨过五分钟窗口边界，请重跑一次。

```bash
GOPROXY=off GOTOOLCHAIN=local python3 - <<'PY'
import json, runpy, subprocess, tempfile
from pathlib import Path

fixture = runpy.run_path("scripts/check-discovery.py")
with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp)
    exe, log = root / "opsagent", root / "requests.log"
    subprocess.run(["go", "build", "-o", exe, "./cmd/opsagent"], check=True)
    fixture["write_log"](log, fixture["closed_window_end"]())
    event = json.loads(subprocess.check_output([
        exe, "monitor", "--live", "--once", "--service", "orders-api",
        "--cri-follow", "--cri-file", log, "--archive-prefix", "rotated-",
        "--cri-request-message", "request.done", "--window", "5m",
        "--history", root / "monitor.db", "--cri-discover",
        "--discovery-rca", "--incident-report"
    ], env={"LANG": "C"}))
    print(json.dumps(event["incident_report"], ensure_ascii=False, indent=2))
PY
```

这个例子没有加载业务码策略，应看到两个告警接口。重点接口有 19 次请求，P95 为 2500 ms，19 次都是 HTTP 5xx。请求量低于常规门槛，需要核对相邻窗口。此时 `ai_status` 为 `disabled`。

- `start` 和 `end` 是 UTC 窗口边界。`route_index` 从 0 开始，指向同一事件的 `discovery.routes`。优先看模型核查的接口，否则看第一个告警接口。`impact` 中的请求数与 P95 仅属于该接口。
- `evidence` 按核查顺序补充交集。全窗统计与保留样本分开解释，未知不能算作零匹配。`limits` 列出证据局限。即使完全重合，`root_cause` 仍为 `unknown`。
- `unchecked` 列出可选但尚未执行的工具。模型提前停止或已选出方向时，仍要检查是否遗漏了线索。
- `direction` 是可选的复核方向，`next_check` 是本地只读建议，不会自动执行。可结合 `ai_status` 和可选的 `stop_reason` 判断核查停在哪一步。

## 与多轮核查搭配

仅在允许向模型提供脱敏统计并接受费用时，在实时发现命令上使用 `--discovery-rca --ai --ai-investigate --ai-max-checks 2 --ai-budget 3`，使用独立的私有历史库。最多两项本地核查和三次模型请求，可能提前停止。进程内所有事件共享这三个请求名额。`--ai-max-checks` 为 2 或 3 时默认生成报告，`--incident-report=false` 可单独关闭报告，模型调用仍会按配置进行。

## English

This source preview is not in v0.10.0. Add `--discovery-rca --incident-report` to CRI or VictoriaLogs discovery. A ready window with a current alert gets one local `incident_report` inside the event JSON. Generating it adds no log reads, model calls or notifications. Watches alone, unresolved prior alerts alone and incomplete windows produce no report. The journal may omit a summary to preserve observations near its size limit.

Run the [offline example](#离线试读) from the repository root with Go, cached dependencies and Python 3. It reads temporary fictional CRI data with no business policy and prints a Chinese report. Expect two alerting routes. The focused route has 19 requests, all HTTP 5xx, with a P95 of 2500 ms and a low-volume warning. Retry if the clock crossed a five-minute boundary.

`start` and `end` are UTC. The zero-based `route_index` points into the same event’s `discovery.routes`, preferring the probed alert or otherwise the first alert. Read `impact`, then `evidence` and `limits`. Sample matches cannot establish full-window rates. Missing evidence differs from zero matches. Optional `unchecked` lists eligible checks that were never performed. A validated `direction` is optional. The local `next_check` is advice only. The root cause stays unknown.

For authorized live discovery with an independent private history, `--discovery-rca --ai --ai-investigate --ai-max-checks 2 --ai-budget 3` allows two local checks per eligible event and three potentially billable model calls across the process. Check `ai_status` and optional `stop_reason`. Two or three configured checks enable reports by default. `--incident-report=false` disables only the summary.
