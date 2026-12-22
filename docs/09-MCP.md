# MCP 接入：让 AI 智能体使用 FerryNest

> 状态（v1.4 开发版）：本机 `ferrynest mcp` 共 34 个工具，含一键授权弹窗、**按智能体授权**（第 0.1 节）、资源订阅与提示词、**智能体防护**（检查点、删除保护、`verify_sync`）、**多设备智能体**（写入租约、暂缓接收、智能体设备链接）；Hub 远程 MCP（`/mcp`）支持个人访问令牌和 OAuth 2.1，可作为 Claude.ai 自定义连接器（第 4 节）。尚未做：发布到 MCP Registry、远程 MCP 的资源订阅。

## 0. 一键授权（体验核心）

用户**不需要事先打开任何设置**：

1. 智能体第一次调用 FerryNest，或者想执行更高权限的操作时，FerryNest 会把窗口带到最前面，弹出对话框：“智能体请求查看同步状态 / 管理同步：新建同步空间「x」……”，并附上能做和不能做的说明。
2. 用户点「允许」：权限立即生效，这次调用直接继续，智能体不需要重试。点「拒绝」，或者 2 分钟内没有回应：智能体会收到明确的说明，不会反复请求。
3. **配对新电脑**：智能体调用 `join_with_link`（连接链接可以由另一台电脑上的智能体用 `create_connection_link` 生成），新电脑上弹出对话框，显示服务器名称、地址和账号，并带有“同时允许智能体管理同步”的勾选项（默认勾选）。点一次「允许」，就同时完成配对和授权。
4. 批准只能在 FerryNest 界面里完成：批准接口不在智能体控制端点的白名单上，所以智能体无法批准自己的请求。
>
> 实际实现与本文设计的差异：控制端点允许“扫描”（只重新读取磁盘）在只读档位使用，这样 `wait_for_sync` 在只读权限下也能立即发现本地改动；新增了 `invite_device` 工具；资源与提示词模板推迟到 MCP-4。

## 0.1 授权模型：每个智能体单独授权

FerryNest 认识每一个连上来的智能体，并为它单独记录权限：

| 字段 | 含义 |
|---|---|
| `name` | 显示名。令牌智能体由用户命名；其它智能体使用 MCP 握手时报告的 `clientInfo.name`（如 `claude-code`） |
| `client` | 智能体报告的名称和版本 |
| `level` | `off` / `read` / `manage`；空 = 跟随默认权限（原来的全局设置 `mcp`，升级后自动成为默认值，无需迁移） |
| `spaces` | 可以看到和操作的空间（Syncthing 文件夹 ID）；空 = 所有空间（包括以后新建的） |
| `tokenHash` | 智能体令牌的 SHA-256（只存哈希，令牌只在创建时显示一次） |
| `createdAt` / `lastSeen` | 创建和最近使用时间 |

**两种身份**

- **令牌**（强身份）：在「设置 → 智能体 → 添加智能体」创建，`ferrynest mcp --token fna_…` 或环境变量 `FERRYNEST_AGENT_TOKEN` 传入。未登记或已撤销的令牌一律拒绝（HTTP 401），所以撤销立即生效。
- **名称**（自报标签）：没有令牌时按 `clientInfo.name` 区分，第一次连接自动建档，使用默认权限。名称可以伪造，因此它只用于显示和分别记录授权，不是安全边界；需要隔离时请使用令牌。“撤销”一个按名称识别的智能体，会把它设为“关闭”而不是删除（删除后它会以默认权限重新出现）。
- 没有名称也没有令牌（旧版 `ferrynest mcp`）：使用默认权限，可以访问所有空间，和以前一样。

**检查规则**（控制端点，`internal/control`）

1. 端点先按白名单分类（`control.go` 的 `readRules` / `manageRules`）：需要只读还是可管理。
2. 再确定请求涉及哪个空间：路径 `/api/spaces/{id}/…` 里的空间；其它 GET 请求使用工具参数中的空间（`X-FerryNest-Space` 请求头，用于在受限智能体询问某个空间时直接弹窗，而不是悄悄返回过滤后的列表）。
3. 影响所有空间的端点（新建空间、迁移 Syncthing、生成“添加电脑”链接，列在 `grants.go` 的 `wideRules`）需要“所有空间”授权，或用户在弹窗中批准。
4. 返回多个空间数据的端点（`GET /api/state`、`GET /api/activity`，列在 `grants.go` 的 `responseFilters`）对受限智能体只返回它能看到的空间；`/state` 中的待批准请求也会被去掉。
5. 权限或范围不够时弹窗（见下），用户允许后这次调用直接继续。

**新增端点时只需要改一处**：在 `control.go` 的 `readRules` 或 `manageRules` 加一行；如果它影响所有空间，再加到 `wideRules`；如果它返回多个空间的数据，再在 `responseFilters` 加一个过滤函数。批准接口（`/api/approvals/…`）和智能体管理接口（`/api/agents…`）永远不能加入白名单。

**授权弹窗**会写明是哪个智能体（如“「claude-code」请求管理同步”），并让用户选择：

- 范围：**只限这个空间「x」**（默认）/ **所有空间**；新建空间时是 **只限它新建的这个空间**（默认）/ 所有空间。智能体原本能看所有空间时，默认保留“所有空间”，选单个空间会提示“会把它限制在这个空间”。
- 权限：只读 / 可管理（默认是这次请求需要的档位）。

每次修改都写入文件动态，记录是哪个智能体、哪个空间做的，并发送通知。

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
| `changes_since` | 参数 `space`、可选 `cursor`、`limit`。返回其它电脑在游标之后改动的文件（从旧到新）和新游标；第一次调用不带游标，返回最近的改动。动态只保存在内存中（每个空间最近 100 条），游标早于动态范围或 FerryNest 重启过时返回 `mayHaveMissed: true` | “我上次之后，另一台电脑改了什么？” |
| `list_checkpoints` | 某空间的检查点（可选 `all` 列出每次改动的自动记录），以及防护的副本占用、无法保护的大文件 | “有哪些可以回退的点？” |
| `diff_checkpoint` | 某个检查点之后新增、修改、删除了哪些文件（每类最多列 200 个，附总数） | 回退前先确认影响范围 |
| `verify_sync` | 比较本机与其它电脑上该空间的内容摘要，等待新鲜结果，逐台报告 `match` / `mismatch` / `pending` / `notComputed` / `offline` | “GPU 机器上的代码和我这里完全一样吗？” |

**等待**（智能体工作流的关键能力）

| 工具 | 说明 |
|---|---|
| `syncthing_folders` | 列出本机 Syncthing 中可迁移的文件夹（只读） |
| `wait_for_sync` | 参数：`space`（或 `path`）、可选 `device`、`timeoutSeconds`（默认 120，最多 1800）。触发扫描，然后阻塞，直到本机与目标设备都达到 100%。超时不算错误：返回 `synced: false, stillSyncing: true` 和“仍在同步，请再次调用”。请求带 `progressToken` 时，每 2 秒发送 `notifications/progress`（0–100，只增不减，附正在等待的电脑）。 |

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
| `create_checkpoint` | 参数：`space`、可选 `label`。在大改动前记录空间当前状态（来源记为 `agent:<客户端名>`），保留 30 天 | 非破坏 |
| `restore_checkpoint` | 参数：`space`、`checkpoint`（id 或名称）、可选 `paths`、`removeNew`（默认 false）。先记录“恢复前”检查点，再原子写回文件；`removeNew` 移走的新文件保存在“恢复前”检查点中 | 破坏性（可撤销） |

**配对**

| 工具 | 说明 |
|---|---|
| `join_with_link` | 用连接链接把**本机**加入用户账号。每次都需要用户在弹窗中点「允许」，无论当前是什么权限档位；只支持“添加电脑”链接，并且本机必须还没有连接其它服务器 |

**多设备智能体：租约、暂缓接收、智能体设备**（见 [11-MINDPOOL.md](11-MINDPOOL.md)、[12-AGENT-DEVICES.md](12-AGENT-DEVICES.md)）

| 工具 | 说明 | 档位 / 注解 |
|---|---|---|
| `acquire_lease` | 参数 `space`、可选 `minutes`（1–120，默认 30）、`reason`、`holder`。取得或续期空间的写入租约；持有期间其它电脑上该空间变为“仅接收”。被别人持有时失败，错误中写明持有者和到期时间 | 可管理；幂等 |
| `release_lease` | 释放本机持有的租约。解除别人的租约只能由用户在界面中完成 | 可管理；幂等 |
| `hold_incoming` | 参数 `space`、可选 `minutes`（1–60，默认 15）。本机暂缓应用远程改动（空间变为“仅发送”；本机为“仅下载”时改为暂停），到期或重启自动恢复 | 可管理；幂等 |
| `release_incoming` | 结束暂缓，然后建议调用 `wait_for_sync` | 可管理；幂等 |
| `create_agent_device_link` | 参数 `spaces`、可选 `mode`（`receiveonly` 默认 / `sendreceive`）、`ttl`（1h–30d，默认 24h）、`maxUses`（默认 1）、`label`。返回链接和 `ferrynest join` 命令 | 可管理；非破坏 |

`list_spaces` / `get_space` 等返回的空间信息中新增 `fleet` 字段：`lease`（持有者、设备、是否本机、原因、到期时间）、`holdIncomingUntil`、`effectiveMode`（叠加租约与暂缓后，本机实际使用的同步方式）。

**刻意不提供**：删除空间、移除设备、断开本机、修改账号与服务器设置、切换服务器，以及放行被删除保护暂停的删除、修改防护设置、删除检查点、解除别人的写入租约。这些操作影响范围大，只能由用户在界面里亲手完成。

`list_versions` 返回的每个版本带 `source`：`syncthing`（被其它电脑的改动替换）或 `guard`（智能体防护在本机改动前保存，带 `generation`）；`restore_version` 可以传 `generation` 恢复后者，不传时恢复最新的版本。`sync_status`、`list_spaces` 中的空间带 `guarded` 和 `deletesHeldForUser`；有删除被暂停时，`wait_for_sync` 立即返回并说明需要用户决定，不会空等到超时。

### 3.3 资源与提示词（已实现）

**资源**（JSON，`application/json`）

| URI | 内容 |
|---|---|
| `ferrynest://status` | 总体状态、每个空间的进度、暂停状态、冲突数，以及冲突总数 |
| `ferrynest://spaces/{id}` | 单个空间（`id` 可以是空间 ID、文件夹 ID 或名称）：本地路径、各电脑进度、失败文件、忽略规则、冲突数、最近 10 条从其它电脑收到的改动 |

两个资源都支持 `resources/subscribe`。订阅期间 `ferrynest mcp` 每 2 秒查询一次，只在**有意义的变化**时发送 `notifications/resources/updated`：空间同步完成（到达 100%）或开始同步、出现/解决冲突、暂停或恢复、失败文件数量变化、收到其它电脑的改动、成员变化。单纯的进度跳动（41% → 42%）不会通知。订阅 `ferrynest://status` 会收到所有空间的变化，订阅单个空间只收到它自己的变化。受限智能体只能看到授权范围内的空间。

**提示词**

| 名称 | 参数 | 作用 |
|---|---|---|
| `sync-project` | `path`（可选，默认当前目录） | 确认项目已在同步（必要时 `create_space`，检查忽略规则不含密钥和本机智能体文件），然后 `wait_for_sync` |
| `check-before-shutdown` | `space`（可选） | 对每个空间 `wait_for_sync` 和 `list_conflicts`，最后明确回答“现在可以关机吗” |
| `recover-file` | `path`（必填）、`when`（可选） | `locate_path` → `list_versions` → 征得用户同意后 `restore_version` |

### 3.4 安全

1. **默认关闭，按需弹窗授权**：权限不够时不会直接报错，而是弹窗请用户允许（见第 0 节）。也可以在「设置 → 智能体（MCP）」中预先设置默认档位，或为每个智能体单独设置权限和可见空间（见第 0.1 节）。
2. 控制令牌只存在于用户自己可读的文件中，端点只监听回环地址，并校验 Host 头。
3. 路径校验与界面操作完全一致；`create_space` 不能用于系统目录、用户主目录或 FerryNest 自身的数据目录。
4. 每次管理类调用都写入文件动态，标记为“由智能体执行”，界面中可以看到；同时发送桌面通知（可关闭）。
5. 没有任何工具会直接删除文件。可能覆盖内容的操作（恢复版本、处理冲突、恢复检查点）都会先保存当前文件，可以撤销；`restore_checkpoint` 的 `removeNew` 移走的文件保存在“恢复前”检查点中。
6. 限流：管理类工具每分钟最多 30 次，防止智能体陷入死循环。

### 3.5 智能体防护

**问题**：同步引擎（Syncthing）的历史版本只保存“被其它电脑的改动替换”的文件。智能体在本机覆盖、删除文件时，本机没有旧版本；一次误删会在几秒内传播到所有电脑。

**做法**（`internal/guard`、`internal/manifest`、`internal/agent/guard.go`）：

1. 智能体权限不是“关闭”时，每个空间默认开启防护（可在空间的「检查点」页逐个关闭）。开启后，FerryNest 关闭该文件夹在引擎中的文件监控和定时扫描（`fsWatcherEnabled=false`、`rescanIntervalS=0`），改为自己轮询：只看大小和修改时间，间隔 max(5 秒, 2×上次遍历耗时)。
2. 发现改动后，先把改动文件的内容存入本机的内容寻址仓库 `<配置目录>/guard/<folderID>/`，记录一个“代”（时间、来源 `auto` / `agent:<名称>` / `user` / `before-restore` / `brake`），然后才让引擎扫描这些路径。
3. **删除保护**：一批删除达到 50 个文件，或达到空间文件数的 25%（且至少 10 个）时，不让引擎扫描，整个空间暂停向外同步，并在动态、通知和弹窗中请用户选择“同步这些删除”或“恢复这些文件”。阈值可在界面调整。智能体无法放行；`sync_status`、`wait_for_sync`、`verify_sync` 都会报告暂停的删除。仅下载模式的空间不启用删除保护（本机删除本来就不会传出去）。未达到阈值的删除会先等一轮检查（5 秒起），期间没有新的删除才交给引擎；若下一轮又有删除，两批合并计算，所以一次大删除即使跨了两轮也会被拦下。持续超过 30 秒、每批都很少的删除会分批放行。等待期间被暂停时，之后继续发生的删除并入同一批，选择“恢复”时一起找回。
4. **限制**：超过 64 MB 的文件只跟踪不保存（界面和 `list_checkpoints` 中列为“无法保护”）；每个空间最多占用 5 GB；自动记录保留 7 天（最多 300 个），命名检查点保留 30 天；超出后自动清理。
5. **兜底**：防护循环出错或停止时，立即把监控交还引擎（重新开启文件监控和定时扫描）并补扫一次，同步不会悄悄停止；10 分钟后重试。存在暂停的删除时除外（不能让它们漏出去）。客户端启动时做一次完整遍历。
6. **检查点**：`create_checkpoint` / `restore_checkpoint` / `diff_checkpoint` / `list_checkpoints`，以及界面中的同名功能。恢复使用临时文件加重命名，逐个原子写回；每次恢复前都会先记录“恢复前”检查点，所以恢复本身也可以撤销。

**内容校验（`verify_sync`）**：每台电脑在空间空闲（扫描完成、无待下载）时计算内容摘要——对排序后的 `路径\0大小\0sha256` 做 sha256（与忽略规则一致，跳过 `.stfolder`、`.stversions` 和引擎临时文件），通过心跳上报 `{digest, digestAt, digestFiles}`，**从不上传文件名**。Hub 为每台设备保留最新摘要（忙碌时的心跳不会清掉它），只转发格式正确的摘要，并随设备状态转给同账号的其它电脑。`verify_sync` 请求本机重新计算，然后等待：本机摘要晚于最近一次本地改动、各台在线电脑都给出晚于该时间的结果（或结果已一致），再逐台给出结论。旧版本的客户端或 Hub 不提供这些字段时，报告为 `notComputed`，JSON 向后兼容。

### 3.6 用户如何接入（目标体验）

设置页提供“一键复制接入配置”。「设置 → 智能体 → 添加智能体」会生成令牌，并给出 Claude Code、Claude Desktop、Cursor、Codex 的现成配置（令牌只显示一次）：

```bash
# Claude Code（不带令牌：按名称识别，使用默认权限）
claude mcp add ferrynest -- ferrynest mcp
# Claude Code（带令牌）
claude mcp add ferrynest -e FERRYNEST_AGENT_TOKEN=fna_… -- ferrynest mcp
```

```toml
# Codex：~/.codex/config.toml
[mcp_servers.ferrynest]
command = "/usr/local/bin/ferrynest"
args = ["mcp"]
env = { FERRYNEST_AGENT_TOKEN = "fna_…" }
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
| 智能体 ✅ | 按智能体授权（令牌/名称、权限、空间范围）、资源订阅、提示词、进度通知、`changes_since` | — | 单元测试 + `scripts/mcpcheck` |
| 防护 ✅ | 检查点、删除保护、本机历史版本、`verify_sync` | — | 单元测试 + E2E |
| 多设备 ✅ | 智能体设备链接、写入租约、暂缓接收 | — | 单元测试 + E2E |
| MCP-4（OAuth 2.1 ✅） | OAuth 2.1 ✅；发布到 MCP Registry 待做 | — | 可以作为 Claude.ai 自定义连接器添加 |

## 6. 测试方案

- 单元测试：每个工具的参数校验、权限档位、路径安全校验。
- 契约测试：用 MCP Go SDK 的内存客户端调用全部工具，对照 JSON Schema 校验输出。
- E2E：在现有的双客户端 E2E 中新增一个步骤，通过 `ferrynest mcp` 建空间，并用 `wait_for_sync` 确认对端已经收到文件。
- 智能体实测：在 Claude Code 中走查 10 个典型指令，统计一次就成功的比例（目标 ≥ 90%）。

## 7. 实现说明（MCP-1/2）

| 组件 | 位置 |
|---|---|
| 控制端点：权限档位、白名单、每分钟 30 次写操作限流、审计 | `internal/control` |
| 按智能体授权：身份解析、空间范围、端点分类、响应过滤 | `internal/control/grants.go`、`internal/agent/agentclients.go` |
| MCP 服务器：工具、自动启动 FerryNest；智能体防护的工具在 `tools_guard.go` | `internal/mcpserver`，入口 `cmd/ferrynest/mcp.go` |
| 身份请求头、资源与订阅、提示词、`changes_since` | `internal/mcpserver/identity.go`、`resources.go`、`prompts.go`、`changes.go` |
| 设置页「智能体」列表、添加智能体、授权弹窗的范围选择 | `ui/src/components/AgentClients.vue`、`ApprovalDialog.vue` |
| 接入配置生成（`GET /api/mcp`） | `internal/api` |
| 设置页“智能体（MCP）”、动态中的“智能体操作” | `ui/src/views/Settings.vue`、`Activity.vue` |
| 测试 | `internal/control/control_test.go`（权限与限流）、`grants_test.go`（权限×范围×端点矩阵、过滤、令牌与名称、旧设置迁移、弹窗授权）、`internal/mcpserver/mcpserver_test.go` 和 `agents_test.go`（工具行为、身份请求头、资源与订阅、提示词、进度、`changes_since`）、`internal/api/agents_test.go`、`scripts/mcpcheck` + `scripts/e2e.sh`（真实引擎端到端） |

始终拒绝的操作（任何档位）：删除空间、移除设备、断开本机、修改设置、管理智能体（`/api/agents`）、回应授权请求、连接或切换服务器、读取引擎凭据（`/api/advanced`）、打开本地程序。

### 请求头（`ferrynest mcp` → 控制端点）

| 请求头 | 内容 |
|---|---|
| `X-FerryNest-Agent-Name` / `-Version` | MCP `clientInfo` 的名称和版本（URL 转义） |
| `X-FerryNest-Agent-Token` | 智能体令牌（可选） |
| `X-FerryNest-Space` | 这次工具调用涉及的空间（参数 `space` 或 `path`） |
| `X-FerryNest-Intent` | `manage`：这个工具接下来会修改内容，第一次弹窗直接请求“可管理”，避免连续两次弹窗 |
| `X-FerryNest-Action` | 修改操作的描述，写入文件动态和弹窗 |

### 语言

工具描述和返回给模型的说明文字使用英文（模型理解最稳定，再由模型用用户的语言转述）；用户能看到的内容，包括授权弹窗、文件动态中的智能体操作记录和通知，使用用户设置的界面语言。

## 8. 待决问题

1. 远程 MCP 是否进入开源版，还是作为官方托管 Hub 的增值功能？（与 ROADMAP 中的“Hub 交付形态”一起决策）
2. 是否允许智能体“移除设备”？目前的建议是不允许，由用户在界面中确认。
