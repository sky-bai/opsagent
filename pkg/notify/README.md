# 群机器人通知 · Group notifications

默认关闭。选定有权接收告警的群，按下表的官方文档创建机器人。通过凭据管理工具向 OpsAgent 进程注入 `OPSAGENT_NOTIFY_WEBHOOK`，在已配置数据源的 `opsagent monitor --live` 命令中追加一个 `--notify` 渠道。服务标签会发到群中，请使用非敏感名称。仅设置环境变量不会发送消息，`--demo` 禁止外发。不要把地址、密钥或包含它们的配置写入命令行、日志或代码库。

| 参数及官方文档 | `OPSAGENT_NOTIFY_WEBHOOK` 格式 | `OPSAGENT_NOTIFY_SECRET` |
| --- | --- | --- |
| [飞书](https://open.feishu.cn/document/client-docs/bot-v3/add-custom-bot?lang=zh-CN) `--notify feishu` | `https://open.feishu.cn/open-apis/bot/v2/hook/<token>` | 开启签名校验时填入密钥。客户端将秒级时间戳和签名写入 JSON。 |
| [钉钉](https://open.dingtalk.com/document/development/custom-robots-send-group-messages) `--notify dingtalk` | `https://oapi.dingtalk.com/robot/send?access_token=<token>` | 开启[加签](https://open.dingtalk.com/document/dingstart/customize-robot-security-settings)时填入密钥。客户端在 URL 中追加毫秒级时间戳和签名。 |
| [企业微信](https://developer.work.weixin.qq.com/document/path/91770) `--notify wecom` | `https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=<token>` | 留空或取消设置。 |

复制机器人提供的原始地址。客户端只接受表中格式，令牌限英文字母、数字、短横线和下划线，地址最长 4096 字节，密钥最长 1024 字节。签名由客户端生成，请校准系统时间。若群设置了关键词或来源 IP 限制，请先核对消息和出口 IP。

## 投递边界

- `notify.Validate(cfg)` 离线检查配置格式。Go 调用方自行构造 `notify.Config{Channel: channel, Webhook: webhook, Secret: secret}`。包本身不读取环境变量。
- `notify.Send(ctx, cfg, text)` 将传入的文本发送到外部群。调用方负责脱敏，避免传入凭据、原始日志和未经审核的提及标签。三个渠道统一限制为非空白 UTF-8 文本，最多 2048 字节，超限拒绝发送。
- 每次调用只做一次 HTTPS POST，校验证书，禁用环境代理和跳转。限时 5 秒，调用方可提前取消。响应头最多 64 KiB，响应体最多 16 KiB。
- 只有 HTTP 200 且平台确认成功才返回成功。飞书检查 `code`，钉钉和[企业微信](https://developer.work.weixin.qq.com/document/path/90313)检查 `errcode`，成功值为数字 0。钉钉也接受官方示例中的字符串 `"0"`。超时后消息可能已送达，请先检查群聊再决定是否重发。
- 本地运行 `go test ./pkg/notify` 使用模拟传输和虚构凭据，不联系真实机器人。

## English

Add one `--notify` option from the table to a configured `opsagent monitor --live` command. Use a non-sensitive service label. Demo mode forbids notifications. Inject the original `OPSAGENT_NOTIFY_WEBHOOK` through a secret manager. Set `OPSAGENT_NOTIFY_SECRET` only for signed Feishu or DingTalk robots. Keep both values private.

Go callers supply the configuration directly. `Validate` checks it offline. `Send` posts the supplied text to the group, so sanitize it first. The limit is 2048 UTF-8 bytes. Each call makes one direct HTTPS request with a five-second deadline, no redirects and no retries. Success requires HTTP 200 and the channel's success code. Check the group before resending after a timeout.
