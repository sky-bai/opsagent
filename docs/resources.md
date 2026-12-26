# OpsAgent 运行资源记录 · Runtime footprint

[复现脚本](../scripts/measure-resources.py) · [Linux 测量工作流](../.github/workflows/resources.yml) · [业务结果演练](../examples/outcomes)

## 测量范围

2026-12-26，v0.5.0 开发版。测量已编译的 OpsAgent 子进程。单次任务含启动、读取、解析和输出，每组预热 1 次后独立运行 5 次，取中位数。监控每组启动 1 个进程，首次立即检查，每轮结束后等 5 秒，第 4 轮输出后发送 SIGINT 并等待退出，共有 3 段等待。

- **耗时**为从启动子进程到回收的墙钟时间。**CPU 时间**为进程用户态和内核态时间之和。监控的平均单核占用 = CPU 时间 ÷ 墙钟时间 × 100%，包含轮次间等待。瞬时峰值可能更高。
- **内存**为每次进程生命周期内的峰值常驻集（RSS）。macOS 用 `wait4` 读取字节数。Linux 用 GNU time 的 `%M` 读取 KiB，避免把 Python 启动器的内存高水位算进轻负载结果。两者统一换算成 MiB。它包含常驻代码和共享页，与 Go 堆、平均内存和容器的内存限额口径不同。
- 固定输入都是成功事件，每行 84 字节。单次分析自动决定窗口，监控使用 5 分钟固定窗口，每轮重读同一份 840,000 字节的虚构文件。四轮共解析 40,000 行，只有 10,000 行输入。脚本校验每轮计数和退出状态。
- 无模型请求、通知、业务服务器、数据库、磁盘历史或面板。日志生成、编译、Python 父进程开销不计入表格。Linux 的 CPU 与墙钟时间包含启动 GNU time 的少量开销。短时样本不代表持续运行的上限。上线前应按实际服务数、文件大小、采集间隔和启用的模块另做长时间观测。

## macOS arm64

Apple M1，macOS 15.1，Go 1.27.5，Python 3.10.10。原生程序 9,158,642 字节。查看[原始统计](resources/darwin-arm64.json)中的中位数、最小值和最大值。

| 单次命令 | 耗时中位数（ms） | CPU 时间中位数（ms） | 峰值 RSS 中位数（MiB） | 峰值 RSS 范围（MiB） |
| --- | ---: | ---: | ---: | ---: |
| 内置 slow 快照 | 18.21 | 12.73 | 11.27 | 11.11–11.61 |
| 业务结果 1,000 行 | 17.19 | 13.43 | 12.45 | 12.36–13.06 |
| 业务结果 10,000 行 | 44.76 | 34.06 | 17.05 | 16.67–17.86 |

| 监控场景 | 轮次 | 总耗时（s） | CPU 总时间（ms） | 平均单核占用 | 峰值 RSS（MiB） |
| --- | ---: | ---: | ---: | ---: | ---: |
| 内置演示 | 4 | 15.02 | 15.53 | 0.10% | 11.31 |
| 每轮读取 10,000 行 | 4 | 15.19 | 124.67 | 0.82% | 16.86 |

## 复现 · Reproduce

在源码根目录使用 Go 和 Python 3.8+，脚本支持 macOS 与 Linux，Linux 需要安装 GNU time（`/usr/bin/time`）。首次获取构建依赖可能需要网络。请用预先构建的程序，以免把 Go 编译器开销算入诊断。

```sh
mkdir -p bin
CGO_ENABLED=0 GOWORK=off go build -mod=readonly -trimpath -buildvcs=false \
  -ldflags='-s -w' -o bin/opsagent ./cmd/opsagent
python3 scripts/measure-resources.py "$PWD/bin/opsagent"
```

也可在 GitHub Actions 手动运行 **Runtime resource sample**。工作流在临时 Linux 运行器上构建程序，将版本、文件大小和 JSON 结果写入本次运行摘要。仅修改测量脚本或对应工作流的 PR 会自动触发这项额外检查。

The tables show a short synthetic sample, with no application servers, models, notifications, dashboard or on-disk history. The three one-shot rows show median wall time, median user plus system CPU time and median peak resident memory (MiB) with its range, after one warm-up and five measured runs. The monitor rows show four rounds in one process, three five-second waits, total CPU time, average utilization of one core including waits and peak RSS. Each log round rereads the same 10,000 records. Exclude build time and the Python driver. Recheck with representative traffic before sizing a deployment.
