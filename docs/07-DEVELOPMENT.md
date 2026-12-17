# 开发、测试与发布

## 环境

- Go 1.26+
- Node 20+（用于构建界面）
- 无需 CGO：桌面版使用 Wails v3 的 `purego` 构建，三个平台都可以在任意系统上交叉编译。

## 常用命令

```bash
make ui          # 构建界面（产物嵌入到客户端二进制）
make engine      # 下载本机平台的 Syncthing 引擎到 build/engine/
make hub client  # 构建服务端和无界面客户端
make desktop     # 构建本机平台的桌面版（窗口 + 托盘）
make test        # 单元测试
make e2e         # 端到端测试：Hub + 两个客户端 + 真实引擎（直连）
make e2e-relay   # 同上，强制所有流量走私有中继
make e2e-lan     # 局域网主机模式：发现主机、配对码、选择位置、移动空间、主机换地址、链路测速
scripts/e2e-migrate.sh  # 从 Syncthing 迁移的端到端测试（一台旧 Syncthing 运行中，一台未运行）
make demo        # 本地演示环境，打印三个可在浏览器打开的地址
make dist        # 全平台发布产物，输出到 build/release/
```

## 界面开发

```bash
make hub client engine
scripts/demo.sh                    # 客户端 A 的管理界面在 28385 端口
cd ui && npx vite --port 5173      # 修改 vite.config.ts 中的代理端口指向 28385
```

## 调试开关（环境变量）

| 变量 | 作用 |
|---|---|
| `FERRYNEST_HOME` | 客户端配置目录 |
| `FERRYNEST_ENGINE` | 指定 Syncthing 可执行文件 |
| `FERRYNEST_ENGINE_LOG=1` | 把引擎日志输出到终端 |
| `FERRYNEST_LISTEN_PORT` | 引擎同步端口（同一台机器跑多个客户端时使用） |
| `FERRYNEST_DEV_NO_LOCAL=1` | 关闭局域网发现，强制通过 Hub 发现 |
| `FERRYNEST_DEV_RELAY_ONLY=1` | 只监听中继地址，强制走中继 |

## 多语言

- 代码中直接写**简体中文原文**：Go 中用 `i18n.T(lang, "原文")` / `i18n.Tf(lang, "原文 %s", x)`，或通过 `uerr(...)` 返回的错误（在 API 边界按请求语言翻译）；界面中用 `t('原文 {name}', { name })`。
- 翻译文件：Go 在 `internal/i18n/locales/{en,zh-TW}.json`，界面在 `ui/src/locales/{en,zh-TW}.json`，服务器网页在 `internal/hub/web/index.html` 顶部的 `L` 对象中。
- 检查：`go test ./internal/i18n ./internal/hub` 和 `node ui/scripts/i18n-check.mjs` 会列出任何缺失的翻译和占位符不一致，CI 中强制执行。
- **新增一种语言**：在 `i18n.Supported` 和 `ui/src/i18n.ts` 的 `languages` 中各加一项，复制两份 `en.json` 改为新语言文件，并在服务器网页的 `L` 中加一组，然后让检查通过即可。
- 命令行参数与日志使用英文（面向管理员与开发者）；工具描述等面向 AI 模型的文字也使用英文。

## 调试 MCP

```bash
# 先在客户端「设置 → 智能体（MCP）」中开启，然后：
npx @modelcontextprotocol/inspector build/ferrynest mcp --config-dir <配置目录>
```

E2E 中的 `scripts/mcpcheck` 用官方 Go SDK 启动 `ferrynest mcp` 子进程，模拟智能体完成“建空间 → 等待同步 → 查看动态”的流程。

## 升级 Syncthing 引擎

1. 修改 `scripts/fetch-engine.sh` 中的 `ST_VERSION`。
2. 运行 `make engine e2e e2e-relay`。
3. 跑一遍 QA 清单的 B、D 部分。

FerryNest 只通过 REST API 与引擎交互，并且只修改自己管理的配置字段，其余字段保留引擎的默认值，因此对上游版本变化不敏感。

## 发布

打 `v*` 标签后，GitHub Actions（`.github/workflows/release.yml`）会在 macOS runner 上构建全部产物（dmg、Windows 安装器、deb、tar.gz、Hub 二进制、SHA256SUMS），并推送多架构 Docker 镜像。

签名相关 Secrets：

| Secret | 用途 |
|---|---|
| `MAC_CERT_P12`、`MAC_CERT_PASSWORD`、`MAC_SIGN_IDENTITY` | macOS Developer ID 签名 |
| `MAC_NOTARY_PROFILE` | macOS 公证（notarytool keychain profile） |
| Windows 代码签名 | 采购证书后，在 `packaging/build-all.sh` 中对 setup.exe 调用 `signtool`/`osslsigncode` |

## 代码结构要点

- `internal/agent/reconcile.go`：核心编排。把 Hub 的期望状态幂等地转换为引擎的设备、文件夹和忽略规则配置。新文件夹会在加入引擎**之前**写好 `.stignore`，保证被忽略的内容从一开始就不会被索引。
- `internal/hub/relay.go`：Syncthing 中继协议的实现，兼容官方 strelaysrv 的线上格式。
- `internal/hub/discovery.go`：Syncthing 全局发现协议 v3 的实现。
- `internal/hub/stun.go`：双端口 STUN，保守地判定 NAT 类型（永远不会误判为全锥型）。
