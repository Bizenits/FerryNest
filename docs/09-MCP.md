# MCP 接入规划：让 AI 智能体使用 FerryNest

> 状态：**MCP-1 与 MCP-2 已实现**（v1.1 开发中，尚未发布）：本机 `ferrynest mcp`、21 个工具、权限档位、**一键授权弹窗**、**智能体配对新电脑**、审计、设置页。MCP-3/4（Hub 远程 MCP、OAuth）仍在规划中。

## 0. 一键授权（体验核心）

用户**不需要事先打开任何设置**：

1. 智能体第一次调用 FerryNest，或者想执行更高权限的操作时，FerryNest 会把窗口带到最前面，弹出对话框：“智能体请求查看同步状态 / 管理同步：新建同步空间「x」……”，并附上能做和不能做的说明。
2. 用户点「允许」：权限立即生效，这次调用直接继续，智能体不需要重试。点「拒绝」，或者 2 分钟内没有回应：智能体会收到明确的说明，不会反复请求。
3. **配对新电脑**：智能体调用 `join_with_link`（连接链接可以由另一台电脑上的智能体用 `create_connection_link` 生成），新电脑上弹出对话框，显示服务器名称、地址和账号，并带有“同时允许智能体管理同步”的勾选项（默认勾选）。点一次「允许」，就同时完成配对和授权。
4. 批准只能在 FerryNest 界面里完成：批准接口不在智能体控制端点的白名单上，所以智能体无法批准自己的请求。
>
> 实际实现与本文设计的差异：控制端点允许“扫描”（只重新读取磁盘）在只读档位使用，这样 `wait_for_sync` 在只读权限下也能立即发现本地改动；新增了 `invite_device` 工具；资源与提示词模板推迟到 MCP-4。

## 1. 为什么要做

越来越多的工作由 AI 智能体完成：Claude Code、Claude Desktop、Cursor 等工具在用户的电脑上写代码、整理文件、跑任务。它们天然需要“跨机器的文件”：

- 在笔记本上改完代码，要在 GPU 服务器上跑训练，需要确认文件**已经同步过去**；
- 新建一个项目，希望它**自动出现**在另一台电脑上；
- 误删或改坏了文件，希望智能体能**从历史版本中找回**；
- 关机或出门前，想确认“所有东西都同步完了吗？”

今天智能体只能读写本地磁盘，不知道同步状态，也无法管理同步。把 FerryNest 通过 [MCP（Model Context Protocol）](https://modelcontextprotocol.io) 暴露出来以后，任何支持 MCP 的智能体都能用自然语言操作同步：

> “把 ~/code/agent-x 同步到我的工作站，同步完告诉我。”
> “昨天下午 3 点的 config.yaml 是什么样？恢复它。”
> “有没有还没同步完的空间？”

这也延续了极简原则：用户连界面都不用打开，说一句话就够了。

## 2. 两种接入形态

| | A. 本机 MCP（首发） | B. Hub 远程 MCP（第二步） |
|---|---|---|
| 运行位置 | 用户电脑，客户端内置 | 自部署的 Hub，`/mcp` 端点 |
| 传输方式 | stdio（`ferrynest mcp`） | Streamable HTTP |
| 适用对象 | Claude Code / Claude Desktop / Cursor 等本地智能体 | 云端智能体、团队自动化、Claude.ai 自定义连接器 |
| 能力范围 | 本机状态、本地路径、历史版本、冲突、建空间、等待同步完成 | 账号级元数据：设备在线情况、各设备同步进度、空间与成员管理、连接链接 |
| 能否接触文件内容 | 不提供读写文件的工具（智能体本身就能读写本机磁盘） | 不能，Hub 从不接触文件 |
| 认证 | 本机用户身份 + 控制令牌（文件权限 0600） | 个人访问令牌（PAT），后续支持 OAuth 2.1 |

## 3. 本机 MCP 设计

### 3.1 架构

```
智能体（Claude Code 等）
   │  stdio / JSON-RPC
   ▼
ferrynest mcp            ← 同一个客户端二进制的子命令，轻量、无状态
   │  HTTP + 控制令牌
   ▼
正在运行的 FerryNest 客户端（Agent）
   │  REST
   ▼
Syncthing 引擎
```

- 客户端运行时，在 `127.0.0.1` 的随机端口上开放**控制端点**，并把地址和令牌写入 `<配置目录>/control.json`（权限 0600）。桌面版目前没有任何本地端口，这是唯一需要新增的部分。
- `ferrynest mcp` 读取 `control.json`，把 MCP 工具调用翻译成本地 API 调用。客户端没有运行时，返回明确的提示（“请先打开 FerryNest”），并提供 `start_ferrynest` 工具。
- 实现使用官方 Go SDK（`github.com/modelcontextprotocol/go-sdk`），与现有代码同为 Go 单语言栈。

### 3.2 工具清单

所有工具都带有 MCP 注解（`readOnlyHint`、`destructiveHint`、`idempotentHint`），方便智能体客户端决定是否需要征求用户同意。

**只读**

| 工具 | 说明 | 典型用途 |
|---|---|---|
| `sync_status` | 总体状态、各空间状态和进度、上下行速度 | “都同步完了吗？” |
| `list_spaces` | 空间列表：名称、本地路径、状态、大小、成员 | 找到某个项目在本机的路径 |
| `get_space` | 单个空间详情：错误文件、各设备完成度、忽略规则 | 排查“为什么没同步” |
| `list_devices` | 设备、在线状态、连接方式（局域网/公网/中继） | “工作站在线吗？” |
| `recent_activity` | 最近的文件变动，可按空间过滤 | “刚才同步了什么？” |
| `list_versions` | 某空间（可按路径前缀过滤）的历史版本 | “config.yaml 有哪些旧版本？” |
| `list_conflicts` | 冲突文件及两边的版本信息 | 协助用户处理冲突 |
| `locate_path` | 给一个本地路径，返回它属于哪个空间、在其它设备上是否已同步 | 智能体写完文件后自查 |

**等待**（智能体工作流的关键能力）

| 工具 | 说明 |
|---|---|
| `syncthing_folders` | 列出本机 Syncthing 中可迁移的文件夹（只读） |
| `wait_for_sync` | 参数：`space`（或 `path`）、可选 `device`、`timeout`。触发扫描，然后阻塞，直到本机与目标设备都达到 100%，或者超时。返回最终状态与耗时。 |

**管理**（会修改状态，需要用户确认）

| 工具 | 说明 | 注解 |
|---|---|---|
| `create_space` | 参数：`path`、可选 `name` 和 `devices`。沿用客户端的全部安全校验（不能同步用户目录、不能嵌套等），并自动识别忽略模板 | 非破坏 |
| `join_space` / `leave_space` | 在本机同步或停止同步（文件保留） | leave：破坏性 |
| `pause_space` / `resume_space` | 暂停或继续 | 幂等 |
| `rescan` | 立即扫描本地改动 | 幂等 |
| `update_ignore` | 修改忽略规则（所有设备同时生效） | 非破坏 |
| `restore_version` | 恢复某个历史版本；当前文件会先存入历史版本 | 非破坏（可撤销） |
| `resolve_conflict` | 参数 `keep`：`original` / `conflict` / `both`；被替换的版本进入历史版本 | 非破坏（可撤销） |
| `create_connection_link` | 生成“添加电脑”链接 | 非破坏 |
| `migrate_from_syncthing` | 把本机 Syncthing 的文件夹原地迁移为空间（同时暂停旧 Syncthing 中的对应文件夹） | 非破坏 |

**配对**

| 工具 | 说明 |
|---|---|
| `join_with_link` | 用连接链接把**本机**加入用户账号。每次都需要用户在弹窗中点「允许」，无论当前是什么权限档位；只支持“添加电脑”链接，并且本机必须还没有连接其它服务器 |

**刻意不提供**：删除空间、移除设备、断开本机、修改账号与服务器设置、切换服务器。这些操作影响范围大，只能由用户在界面里亲手完成。

### 3.3 资源与提示词

- 资源：`ferrynest://status`（总体状态，可订阅变化）、`ferrynest://spaces/{id}`、`ferrynest://spaces/{id}/activity`。
- 提示词模板：`sync-project`（“把这个项目同步到我的其它电脑”）、`check-before-shutdown`（“确认所有改动都已同步”）、`recover-file`（“找回文件的旧版本”）。

### 3.4 安全

1. **默认关闭，按需弹窗授权**：权限不够时不会直接报错，而是弹窗请用户允许（见第 0 节）。也可以在「设置 → 智能体（MCP）」中预先设置“只读 / 可管理”。
2. 控制令牌只存在于用户自己可读的文件中，端点只监听回环地址，并校验 Host 头。
3. 路径校验与界面操作完全一致；`create_space` 不能用于系统目录、用户主目录或 FerryNest 自身的数据目录。
4. 每次管理类调用都写入文件动态，标记为“由智能体执行”，界面中可以看到；同时发送桌面通知（可关闭）。
5. 没有任何工具会删除文件。可能覆盖内容的操作（恢复版本、处理冲突）都会先把当前文件存入历史版本，可以撤销。
6. 限流：管理类工具每分钟最多 30 次，防止智能体陷入死循环。

### 3.5 用户如何接入（目标体验）

设置页提供“一键复制接入配置”，并针对常见客户端给出现成命令：

```bash
# Claude Code
claude mcp add ferrynest -- ferrynest mcp
```

```jsonc
// Claude Desktop：claude_desktop_config.json
{ "mcpServers": { "ferrynest": { "command": "/Applications/FerryNest.app/Contents/MacOS/FerryNest", "args": ["mcp"] } } }
```

## 4. Hub 远程 MCP（已实现）

- 端点：`https://<hub>/mcp`（Streamable HTTP，官方 Go SDK），与网页共用端口与证书。
- 只提供账号级信息，**不提供任何文件名、文件内容或本地路径**。Hub 本来就不知道这些，这是隐私设计，不是功能缺失。
- 典型场景：在手机上的 Claude 里问“家里那台电脑的论文目录同步完了吗？”；团队的自动化流程在部署前确认构建产物已经分发到所有节点。

### 4.1 工具

| 工具 | 权限 | 说明 |
|---|---|---|
| `list_devices` | read | 账号下的电脑：在线状态、最后在线时间、是否在等待管理员批准 |
| `device_status` | read | 一台电脑最近一次心跳的状态：是否在线、传输速度、已连接的电脑、各空间状态和完成度 |
| `list_spaces` | read | 同步空间及成员 |
| `space_progress` | read | 一个空间在各电脑上的完成度和剩余量（来自心跳） |
| `invite_device_to_space` | manage | 把空间提供给账号下的另一台电脑（等待批准的电脑会被拒绝） |
| `create_connection_link` | manage | 生成添加新电脑的连接链接（7 天有效） |
| `create_invite` | manage + 管理员 | 生成新用户邀请链接 |

- 每个工具都带 MCP 注解（只读工具 `readOnlyHint`，管理工具 `destructiveHint: false`）。
- **没有任何删除或移除类工具**：删除空间、移除电脑、删除用户只能由人在网页或客户端中操作。
- 管理类工具每个令牌（或每个授权应用）每分钟最多 30 次；每次执行的管理操作（成功或失败）都写入审计记录，可在 Hub 网页「账号 → 智能体操作记录」中查看（服务器共保留最近 1000 条）。

### 4.2 认证方式

1. **个人访问令牌（PAT）**：在 Hub 网页「账号 → 访问令牌」中创建，填写名称，选择权限（只读 / 可管理）和有效期（7 / 30 / 90 天或永不过期）。令牌以 `fnp_` 开头，只显示一次；Hub 只保存 SHA-256 哈希。列表显示前缀和最后使用时间，可以随时吊销；管理员可以在「服务器管理 → 所有访问令牌和应用」中查看和吊销所有人的令牌。
2. **OAuth 2.1**：Hub 自带授权服务器，支持 RFC 9728（受保护资源元数据）、RFC 8414（授权服务器元数据）、RFC 7591（动态注册，仅公共客户端，回调地址必须是 https 或回环地址 http）、强制 PKCE S256、刷新令牌轮换（旧刷新令牌被重复使用时整个授权作废）和 RFC 7009 吊销。访问令牌 1 小时、刷新令牌 30 天。未带令牌访问 `/mcp` 会得到 401 和 `WWW-Authenticate: Bearer resource_metadata="https://<hub>/.well-known/oauth-protected-resource/mcp"`，支持 OAuth 的客户端据此自动走完授权流程。用户在 Hub 网页登录（密码或单位账号）后看到授权页，“同时允许管理”默认不勾选。已授权的应用列在「账号 → 已授权的应用」，可以撤销。

### 4.3 在 Claude.ai 中添加（自定义连接器）

1. Hub 必须能从公网用 HTTPS 访问（`FERRYNEST_DOMAIN` 自动证书，或反向代理 + `FERRYNEST_PUBLIC_URL`）。
2. Claude.ai →「设置 → 连接器 → 添加自定义连接器」，地址填 `https://<hub>/mcp`，不用填 Client ID / Secret。
3. 点“连接”后跳转到 Hub：登录，在授权页确认（需要让 Claude 管理时勾选“同时允许管理”），点“允许”。
4. 回到 Claude 即可提问，例如“我的哪些电脑现在离线？”。

### 4.4 在 Claude Code 中用 PAT 添加

在 Hub 网页创建令牌后，页面会直接给出下面这条命令，复制即可：

```bash
claude mcp add --transport http ferrynest https://<hub>/mcp --header "Authorization: Bearer fnp_xxxxxxxx"
```

也可以不带 `--header`，让 Claude Code 走 OAuth 流程（运行 `/mcp` 后选择 ferrynest 进行认证）。

### 4.5 实现位置

| 组件 | 位置 |
|---|---|
| 令牌、审计、管理员令牌列表 | `internal/hub/pat.go`、`internal/hub/agentstore.go` |
| `/mcp` 与工具 | `internal/hub/mcp.go` |
| OAuth 2.1 授权服务器 | `internal/hub/oauth.go` |
| 网页（账号页、授权页、管理员访问控制） | `internal/hub/web/account.js` |
| 测试 | `internal/hub/pat_test.go`、`mcp_test.go`、`oauth_test.go` |

## 5. 里程碑

| 阶段 | 内容 | 周期 | 验收 |
|---|---|---|---|
| MCP-1 ✅ | 控制端点 + `control.json`；`ferrynest mcp` stdio 服务；8 个只读工具 + `wait_for_sync` | 1 周 | `wait_for_sync` 已加入 E2E（直连与中继均通过） |
| MCP-2 ✅ | 管理类工具、权限档位、审计记录、桌面通知、设置页开关与“一键复制配置” | 1 周 | E2E：智能体建空间 → 等待同步 → 对端收到文件 → 动态中有记录 |
| MCP-3 ✅ | Hub `/mcp` + 个人访问令牌 | 1 周 | 远程智能体查询所有设备的同步进度 |
| MCP-4（OAuth 2.1 ✅） | OAuth 2.1、资源订阅、提示词模板、发布到 MCP Registry | 1–2 周 | 可以作为 Claude.ai 自定义连接器添加 |

## 6. 测试方案

- 单元测试：每个工具的参数校验、权限档位、路径安全校验。
- 契约测试：用 MCP Go SDK 的内存客户端调用全部工具，对照 JSON Schema 校验输出。
- E2E：在现有的双客户端 E2E 中新增一个步骤，通过 `ferrynest mcp` 建空间，并用 `wait_for_sync` 确认对端已经收到文件。
- 智能体实测：在 Claude Code 中走查 10 个典型指令，统计一次就成功的比例（目标 ≥ 90%）。

## 7. 实现说明（MCP-1/2）

| 组件 | 位置 |
|---|---|
| 控制端点：权限档位、白名单、每分钟 30 次写操作限流、审计 | `internal/control` |
| MCP 服务器：20 个工具、自动启动 FerryNest | `internal/mcpserver`，入口 `cmd/ferrynest/mcp.go` |
| 接入配置生成（`GET /api/mcp`） | `internal/api` |
| 设置页“智能体（MCP）”、动态中的“智能体操作” | `ui/src/views/Settings.vue`、`Activity.vue` |
| 测试 | `internal/control/control_test.go`（权限与限流）、`internal/mcpserver/mcpserver_test.go`（工具行为）、`scripts/mcpcheck` + `scripts/e2e.sh`（真实引擎端到端） |

始终拒绝的操作（任何档位）：删除空间、移除设备、断开本机、修改设置、连接或切换服务器、读取引擎凭据（`/api/advanced`）、打开本地程序。

### 语言

工具描述和返回给模型的说明文字使用英文（模型理解最稳定，再由模型用用户的语言转述）；用户能看到的内容，包括授权弹窗、文件动态中的智能体操作记录和通知，使用用户设置的界面语言。

## 8. 待决问题

1. 远程 MCP 是否进入开源版，还是作为官方托管 Hub 的增值功能？（与 ROADMAP 中的“Hub 交付形态”一起决策）
2. 是否允许智能体“移除设备”？目前的建议是不允许，由用户在界面中确认。
