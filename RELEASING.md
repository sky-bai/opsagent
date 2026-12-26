# Install and upgrade · 安装与版本发布

## Download and verify · 下载与验证

Choose a [release](https://github.com/sky-bai/opsagent/releases) and an empty directory. For Linux use `linux`, for macOS use `darwin`. Select `amd64` for x86-64 or `arm64` for Apple Silicon and 64-bit ARM. The macOS archives are unsigned and have no Apple notarization. Follow local policy or build from the tagged source if required.

以下示例在 Linux x86-64 上运行。Apple 芯片的 Mac 将 `linux_amd64` 换成 `darwin_arm64`。务必逐步确认命令成功。校验值可以发现文件损坏。独立验证发布者身份还需要可信的外部凭据。

```sh
version=v0.3.0
base="https://github.com/sky-bai/opsagent/releases/download/$version"
file="opsagent_$version"_linux_amd64.tar.gz
curl -fLO "$base/SHA256SUMS" && curl -fLO "$base/$file" &&
  awk -v f="$file" '$2 == f' SHA256SUMS | shasum -a 256 -c - &&
  tar -xzf "$file" && ./opsagent -case slow
```

Expect `orders-api`, a P95 increase from 120 to 3,200 ms and a database lead to investigate. Samples are synthetic. The program works without a model key. The SDK can be pinned in an external Go module with `go get github.com/sky-bai/opsagent/pkg/sdk@v0.3.0`.

The native archives include the [offline incident walkthrough](examples/incident) and its fictional files. From the unpacked directory, try `./opsagent diagnose --file examples/nginx/timed.jsonl --service orders-api --route /orders/:id --app-log examples/incident/app.jsonl --host-file examples/incident/host.json --db-snapshot examples/incident/db.json`. Linux live CPU and memory sampling requires procfs. Offline replay works on macOS too.

## Container · 容器

The [image](Dockerfile) runs on Linux amd64 as UID/GID 65532. For a fixed image, use the full `ghcr.io/sky-bai/opsagent@sha256:…` reference from the release notes. If registry access is unavailable, use the Docker archive from the same release. With the variables above, run the first block on a machine with access to GitHub and transfer the verified file to the Docker host.

```sh
image_file="opsagent_$version"_docker_linux_amd64.tar.gz
curl -fLO "$base/$image_file" &&
  awk -v f="$image_file" '$2 == f' SHA256SUMS | shasum -a 256 -c -
```

```sh
docker load -i opsagent_v0.3.0_docker_linux_amd64.tar.gz
docker run --rm --pull=never --network=none --read-only --cap-drop=ALL \
  --security-opt=no-new-privileges=true ghcr.io/sky-bai/opsagent:v0.3.0 -case slow
```

镜像仅用于离线回放，无 Shell、系统 CA 证书包和默认可写数据目录。外部配置需单独只读挂载。`-serve` 仅监听容器内的回环地址，端口映射无法把它变成外部服务。镜像不包含模型或真实监控数据。Apple 芯片的 Mac 优先选原生程序包。

## Upgrade · 升级与回退

0.x interfaces may change. Keep the previous binary or digest and the matching configuration. Read the [changelog](CHANGELOG.md), unpack into a fresh directory and compare `-case slow -json` and `eval -check` before switching. Run your SDK tests against the pinned module. Roll back the binary and configuration together. Test persistence changes on a separate copy. There is no cross-version migration guarantee for task history.

## Maintainers · 维护流程

1. 在变更记录增加 `## vX.Y.Z`，说明兼容性与限制。核对许可、依赖、嵌入清单和敏感数据。通过 PR 检查，再等待 main 同一提交的 [CI](.github/workflows/ci.yml) 和[质量与安全检查](docs/quality.md)都通过。两项均为发布前置条件。
2. [CI](.github/workflows/ci.yml) 用临时版本 `v0.0.0` 调用 [build-dist.sh](scripts/build-dist.sh)，无发布权限。标准 Linux amd64 执行机需要官方 Go 工具链、Docker、GNU tar 和 jq。四个平台均编译和校验，自动执行覆盖 Linux amd64。原生程序包附带示例配置和许可文件。
3. 确认 main 的提交号和未使用的版本号。向源仓库推送指向该提交的新 `vX.Y.Z` 标签会触发[发布工作流](.github/workflows/release.yml)。仅从可信提交创建标签。发布作业重新构建，测试归档、导入、回放及 SIGTERM，推送版本镜像，按摘要拉回比对，然后创建带校验清单的 GitHub Release。
4. 首次发布单独检查 [GHCR 包可见性](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility)，用匿名客户端复核镜像和下载链接。若部分发布失败，先核对已有摘要和发布状态。保留已公开产物，修正内容使用新版本号，避免移动标签或覆盖用户已下载的版本。
