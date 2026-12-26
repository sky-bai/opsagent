# ECS CPU utilization · 阿里云云监控

在仓库根目录，从可信的凭据管理器向当前进程注入以下环境变量。优先使用短期 STS 凭据。不要将凭据写入命令行、报告或仓库。

| 环境变量 | 用途 |
| --- | --- |
| `OPSAGENT_ALIYUN_REGION` | 云监控公共接入点所在地域，如 `cn-hangzhou` |
| `OPSAGENT_ALIYUN_INSTANCE_ID` | 单个 ECS 实例 ID，如 `i-example123` |
| `OPSAGENT_ALIYUN_ACCESS_KEY_ID`、`OPSAGENT_ALIYUN_ACCESS_KEY_SECRET` | 同一 RAM 身份的密钥对 |
| `OPSAGENT_ALIYUN_SECURITY_TOKEN` | 使用 STS 时必填，否则留空 |

```sh
go run . monitor --live --service orders-api --sources aliyun --once
```

- 上述命令会访问真实云服务。每次采样调用一次 [DescribeMetricLast](https://www.alibabacloud.com/help/en/cms/cloudmonitor-1-0/developer-reference/api-cms-2019-01-01-describemetriclast)，消耗共享配额，可能产生费用。只需 RAM 操作 `cms:QueryMetricLast`，该操作的资源范围为 `*`。实例 ID 限定查询范围，不能代替账号权限隔离。
- 使用[官方 Go SDK 的 RPC 请求格式](https://github.com/alibabacloud-go/cms-20190101/blob/master/client/client.go)和 [ACS3 签名](https://www.alibabacloud.com/help/en/sdk/product-overview/v3-request-structure-and-signature)，仅向允许列表中的[公共接入点](https://www.alibabacloud.com/help/en/cms/cloudmonitor-1-0/developer-reference/api-cms-2019-01-01-endpoint) `https://metrics.<region>.aliyuncs.com/` 发送空正文 HTTPS POST。仅支持常规公共地域，禁用代理、重定向和重试，超时 5 秒，响应正文上限 64 KiB。
- Go 调用方直接传入 `Config`。包内不读取环境变量。`ReadSample` 保留云端 UTC 时间戳，将 `acs_ecs_dashboard` 的 `CPUUtilization` 最近一个 60 秒周期的 `Average` 四舍五入为整数 `cpu_pct`。只接受过去 5 分钟内、实例 ID 一致且在 0–100% 范围内的单个数据点。请保持本机时钟同步。无数据、分页或校验失败均返回错误。
- 离线验证可运行 `go test ./pkg/aliyuncms`，仅使用本地模拟服务和虚构凭据。
