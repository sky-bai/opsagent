# OpsAgent 运行资源记录 · Runtime footprint

[复现脚本](../scripts/measure-resources.py) · [Linux 测量工作流](../.github/workflows/resources.yml) · [业务结果演练](../examples/outcomes)

## 测量范围

2026-12-26，v0.5.0 开发版，测量[源码 b04ec5b](https://github.com/sky-bai/opsagent/tree/b04ec5bf9aefda04a6e5102d4de2dbf150af79e8)。测量已编译的 OpsAgent 子进程。单次任务含启动、读取、解析和输出，每组预热 1 次后独立运行 5 次，取中位数。监控每组启动 1 个进程，首次立即检查，每轮结束后等 5 秒，第 4 轮输出后发送 SIGINT 并等待退出，共有 3 段等待。

- **耗时**为从启动子进程到回收的墙钟时间。**CPU 时间**为进程用户态和内核态时间之和。监控的平均单核占用 = CPU 时间 ÷ 墙钟时间 × 100%，包含轮次间等待。瞬时峰值可能更高。
- **内存**为每次进程生命周期内的峰值常驻集（RSS）。macOS 用 `wait4` 读取字节数。Linux 用 GNU time 的 `%M` 读取 KiB，避免把 Python 启动器的内存高水位算进轻负载结果。两者统一换算成 MiB。它包含常驻代码和共享页，与 Go 堆、平均内存和容器的内存限额口径不同。
- 固定输入都是成功事件，每行 84 字节。单次分析自动决定窗口，监控使用 5 分钟固定窗口，每轮重读同一份 840,000 字节的虚构文件。四轮共解析 40,000 行，只有 10,000 行输入。脚本校验每轮计数和退出状态。
- 无模型请求、通知、业务服务器、数据库、磁盘历史或面板。日志生成、编译、Python 父进程开销不计入表格。Linux 的 CPU 与墙钟时间包含启动 GNU time 的少量开销。短时样本不代表持续运行的上限。上线前应按实际服务数、文件大小、采集间隔和启用的模块另做长时间观测。

## macOS arm64

Apple M1，macOS 15.1，Go 1.27.5，Python 3.10.10。原生程序 9,158,642 字节。查看[原始统计](resources/darwin-arm64.json)中的中位数、最小值和最大值。

| 单次命令 | 耗时中位数（ms） | CPU 时间中位数（ms） | 峰值 RSS 中位数（MiB） | 峰值 RSS 范围（MiB） |
| --- | ---: | ---: | ---: | ---: |
| 内置 slow 快照 | 14.04 | 11.60 | 11.31 | 11.17–11.44 |
| 业务结果 1,000 行 | 15.62 | 13.57 | 12.36 | 12.25–12.56 |
| 业务结果 10,000 行 | 30.93 | 30.39 | 17.08 | 16.94–17.77 |

| 监控场景 | 轮次 | 总耗时（s） | CPU 总时间（ms） | 平均单核占用 | 峰值 RSS（MiB） |
| --- | ---: | ---: | ---: | ---: | ---: |
| 内置演示 | 4 | 15.02 | 14.56 | 0.10% | 11.31 |
| 每轮读取 10,000 行 | 4 | 15.22 | 112.61 | 0.74% | 16.44 |

## Linux amd64

[GitHub Actions 实测](https://github.com/sky-bai/opsagent/actions/runs/51926360326)，Ubuntu 24.04 临时运行器，4 个可用逻辑 CPU，Go 1.27.5，Python 3.12.3。原生程序 9,760,928 字节。查看[原始统计](resources/linux-amd64.json)。两台机器的操作系统、硬件和计量方式不同，结果分别用作各自环境的参考。

| 单次命令 | 耗时中位数（ms） | CPU 时间中位数（ms） | 峰值 RSS 中位数（MiB） | 峰值 RSS 范围（MiB） |
| --- | ---: | ---: | ---: | ---: |
| 内置 slow 快照 | 3.29 | 3.87 | 9.37 | 8.99–9.37 |
| 业务结果 1,000 行 | 4.88 | 5.45 | 10.62 | 10.43–10.74 |
| 业务结果 10,000 行 | 20.00 | 25.73 | 14.68 | 14.12–14.87 |

| 监控场景 | 轮次 | 总耗时（s） | CPU 总时间（ms） | 平均单核占用 | 峰值 RSS（MiB） |
| --- | ---: | ---: | ---: | ---: | ---: |
| 内置演示 | 4 | 15.01 | 5.33 | 0.04% | 9.49 |
| 每轮读取 10,000 行 | 4 | 15.06 | 76.46 | 0.51% | 14.46 |

## CRI 增量读取 · Incremental reads

2026-12-26，用[源码 1268bb7](https://github.com/sky-bai/opsagent/tree/1268bb74d4035301c0c4c314cf5dc4d7a50201a8)测量 [`tail --source cri`](../examples/cri)。每个平台运行一个进程，首轮读取 10,000 行，随后三轮各追加 100 行。共 10,300 行，每行 139 字节，最终偏移 1,431,700。每批预算 4 MiB。脚本逐轮校验计数、首尾偏移、完整性和缺口标志。计时从子进程启动到退出，包含三次各 5 秒的等待。第 4 轮输出后立即发送 SIGINT，未要求最后一次检查点已经落盘。

| 环境与原始数据 | 总耗时（秒） | CPU 总时间（毫秒） | 平均单核占用 | 峰值 RSS（MiB） |
| --- | ---: | ---: | ---: | ---: |
| [macOS arm64](resources/cri-darwin-arm64.json) | 15.13 | 76.14 | 0.50% | 17.58 |
| [Linux amd64](resources/cri-linux-amd64.json) | 15.04 | 38.16 | 0.25% | 14.59 |

两端都使用 Go 1.27.5。Apple M1 使用 macOS 15.1、Python 3.10.10，程序 9,261,762 字节。[GitHub Linux 运行记录](https://github.com/sky-bai/opsagent/actions/runs/51928921528)使用 Ubuntu 24.04、4 个逻辑 CPU、Python 3.12.3，程序 9,879,712 字节。每次只处理新增完整行，检查点保存在临时目录。与上方固定窗口的输入格式、行数和统计逻辑均有差异，不能据此计算加速比。

The `tail_cri` sample starts with 10,000 synthetic CRI rows and appends 100 before each of three more polls. Peak RSS covers one process. Average single-core CPU includes three five-second waits. This short run measures process cost including local checkpoint handling. It does not estimate sustained throughput or verify the final checkpoint after SIGINT.

## 模型排序的本地处理开销 · Mock ranking

2026-12-26，在 [b6c1bb7](https://github.com/sky-bai/opsagent/tree/b6c1bb6fb81bf7a9ff04303d38aa2573e38914ba) 上对三家提供方使用固定的模拟响应。每次处理一条已生成的告警，创建独立预算，筛选指标，构造请求，解析回答并校验引用。Go 1.27.5，`GOMAXPROCS=2`，每项取 3 次测量的中位数。[原始值](resources/monitor-ranking.json) · [Linux 运行记录](https://github.com/sky-bai/opsagent/actions/runs/51931101532)

| 平台 | 模拟提供方 | 每次耗时（微秒） | 每次分配（字节） | 分配次数 |
| --- | --- | ---: | ---: | ---: |
| darwin-arm64 | deepseek | 24.683 | 15437 | 183 |
| darwin-arm64 | openai | 28.734 | 19185 | 215 |
| darwin-arm64 | ollama-cloud | 21.253 | 14854 | 170 |
| linux-amd64 | deepseek | 24.017 | 15433 | 183 |
| linux-amd64 | openai | 29.845 | 19178 | 215 |
| linux-amd64 | ollama-cloud | 22.744 | 14850 | 170 |

```sh
CGO_ENABLED=0 GOMAXPROCS=2 go test -mod=readonly ./internal/app -run '^$'   -bench '^BenchmarkMonitorRank$' -benchmem -benchtime=1s -count=3
```

这里的每次分配量只统计 Go 基准中的分配，无法代表进程峰值 RSS。计时不含网络、模型推理或采集。Ollama Cloud 样本使用当时未锁版本、关闭思考的请求。实际云端用量见[两轮虚构告警实测](monitor-ai.md)。

These medians describe local processing with mock replies. Allocation volume differs from resident memory. The benchmark excludes network latency, inference and collection.

## 复现 · Reproduce

在源码根目录使用 Go 和 Python 3.8+，脚本支持 macOS 与 Linux，Linux 需要安装 GNU time（`/usr/bin/time`）。首次获取构建依赖可能需要网络。请用预先构建的程序，以免把 Go 编译器开销算入诊断。

```sh
mkdir -p bin
CGO_ENABLED=0 GOWORK=off go build -mod=readonly -trimpath -buildvcs=false \
  -ldflags='-s -w' -o bin/opsagent ./cmd/opsagent
python3 scripts/measure-resources.py "$PWD/bin/opsagent"
```

也可在 GitHub Actions 手动运行 **Runtime resource sample**。工作流在临时 Linux 运行器上构建程序，将版本、文件大小和 JSON 结果写入本次运行摘要。仅修改测量脚本或对应工作流的 PR 会自动触发这项额外检查。

The tables show a short synthetic sample, with no application servers, models, notifications, dashboard or on-disk history. The three one-shot rows show median wall time, median user plus system CPU time and median peak resident memory (MiB) with its range, after one warm-up and five measured runs. The monitor rows show four rounds in one process, three five-second waits, total CPU time, average utilization of one core including waits and peak RSS. Each fixed-window monitor round rereads the same 10,000 records. Exclude build time and the Python driver. Recheck with representative traffic before sizing a deployment.
