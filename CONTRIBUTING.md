# 参与贡献 · Contributing

欢迎提交问题和代码。

## 提交代码前

1. 先看 [docs/07-DEVELOPMENT.md](docs/07-DEVELOPMENT.md)：`go test ./...`、`go vet ./...` 和界面的 `node scripts/i18n-check.mjs` 必须通过；改动同步行为时请补充 `scripts/e2e.sh`。
2. 界面上的文字要同时提供简体中文、繁體中文和 English。
3. 一个拉取请求只做一件事，并在描述里写清楚改动前后的区别。

## 贡献者授权协议（CLA）

FerryNest 采用 AGPL-3.0 与商业授权的双重许可（见 [COMMERCIAL-LICENSE.md](COMMERCIAL-LICENSE.md)）。为了能继续以这两种方式发布包含你贡献的版本，第一次提交代码时需要同意 [CLA.md](CLA.md)：

- 你保留自己贡献的版权；
- 你授权项目维护者以 AGPL-3.0 以及其它许可（包括商业许可）发布你的贡献；
- 你确认有权这样授权（例如你的雇主不主张这部分代码的权利）。

同意的方式：在拉取请求的描述里写上下面这一行：

```
I have read and agree to the FerryNest Contributor License Agreement (CLA.md).
```

## 发布新版本（维护者）

不需要在本地打标签：在 GitHub 的 Actions → Release → Run workflow 里填版本号即可，也可以用命令

```
gh workflow run release.yml -f tag=v1.4.0-beta.4
```

- 标签不存在时，流程先确认 `main`（或填写的 ref）最新提交的 CI 已通过，再在那里打标签、构建全部安装包和 Hub 镜像并发布；
- 带 `-` 的版本（如 `v1.4.0-beta.4`）发成预发布版，不影响“最新版本”和安装脚本；不带 `-` 的才是正式版；
- 标签已存在时只重新构建，例如换一种 macOS 构建机（`-f runner=macos-latest`）。

在本地推 `v*` 标签的老办法仍然可用。

## 安全问题

请不要公开提交，见 [SECURITY.md](SECURITY.md)。

---

**English:** Contributions are welcome. FerryNest is dual-licensed (AGPL-3.0 and commercial), so contributors must agree to [CLA.md](CLA.md) by adding the line above to their first pull request. You keep the copyright in your contribution and grant the maintainers the right to distribute it under the AGPL-3.0 and other licenses, including commercial ones.
