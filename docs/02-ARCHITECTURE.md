# FoldFerry 技术架构 v1.0

## 0. 设计宗旨：极简

> CEO 指示：**整个使用与配置流程要极其简单**。服务端部署好后，用户一键下载、一键连接；配对、选文件夹都要极简。

落到技术上的硬约束：

| 环节 | 用户动作上限 | 实现 |
|---|---|---|
| 部署 Hub | 1 条命令 + 网页里设一次管理员密码 | 单二进制 / 单 Docker 镜像；首次访问进入“初始化”页 |
| 新电脑加入 | 打开连接链接 → 下载安装 → 点 1 次“连接” | 连接链接 `https://hub/j/<code>` = Hub 地址 + 设备加入令牌；客户端自动读取剪贴板 / `foldferry://` 协议唤起 |
| 新建同步空间 | 拖入（或选择）文件夹 → 点“开始同步” | 名称、忽略模板、目标设备全部自动推断 |
| 其它设备接收空间 | 0 步 | 默认“自动加入”，放在 `~/FoldFerry/<空间名>` |
| 设备命名 | 0 步 | 默认主机名，可改 |

## 1. 总体架构

```
                    ┌────────────────────── foldferry-hub（用户自部署，单进程）──────────────────────┐
                    │  HTTP API / 网页（:8080 或 :443 自动证书）  账号·设备·空间编排·连接链接·下载页      │
                    │  Discovery（:8443/TLS）  Syncthing 全局发现协议 v3，只收录/返回已注册设备              │
                    │  Relay（:22067/TCP）     Syncthing 中继协议，带口令，打洞失败兜底                   │
                    │  STUN（:3478,:3479/UDP） NAT 类型探测与 QUIC 打洞                                   │
                    │  存储：data/hub.json（原子写）+ data/hub-cert.pem                                    │
                    └──────────────▲─────────────────▲────────────────▲────────────────────────────────┘
                     编排(HTTPS长轮询)│        发现/中继/STUN│                │
            ┌────────────────────────┴──────┐   ┌────────┴───────────────┴─────┐
            │ FoldFerry 桌面客户端（设备 A）  │   │ FoldFerry 桌面客户端（设备 B）  │
            │  ┌ Shell：Wails v3 窗口/托盘 ┐ │   │                                │
            │  │ UI：Vue3（网盘式）         │ │   │           同 A                 │
            │  └ Agent（Go）              ┘ │   │                                │
            │     Reconciler：期望状态→引擎配置│   │                                │
            │     Engine：托管 Syncthing 子进程│◀═════ BEP 端到端加密传输 ═════▶│
            └───────────────────────────────┘   └────────────────────────────────┘
```

**关键决策**

1. **不 fork Syncthing，用“托管子进程 + REST API”集成**（ADR-001）。Syncthing 原样分发（MPL-2.0 合规），客户端独占一个私有引擎目录，通过 REST API 全量管理其配置。上游升级只需替换二进制并跑 E2E。
2. **Hub 只管“元数据”，不碰文件内容**（ADR-002）。文件始终在设备之间端到端 TLS 传输；中继只转发密文。
3. **Hub 自研发现/中继/STUN，做成单二进制**（ADR-003）。三个协议都很小且稳定，自研后：一个进程、一个端口规划、统一的设备准入（只服务已注册设备），部署体验远好于拼装官方 stdiscosrv + strelaysrv。
4. **桌面壳用 Wails v3.1**（ADR-004）。Go 单语言栈，原生 WebView，体积小（客户端约 12MB + 引擎约 25MB），自带托盘、单实例、对话框、剪贴板、开机自启、通知；`purego` 构建免 CGO，三端可在任意系统交叉编译。核心 Agent 与壳解耦：同一二进制可 `--headless` 运行（Linux 服务器/NAS，浏览器访问）。
5. **Hub 存储用 JSON 文件 + 内存模型**（ADR-005）。目标规模（≤100 用户、≤1000 设备）下足够，零依赖、备份就是复制一个文件；存储层有接口，可平滑换 SQLite。

## 2. 领域模型

```
User 1─* Device             Device.deviceId = Syncthing 设备 ID（由引擎证书生成）
User 1─* Space              Space.folderId = Syncthing Folder ID（随机，os-xxxx-xxxx）
Space 1─* Membership(Device, status: invited|joined, mode: sendreceive|sendonly|receiveonly)
User 1─* JoinLink           设备加入令牌（24h，有次数上限），用于“连接链接”
Invite                      新用户注册邀请（管理员生成）
```

- 本地路径**只保存在客户端**（隐私），Hub 不知道你的目录结构。
- 忽略规则存于 Hub（模板 ID + 自定义行），**所有设备统一下发**——这是 Syncthing 原生做不到的（`.stignore` 不同步）。

## 3. 客户端 Agent

```
internal/engine     启停 Syncthing（随机本地端口、随机 API Key、私有 home、禁用升级/统计/浏览器）
internal/stclient   Syncthing REST 客户端（config/devices、config/folders、db/status、db/completion、
                    events、system/connections、folder/versions、db/ignores）
internal/hubclient  Hub API 客户端（登录/加入链接、长轮询期望状态、心跳上报）
internal/agent      编排核心：
                      - Reconciler：Hub 期望状态 + 本地偏好(路径/暂停) ⇒ 引擎设备/文件夹/忽略规则（幂等 diff）
                      - 自动加入：受邀空间自动落地到 ~/FoldFerry/<名>（重名自动加序号）
                      - 状态聚合：空间进度、速度、设备在线/连接方式、最近活动、冲突、历史版本
internal/api        本地 HTTP API（UI 唯一入口）；GUI 模式经 Wails 资源处理器直通，无端口暴露；
                    headless 模式监听 127.0.0.1 并用随机令牌保护
internal/platform   开机自启（mac LaunchAgent / Win 注册表 Run / Linux XDG autostart）、打开文件夹
internal/ignore     忽略模板与项目类型自动识别
```

**引擎网络配置（私有模式）**

```
globalAnnounceServers = ["https://<hub>:8443/v2/?id=<HUB-ID>"]
listenAddresses       = ["tcp://0.0.0.0:22000", "quic://0.0.0.0:22000",
                         "relay://<hub>:22067/?id=<HUB-ID>&token=<relay-token>"]
stunServers           = ["<hub>:3478"]
localAnnounceEnabled  = true      # 局域网直连优先
natEnabled            = true      # UPnP/NAT-PMP
urAccepted = -1, crashReportingEnabled = false, autoUpgradeIntervalH = 0
```

Hub 用同一张自签证书服务发现与中继，客户端以 `id=` 固定校验（证书钉扎），无需 CA。

**连接优先级**：局域网直连 → 公网直连（UPnP/打洞 QUIC）→ 私有中继。

## 4. Hub

| 端口 | 协议 | 作用 |
|---|---|---|
| 8080/TCP（或 443 自动证书） | HTTP(S) | API、管理网页、连接链接落地页、客户端下载 |
| 8443/TCP | HTTPS（公告需客户端证书） | Syncthing 全局发现（只接受/只返回已注册设备） |
| 22067/TCP | TLS/TCP | 中继（协议模式 TLS，会话模式明文转发端到端密文） |
| 3478,3479/UDP | STUN | 外网地址探测 + NAT 类型判定 |

**主要 API**（`/api/v1`）

```
GET  /hub/info                         公开：Hub 名称、是否需要初始化、注册策略
POST /setup                            首次初始化管理员
POST /auth/register | /auth/login      账号
POST /join                             用连接码加入（返回设备令牌）⭐ 核心
POST /links                            生成“连接链接”（给自己的新设备）
GET  /state?rev=&wait=                 长轮询期望状态（设备、空间、成员、网络配置）
POST /heartbeat                        上报本机状态，返回同账号其它设备状态
POST/PATCH/DELETE /spaces[/id]         空间
PUT  /spaces/{id}/members/{deviceId}   邀请/加入/离开/改同步方式
PATCH/DELETE /devices/{id}             改名/移除（吊销后各设备立即解除信任）
GET  /admin/*                          用户、邀请、设备总览、网络状态
GET  /j/{code}                         连接链接落地页（自动识别系统给出下载 + 一键唤起客户端）
GET  /download/{os}                    客户端下载（本地文件或转发到发布地址）
```

## 5. 安全

- 设备身份 = Syncthing 证书（Ed25519/ECDSA），BEP 双向 TLS；Hub 不持有任何设备私钥。
- 账号密码 bcrypt；设备令牌只存哈希；吊销设备 = 删令牌 + 各端移除该设备 + 发现服务拒绝其查询。
- 发现服务只接受已注册设备的公告、只返回已注册设备的地址（Syncthing 的查询请求不带证书，因此无法限制“谁来查”，但查不到任何非本 Hub 的设备）。地址缓存持久化，Hub 重启后设备立即可被找到。
- 中继需口令，避免沦为公共中继。
- 引擎 GUI 只监听 127.0.0.1，API Key 随机，GUI 密码随机。
- Hub 支持 `--domain` 自动申请 Let's Encrypt 证书；无域名时提示使用反向代理。

## 6. 智能体接入（MCP，v1.1 规划）

客户端新增 `foldferry mcp`（stdio）子命令，通过回环控制端点调用 Agent，向 Claude Code 等智能体提供同步状态、`wait_for_sync`、建空间、恢复历史版本等工具；Hub 后续提供 `/mcp` 远程端点（只涉及账号级元数据）。不提供任何删除文件或移除设备的工具。详见 [09-MCP.md](09-MCP.md)。

## 7. 目录结构

```
foldferry/
├── cmd/foldferry          客户端（GUI 默认，--headless 可选）
├── cmd/foldferry-hub      服务端
├── internal/...          见上
├── ui/                   Vue3 + Vite 前端（构建产物嵌入客户端）
├── deploy/               Dockerfile、docker-compose、systemd、一键安装脚本
├── packaging/            macOS .app/dmg、Windows NSIS、Linux deb/AppImage
├── scripts/              引擎下载、E2E 测试
└── docs/                 PRD、架构、开发计划、部署与使用手册
```
