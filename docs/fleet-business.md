# 业务失败分类与常量核对 / Business failure review

[English](#english)

同一个接口返回 HTTP 200，可能是正常拒绝了一张过期优惠券，也可能是内部处理失败。先用[请求结果规则](fleet-outcomes.md)识别 2xx 业务失败，再按服务自己的已审核代码表分类。没有审核依据时，保留未分类。

## 离线示例

将以下虚构样本保存为 `requests.json`。这里约定 41 表示优惠券过期，73 表示处理异常，其他失败码尚未审查。

```json
{
  "schema": 1,
  "start": "2026-01-01T00:10:00Z",
  "end": "2026-01-01T00:15:00Z",
  "policies": [
    {
      "service": "orders",
      "success_codes": [0],
      "codebook": [
        {"code": 41, "class": "rejection"},
        {"code": 73, "class": "fault", "file": "internal/orders/errors.go", "constant": "ProcessingFailed"}
      ]
    }
  ],
  "requests": [
    {"service":"orders","id":"r1","start_ms":0,"end_ms":10,"http_status":200,"business_code":41},
    {"service":"orders","id":"r2","start_ms":20,"end_ms":35,"http_status":200,"business_code":73},
    {"service":"orders","id":"r3","start_ms":40,"end_ms":52,"http_status":200,"business_code":99},
    {"service":"orders","id":"r4","start_ms":60,"end_ms":86,"http_status":503,"business_code":73}
  ],
  "events": []
}
```

在项目根目录运行。

```sh
go run ./cmd/opsagent fleet --file examples/fleet/windows.json --requests requests.json
```

`business` 里 `orders` 的 `rejected`（预期拒绝）、`faults`（疑似异常）和 `unclassified`（未分类）各为 1。第 4 条属于 HTTP 失败，未计入这三类。未指定仓库，常量核对状态为 `not_checked`。

## 规则和边界

- 每个服务的 `codebook` 可省略，最多 64 条。`code` 是有符号 32 位整数，不能重复或与本服务的成功码重叠。`class` 只接受 `rejection` 和 `fault`。省略代码表或代码表未覆盖的 2xx 业务失败均记为未分类。
- 每个服务内按请求编号去重。三个计数之和等于该服务的 `business_failures_2xx`。没有 2xx 业务失败的服务不产生分类行。未知结果、仅手填失败和 HTTP 失败不参与分类。
- 只使用获准的服务别名、请求临时编号和代码表。代码表和原始业务码留在本机。成功定位后，报告包含文件路径、常量名、行号和提交号，分享前请核对这些信息的披露范围。
- 使用 `--repo /path/to/service-repo` 可选核对已提交的 Go 常量。`file` 与 `constant` 必须成对提供。路径为相对仓库根目录的 Go 文件路径，最多 256 字节。常量名为合法的非空白 Go 标识符，最多 128 字节。整个文件最多 32 个定位条目。
- 可在同一条目中指定 `revision`，格式为 40 位小写十六进制提交号。省略时使用本地 HEAD。只读取普通文件的 Git 对象，每份最多 1 MiB，Git 读取共用 5 秒预算。不构建项目，不读取工作区源文件。
- 只核对本文件中唯一的包级整数字面量常量，包括显式正负号。按物理行号定位，不求值 `iota` 或表达式，不做类型检查。定位失败不改变已审核的分类。匹配仅说明指定提交中的声明与配置相符，无法证明线上部署版本、实际执行路径或根因。

| `locations[].status` | 说明 | Meaning |
| --- | --- | --- |
| `not_checked` | 未提供仓库 | No repository supplied |
| `source_unavailable` | 本地提交或普通文件不可读、超限或超时 | Commit or regular file unavailable, oversized or timed out |
| `unresolved` | 找不到唯一且可识别的常量声明 | No unambiguous supported declaration |
| `value_mismatch` | 常量值与配置不一致 | Literal differs from the reviewed entry |
| `local_candidate` | 本地 HEAD 有匹配声明 | A matching declaration in local HEAD |
| `revision_matched` | 指定提交有匹配声明 | A matching declaration at the specified commit |

## English

Save the fictional JSON above as `requests.json` and run the command from the repository root. The reviewed orders policy treats an expired coupon as an expected rejection and a processing error as a suspected fault. The third code is unclassified. The fourth request is an HTTP failure and is excluded. The `business` row has one each of `rejected`, `faults` and `unclassified`. No repository is supplied, so the declaration is `not_checked`.

- Start with the [request outcome rules](fleet-outcomes.md). Only confirmed 2xx business failures count. Deduplicate by service and request ID. These three counts sum to `business_failures_2xx`. Services with no qualifying failures have no row. Unknown and manual-only results are excluded.
- The optional per-service `codebook` accepts up to 64 unique signed 32-bit codes distinct from the service's success codes. Each `class` must be `rejection` or `fault`. Missing mappings stay unclassified.
- To check a declaration, add `--repo /path/to/service-repo`. Provide both a repository-relative `.go` path in `file` (up to 256 bytes) and a nonblank Go identifier in `constant` (up to 128 bytes). At most 32 source targets are allowed per request file. Optional `revision` pins a 40-character lowercase hexadecimal commit ID. Otherwise the check uses local HEAD.
- Local Git reads use a shared five-second budget and regular blobs of at most 1 MiB. No build or working-tree source is used. The parser looks for a single package-level integer literal, including an optional sign, and reports the physical line. It does not type-check, infer `iota` or evaluate expressions.
- Source checks leave the reviewed classification intact. A match cannot establish the deployed revision, execution path or root cause. Codebooks and raw business codes stay local. Successful locations include paths, identifiers, lines and commit IDs. Review them before sharing a report.
