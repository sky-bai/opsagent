# Security policy · 安全报告

## Report privately / 私下报告

Use [GitHub private vulnerability reporting](https://github.com/sky-bai/opsagent/security/advisories/new) for a suspected security issue. Include the commit, affected entry point, expected and observed behavior, and a minimal reproduction using fictional inputs. Keep sensitive details out of public issues and pull requests.

发现安全问题时请使用 [GitHub 私密漏洞报告](https://github.com/sky-bai/opsagent/security/advisories/new)。请附上提交编号、受影响的入口、预期行为和实际行为，以及使用虚构数据的最小复现步骤。请勿在公开讨论中披露漏洞细节、凭据或真实事故数据。

## Scope / 适用范围

OpsAgent is an early development preview. Reports against the latest 0.x release and the current main branch are welcome. There is no stable release or supported maintenance branch yet.

- Keep the HTTP demo on loopback. Do not expose it to a public network.
- Review providers before registering them. They execute in the host process and manage their own access to external systems.
- Use authorized, sanitized data only. Treat snapshots, task databases, traces and reports as potentially sensitive.
- [Live samples](examples/sources#english) require explicit opt-in. Use verified TLS, isolated read-only accounts and authorized test servers. MySQL PROCESS can reveal other sessions. Protect exported aggregates and credentials.\n- The [monitor](docs/monitor.md#english) can transmit aggregate evidence to [the selected provider](docs/monitor-ai.md#english) with `--ai --ai-provider NAME` (legacy `--ai` alone selects Ollama Cloud) and service labels and summaries to a chat robot with `--notify`. Use separate authorized test accounts and review data handling before enabling either. Never forward the loopback dashboard or expose its private history.
- Run the offline examples first. Opt-in model commands can send data to a model service and incur charges. Never include keys in a command line, issue or test fixture.

欢迎私下报告最新 0.x 发布版和 main 分支的问题。项目尚未承诺稳定版或长期维护分支。服务仅供本机试验，接入生产系统前需要单独设计认证、授权、审计和数据保留策略。请使用只读、最小权限的凭据。注册外部数据源前核对其代码，启用模型前确认数据去向。密钥如已泄露，请立即在签发平台撤销并轮换。
