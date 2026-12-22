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

## 安全问题

请不要公开提交，见 [SECURITY.md](SECURITY.md)。

---

**English:** Contributions are welcome. FerryNest is dual-licensed (AGPL-3.0 and commercial), so contributors must agree to [CLA.md](CLA.md) by adding the line above to their first pull request. You keep the copyright in your contribution and grant the maintainers the right to distribute it under the AGPL-3.0 and other licenses, including commercial ones.
