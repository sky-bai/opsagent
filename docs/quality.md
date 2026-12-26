# Go quality and security · Go 质量与安全检查

[Workflow](../.github/workflows/quality.yml) · [Local checks](../scripts/check-quality.sh) · [Dependency updates](../.github/dependabot.yml) · [Report privately](../SECURITY.md)

Pull requests to `main`, pushes to `main`, manual runs and Tuesday runs at 04:23 UTC check all three modules on Linux with the current stable Go toolchain. The weekly run can catch advisories published after a merge. Jobs use a read-only repository token, with no model keys or deployment access.

本地请用最新稳定版 Go 和 Bash，在仓库根目录按需执行。工具安装在临时目录，退出后删除。Go 会按需下载模块，漏洞检查还会访问 Go 漏洞数据库。无需提供服务地址、日志或模型密钥。

```sh
bash scripts/check-quality.sh staticcheck
bash scripts/check-quality.sh govulncheck
bash scripts/check-quality.sh coverage
```

| Check | How to read it · 如何判断 |
| --- | --- |
| Staticcheck | The pinned tool applies its default checks. Style findings (`ST*`) stay visible as advice. Other diagnostics fail the job. 代码风格建议保留在日志中，其他问题需修复后重跑。 |
| govulncheck | Reports symbol, package and module findings for the runner's platform and build configuration. A reachable advisory or scan error fails the job. Review module-only findings for other target platforms. 先核对工具链和调用路径，再决定升级版本。仅模块命中也要检查适用平台。 |
| Coverage | The run summary shows statement coverage by module. Each row uses `go tool cover -func` on that module's test profile. Test and report failures fail the job. 逐模块显示语句覆盖率，暂不设百分比门槛。该数字不能衡量故障诊断准确率。 |

The existing [CI](../.github/workflows/ci.yml) still tests the minimum Go version for the core and SDK, race detection, packaging and offline replay. Review the separate quality results on the same commit before tagging a release.

Dependabot checks the three Go manifests and GitHub Actions weekly. Review proposed changes against the supported Go versions, licenses and pinned action revisions. There is no automatic merge. The Go tool pins in the shell script need manual review when a new Go version ships.
