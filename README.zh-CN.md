# FerryNest

[English](README.md) | 简体中文

**像网盘一样简单的私有多端文件夹同步。** 基于 [Syncthing](https://syncthing.net) 引擎，文件在你的电脑之间点对点端到端加密传输，不经过任何第三方云。自部署一个轻量 Hub（单个 8MB 二进制）即可获得账号、设备编排、发现、打洞与中继能力。

```
局域网：一台电脑点“作为主机”→ 其它电脑选中它、输入 6 位配对码 → 拖入文件夹 → 完成
跨网络：部署服务端（1 条命令）→ 新电脑打开“连接链接”或输入配对码 → 拖入文件夹 → 完成
```

## 为什么做 FerryNest

Syncthing 的同步能力一流，但配置对普通用户极不友好：互相复制 56 位设备 ID、每台设备手动接受每个文件夹、手写忽略规则、看不懂的术语。FerryNest 把这些全部自动化：

| | Syncthing | FerryNest |
|---|---|---|
| 服务端 | 无（靠公共服务器） | 局域网内任一电脑一键当主机；跨网络可自部署 Hub |
| 添加设备 | 双方互相复制设备 ID 并接受 | 选中主机输入 6 位配对码，或打开一个连接链接 |
| 添加文件夹 | 每台设备逐一接受、选路径 | 一台电脑拖入，其它电脑自动出现并同步 |
| 忽略规则 | 手写 `.stignore`，且各设备不一致 | 自动识别项目类型，规则全设备统一下发 |
| 网络 | 公共发现/中继服务器 | 私有发现 + 中继 + 打洞；多条链路（局域网 / Tailscale 等 / 公网）自动测速择优 |
| 状态 | 数字和术语 | 概览页：速度曲线、剩余时间、健康检查一目了然 |
| 找回文件 | 去 `.stversions` 里翻 | 历史版本、冲突中心一键恢复 |
| 桌面体验 | 浏览器 Web GUI | 原生窗口、托盘、开机自启、通知 |
| 语言 | 英文为主 | 简体中文、繁體中文、English，跟随系统自动切换 |

## 快速开始

### 1. 部署服务端（Hub）

```bash
curl -fsSL https://github.com/Bizenits/FerryNest/releases/latest/download/install-hub.sh | sudo bash
```

或者 Docker：

```bash
docker run -d --name ferrynest-hub --network host -v ferrynest:/data ghcr.io/bizenits/ferrynest-hub
```

然后在浏览器打开 `http://<服务器IP>:22080`，用安装时显示的初始化码创建管理员账号。要从外网访问，按 [端口与外网映射](docs/13-PORTS.md) 放行 5 个端口。详见 [部署手册](docs/04-DEPLOY.md)。

### 2. 连接电脑

在 Hub 网页点“添加电脑”拿到连接链接，在新电脑上打开它：下载安装 FerryNest，客户端会自动识别剪贴板里的链接，点“连接”即可。最后在一台已连接的电脑上点“是我的电脑”，新电脑才会开始同步。

### 3. 同步文件夹

把文件夹拖进 FerryNest 窗口，点“开始同步”。其它电脑会自动出现这个空间并开始同步。

## 文档

| 文档 | 内容 |
|---|---|
| [docs/01-PRD.md](docs/01-PRD.md) | 产品需求：定位、用户、功能与优先级 |
| [docs/02-ARCHITECTURE.md](docs/02-ARCHITECTURE.md) | 技术架构与关键决策 |
| [docs/03-ROADMAP.md](docs/03-ROADMAP.md) | 里程碑、团队编排、发布前待决事项 |
| [docs/04-DEPLOY.md](docs/04-DEPLOY.md) | 服务端部署（一键脚本 / Docker / 域名 HTTPS / 防火墙） |
| [docs/05-USER-GUIDE.md](docs/05-USER-GUIDE.md) | 用户使用手册 |
| [docs/06-QA-CHECKLIST.md](docs/06-QA-CHECKLIST.md) | 三端实机走查清单 |
| [docs/07-DEVELOPMENT.md](docs/07-DEVELOPMENT.md) | 开发、测试与发布 |
| [docs/08-API.md](docs/08-API.md) | Hub API 与客户端本地 API 参考 |
| [docs/09-MCP.md](docs/09-MCP.md) | MCP 接入：让 AI 智能体使用 FerryNest（本机与 Hub 远程） |
| [docs/10-TROUBLESHOOTING.md](docs/10-TROUBLESHOOTING.md) | 故障排查 |
| [docs/11-MINDPOOL.md](docs/11-MINDPOOL.md) | 与 Mindpool / Octop 本地 AI 工作台配合 |
| [docs/13-PORTS.md](docs/13-PORTS.md) | 端口与外网映射：要放行哪些端口、路由器怎么设、怎么检查 |
| [docs/12-AGENT-DEVICES.md](docs/12-AGENT-DEVICES.md) | 智能体设备：云端沙箱、CI、服务器无人值守同步 |
| [SECURITY.md](SECURITY.md) · [CHANGELOG.md](CHANGELOG.md) | 安全说明 · 更新日志 |

## 项目结构

```
cmd/ferrynest          客户端（桌面窗口+托盘；--headless 无界面模式）
cmd/ferrynest-hub      服务端 Hub
internal/agent        客户端编排核心（期望状态 → 引擎配置、自动加入、状态聚合）
internal/engine       托管 Syncthing 子进程
internal/hub          Hub：账号/设备/空间 API、发现、中继、STUN、网页
internal/api          客户端本地 API + 内嵌 UI
internal/control      智能体控制端点（权限档位、白名单、审计）
internal/mcpserver    `ferrynest mcp`：MCP 服务器
internal/guard        智能体防护：本机副本、检查点、删除保护
internal/manifest     目录清单、忽略规则匹配、内容摘要
ui/                   Vue 3 网盘式界面
packaging/ deploy/    三端打包、Docker、一键安装脚本
scripts/              E2E 测试、演示环境、引擎下载、图标生成
```

## 让 AI 智能体安全地跨电脑工作

Claude Code、Claude Desktop、Cursor、Codex 等智能体可以通过 MCP 使用 FerryNest：查询同步状态、等待改动到达另一台电脑并核对内容一致、新建空间、找回旧版本。例如“把这个项目同步到 GPU 服务器，同步完告诉我”：

```bash
claude mcp add ferrynest -- ferrynest mcp
```

- **智能体防护**：开启智能体权限后，FerryNest 在本机保存每次改动前的副本，智能体可以打检查点、回到检查点；一次大量删除会先暂停，由你决定同步还是恢复，不会在几秒内传到所有电脑。
- **按智能体授权**：每个智能体有自己的权限和可访问的空间，第一次使用时弹窗确认，随时可以撤销。
- **多台电脑上的智能体**：写入租约让两边的智能体轮流改同一个项目；暂缓接收让智能体这一轮工作不被远程改动打断；智能体设备链接让云端沙箱、CI 和服务器无人值守地只同步指定空间，到期自动移除。
- **Hub 远程 MCP**：可以在 Claude.ai 中把自己的 Hub 添加为自定义连接器（OAuth），也支持访问令牌；Hub 依然看不到任何文件。

详见 [MCP 接入说明](docs/09-MCP.md)、[智能体设备](docs/12-AGENT-DEVICES.md)、[与 Mindpool 配合](docs/11-MINDPOOL.md) 和 [ROADMAP](docs/03-ROADMAP.md)。

## 许可

FerryNest 采用双重许可：[GNU AGPL-3.0](LICENSE)，以及面向不想承担 AGPL 义务的单位的商业授权，见 [COMMERCIAL-LICENSE.md](COMMERCIAL-LICENSE.md)。贡献代码前请阅读 [CONTRIBUTING.md](CONTRIBUTING.md)（需同意 [CLA](CLA.md)）。同步引擎 Syncthing 以未修改的二进制形式随附，遵循 MPL-2.0，见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
