# API 参考

FerryNest 有两套 HTTP API：

| | Hub API | 客户端本地 API |
|---|---|---|
| 谁提供 | `ferrynest-hub`（服务端） | 每台电脑上的 FerryNest 客户端 |
| 地址 | `http(s)://<hub>/api/v1` | 桌面版：进程内（无端口）；无界面版：`http://127.0.0.1:8385/api` |
| 作用域 | 账号级元数据：设备、空间、成员、连接链接 | 本机：同步状态、本地路径、历史版本、冲突、设置 |
| 认证 | `Authorization: Bearer <令牌>` 或网页会话 Cookie | 无界面版：Cookie `ferrynest=<headless-token>` |
| 能否读写文件内容 | 否（Hub 永远不接触文件） | 否（只管理同步，文件请直接读写磁盘） |

所有响应都是 JSON。出错时返回 `{"error": "面向用户的提示"}`（语言由请求头 `Accept-Language` 决定：简体中文、繁體中文或英文，其它语言回退为英文），并附带相应的 HTTP 状态码（400 参数错误、401 未登录或设备已被移除、403 无权限、404 不存在、409 冲突）。

> 稳定性：v1 期间这两套 API 可能调整；对外承诺稳定的接口将是 MCP 工具层（见 [09-MCP.md](09-MCP.md)）。

---

## 一、Hub API

### 公开接口（无需认证）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/hub/info` | `{product:"ferrynest-hub", name, version, needsSetup, setupCode, registration, hubId}`。`setupCode` 为真时，初始化需要初始化码 |
| GET | `/auth/challenge` | `{challenge}`，5 分钟内用一次，用来证明设备身份（见下） |
| POST | `/setup` | 首次初始化管理员。`{username, password, code, device?}` → `LoginResponse`；`code` 是初始化码，不对时返回 403；已初始化时返回 409。局域网主机不接受这个接口 |
| POST | `/auth/register` | `{username, password, invite?, device?}` → `LoginResponse`。注册策略为 `invite` 时必须带有效邀请码 |
| POST | `/auth/login` | `{username, password, device?}` → `LoginResponse`；同一来源地址对同一账号连续失败 5 次后暂停，返回 429 |
| POST | `/join` | **连接链接加入**。`{code, device}` → `LoginResponse` |
| GET | `/links/{code}` | 连接链接信息 `{valid, username, hubName, expiresAt}` |
| GET | `/invites/{code}` | 邀请信息 `{valid, invitedBy, hubName}` |
| GET | `/downloads` | 可下载的客户端 `{mac|windows|linux: {file?, size?, url}}` |
| GET | `/download/{os}` | （不在 `/api/v1` 下）下载安装包，`os` 为 `mac`、`windows`、`linux` |

`device`（`DeviceInfo`）：`{deviceId: "<Syncthing 设备 ID>", name, platform, version}`。带 `device` 时返回**设备令牌**（长期有效，移除设备即失效）；不带时返回 30 天有效的网页会话令牌，并同时写入 Cookie。

`device.proof`（1.4 起）：`{challenge, cert, sig}`，用设备证书的私钥对 `ferrynest:device-proof/1`、Hub ID、`challenge`、设备 ID 签名，证明这台电脑确实拥有该设备 ID。没有证明时仍可加入，但不能把已属于其它账号的设备 ID 移过来（返回 409）。

`LoginResponse`：`{token, user: {id, username, isAdmin}, device?: DeviceView, hubId}`

### 账号与设备（需认证）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/me` | 当前用户与设备 |
| POST | `/auth/logout` | 注销网页会话 |
| POST | `/account/password` | `{old, new}`，新密码至少 10 位。其它网页会话、未用的连接链接、配对码和智能体设备链接随之失效 |
| POST | `/links` | 生成连接链接 `{code, url, expiresAt}`（7 天、最多 20 台设备） |
| PATCH | `/devices/{id\|me}` | `{name?, autoJoin?}` |
| DELETE | `/devices/{id\|me}` | 移除设备：吊销令牌、从所有空间移除、发现与中继拒绝该设备 |
| POST | `/heartbeat` | 仅设备令牌可用。`{status: DeviceStatus, platform, version}` → `{devices: [DeviceView]}` |
| POST | `/trust` | 仅设备令牌可用。上传本机证书、加入时接受的电脑名单，以及对其它电脑的确认：`{cert, peers?, vouches?: [{device, by, at, folders?, until?, sig}]}`。Hub 只保存和转发，签名由各台电脑自己验证 |

### 期望状态（客户端编排的核心）

`GET /state?rev=<上次的rev>&wait=<秒，最多55>`

长轮询：当账号数据的修订号 `rev` 与传入值不同时立即返回，否则最多等待 `wait` 秒。

```jsonc
{
  "rev": 42,
  "hubName": "我的同步", "hubId": "XXXXXXX-…",
  "user": {"id": "…", "username": "ceo", "isAdmin": true},
  "me": DeviceView,                       // 仅设备令牌
  "devices": [DeviceView],
  "spaces": [{
    "id": "…", "folderId": "os-abcde-fghjk", "name": "website",
    "ignore": {"templates": ["node"], "custom": "*.log"},
    "versioningDays": 30,
    "members": [{"deviceId": "<设备行ID>", "status": "joined|invited", "mode": "sendreceive|sendonly|receiveonly"}]
  }],
  "network": {
    "discovery": ["https://hub:8443/v2/?id=<HubID>"],
    "relays": ["relay://hub:22067/?id=<HubID>&token=…"],
    "stun": ["hub:3478"],
    "allowPublic": false
  }
}
```

`DeviceView`：`{id, deviceId, name, platform, clientVersion, online, lastSeen, autoJoin, isMe, status: DeviceStatus}`

`DeviceStatus`：`{spaces: {<folderId>: {state, completion, globalBytes, needBytes, globalFiles, errors}}, connections: {<deviceId>: "lan|wan|relay"}, upRate, downRate}`

### 空间

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/spaces` | `{name, ignore?, versioningDays?, devices?: ["*"] 或设备ID列表, mode?}`。调用设备自动成为已加入成员，其余所选设备为“受邀” |
| PATCH | `/spaces/{id}` | `{name?, ignore?, versioningDays?}` |
| DELETE | `/spaces/{id}` | 删除空间（各设备停止同步，文件保留） |
| PUT | `/spaces/{id}/members/{dev\|me}` | `{status: "invited"|"joined", mode?}`。只有设备自己能把自己设为 `joined` |
| DELETE | `/spaces/{id}/members/{dev\|me}` | 移出空间 |

### 管理员

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/admin/overview` | 用户、邀请、设置、运行统计（在线设备、中继会话与流量、STUN 请求数）、网络地址 |
| POST | `/admin/invites` | `{note?}` → `{code, url, expiresAt}`（7 天） |
| PATCH | `/admin/settings` | `{hubName?, registration?: "invite"|"open"|"closed", allowPublic?}` |
| DELETE | `/admin/users/{id}` | 删除用户及其设备、空间记录 |

### Syncthing 协议端口

这些端口供同步引擎使用，不属于 HTTP API：

- `:8443` 全局发现 v3：`POST /v2/` 公告（需要客户端证书），`GET /v2/?device=<ID>` 查询。
- `:22067` 中继协议：与官方 strelaysrv 兼容，需要口令。
- `:3478/:3479` UDP STUN。

---

## 二、客户端本地 API

前缀 `/api`。无界面模式下，启动日志会打印 `http://127.0.0.1:8385/?token=…`，访问一次后即获得 Cookie。只接受回环地址的 Host 头，以防 DNS 重绑定攻击。

### 状态

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/state` | 完整界面状态（见下） |
| GET | `/activity?folder=<folderId>` | 最近 100 条文件动态 `{time, folderId, space, path, action: add|update|delete, dir: up|down, error?}` |
| GET | `/templates` | 忽略模板列表 `{id, name, description, patterns}` |
| GET | `/advanced` | 设备 ID、配置目录、引擎原生界面地址与凭据、引擎日志 |

`/state` 的主要字段：

```jsonc
{
  "app": {"version", "engineVersion", "mode": "gui|headless", "platform", "os"},
  "connected": true, "revoked": false,
  "account": {"hubUrl", "hubName", "username", "isAdmin"},
  "me": {"rowId", "deviceId", "name", "autoJoin"},
  "hubOnline": true, "engine": {"running": true},
  "overall": {"state": "synced|syncing|paused|error|offline|setup|revoked|starting", "text", "upRate", "downRate", "needBytes"},
  "spaces": [{
    "id", "folderId", "name", "membership": "joined|invited|none", "mode", "localPath", "paused",
    "state": "synced|syncing|scanning|paused|error|waiting|starting|notHere",
    "progress", "globalBytes", "globalFiles", "needBytes", "needFiles", "localChanged",
    "errors": [{"path", "error"}], "ignore", "versioningDays",
    "members": [{"deviceRowId", "name", "isMe", "online", "connected", "status", "mode", "completion", "state"}]
  }],
  "devices": [{"id", "deviceId", "name", "platform", "isMe", "online", "lastSeen", "connected", "connection": "lan|wan|relay", "address", "version", "spaces"}],
  "settings": {"syncRoot", "maxSendKbps", "maxRecvKbps", "notifications", "autostart", "closeToTray", "listenPort"}
}
```

### 连接

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/connect` | `{link}`：连接链接、邀请链接、`ferrynest://` 或服务器地址。连接链接会一步完成，返回 `{done: true}`；否则返回 `{step: "setup"|"login"|"register", hubUrl, hubName, invite?}` |
| POST | `/connect/account` | `{step, hubUrl, username, password, invite?}` |
| POST | `/logout` | 断开本机（从账号移除，本地文件保留） |
| POST | `/link` | 生成连接链接 |
| GET | `/clipboard-link` | 剪贴板中的连接链接（仅桌面版） |

### 空间

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/inspect` | `{path}` → `{path, name, templates: [自动识别], warning?, error?}` |
| POST | `/spaces` | `{path, name?, templates?, custom?, devices?, mode?}` 新建空间 |
| POST | `/spaces/{id}/join` | `{path?}` 在本机同步（缺省放到默认位置） |
| POST | `/spaces/{id}/leave` | 本机停止同步 |
| PATCH | `/spaces/{id}` | `{name?, ignore?, versioningDays?, mode?, paused?}` |
| DELETE | `/spaces/{id}` | 删除空间 |
| POST | `/spaces/{id}/scan` | 立即扫描本地改动 |
| POST | `/spaces/{id}/fix-local` | 仅下载：还原本地改动；仅上传：以本机为准覆盖 |
| PUT / DELETE | `/spaces/{id}/members/{dev}` | 邀请 / 移除其它设备 |
| GET | `/spaces/{id}/versions` | 历史版本 `[{path, versions: [{versionTime, modTime, size}], latest, deleted}]` |
| POST | `/spaces/{id}/restore` | `{path, versionTime}` |
| GET | `/spaces/{id}/conflicts` | 冲突文件 `[{path, original, size, modTime, originalExists, device, …}]` |
| POST | `/spaces/{id}/conflicts` | `{path, keep: "original"|"conflict"|"both"}`，被替换的文件会进入历史版本 |

### 其它

| 方法 | 路径 | 说明 |
|---|---|---|
| PATCH | `/devices/{id\|me}` | `{name?, autoJoin?}` |
| DELETE | `/devices/{id}` | 移除设备（对本机等同断开） |
| PATCH | `/settings` | `{syncRoot?, maxSendKbps?, maxRecvKbps?, notifications?, autostart?, closeToTray?, deviceName?}` |
| GET | `/fs?path=` | 浏览文件夹（无界面模式的选择器） |
| POST | `/pick-folder` | 弹出系统文件夹选择框（仅桌面版） |
| GET | `/drop` | 取出拖入窗口的文件夹路径 |
| POST | `/open` | `{spaceId?, path?, url?}` 用系统应用打开 |
| GET | `/legacy` | 本机已有 Syncthing 的文件夹 `{found, configDir, running, pending, folders: [{id, label, path, mode, exists, sharedWith, spaceId?, spaceName?, migrated, problem?}]}` |
| POST | `/legacy/migrate` | `{ids, pauseOld}` 迁移选中的文件夹，返回每个文件夹的结果 `[{id, label, ok, action: created/joined, error?}]` |
| GET | `/mcp` | 智能体接入配置 `{level, command, args, claudeCode, claudeDesktop}` |
| POST | `/approvals/{id}` | 回应智能体的授权请求 `{approve, grantManage, level?, scope?}`。`level`（`read`/`manage`）和 `scope`（`space`/`new`/`all`，须是请求中 `scopes` 之一）只用于已识别的智能体，空则采用请求的默认值。待处理的请求在 `/state` 的 `approvals` 字段中，新增 `agentId`、`agentName`、`spaceId`（文件夹 ID）、`spaceName`、`scopes`、`scope`（预选）、`narrows`。**此接口只对界面开放**，不在智能体控制端点的白名单上 |
| GET | `/agents` | 智能体列表 `{defaultLevel, clients: [{id, name, client, level, effectiveLevel, spaces: [{folderId, name}], byToken, createdAt, lastSeen}]}`；`level` 为空表示使用默认权限，`spaces` 为空表示所有空间 |
| POST | `/agents` | 添加令牌智能体 `{name, level: "read"|"manage", spaces: [空间 ID]}`，返回 `{client, token, setup: {claudeCode, claudeCodeArg, claudeDesktop, cursor, codex, env}}`。令牌只返回这一次，本机只保存其 SHA-256 |
| PATCH | `/agents/{id}` | `{level?: ""|"off"|"read"|"manage", spaces?: [空间 ID]}`（空数组 = 所有空间） |
| DELETE | `/agents/{id}` | 撤销：令牌智能体被删除（令牌立即失效）；按名称识别的智能体改为“关闭” |

### 智能体控制端点

客户端运行时会在 `127.0.0.1` 的随机端口开放控制端点，地址和令牌写在 `<配置目录>/control.json`（权限 0600），供 `ferrynest mcp` 使用。请求需要带 `Authorization: Bearer <token>`。它暴露的是上面本地 API 的一个**白名单子集**，并且受「设置 → 智能体（MCP）」中的权限档位约束：

| 档位 | 允许 |
|---|---|
| 关闭（默认） | `GET /api/control/ping`；其它请求会触发授权弹窗，用户允许后自动升级权限并继续 |
| 只读 | `GET /state`、`/activity`、`/templates`、`/spaces/{id}/versions`、`/spaces/{id}/conflicts`；`POST /inspect`、`/spaces/{id}/scan` |
| 可管理 | 另外允许：新建空间、`PATCH /spaces/{id}`、加入/离开、恢复版本、处理冲突、邀请设备、生成连接链接 |

此外，`POST /api/agent/join {link}`（智能体配对）在任何档位都可以调用，但每次都必须由用户在弹窗中确认。

**按智能体授权**：上表的档位是**默认权限**。请求带 `X-FerryNest-Agent-Token`（令牌）或 `X-FerryNest-Agent-Name`（MCP 客户端名称）时，使用该智能体自己的权限和空间范围（见 `docs/09-MCP.md` 第 0.1 节）：

- 未登记或已撤销的令牌：`401`。
- `/api/spaces/{id}/…` 只能访问范围内的空间，范围外的空间先弹窗；不存在的空间对受限智能体返回 `404`（不泄露存在与否）。
- 新建空间、迁移 Syncthing、生成“添加电脑”链接需要“所有空间”授权或弹窗批准；批准“只限它新建的这个空间”时，新空间自动加入该智能体的范围。
- `GET /api/state` 和 `GET /api/activity` 对受限智能体只返回范围内的空间（`/state` 的 `approvals` 总是为空）。
- `GET /api/control/ping` 返回 `{level, version, lang, agent, allSpaces}`。
- 文件动态中智能体的操作带有 `agent`（智能体名称）和 `folderId`。

可管理档位下的修改每分钟最多 30 次；每次修改都写入文件动态（`dir: "agent"`，`agent` 为智能体名称，描述取自 `X-FerryNest-Action` 请求头），并发送通知。

## 三、v1.3 新增

### Hub

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/v1/pair/codes` | （需认证）为当前账号生成 6 位配对码，10 分钟有效 |
| GET | `/api/v1/pair/codes/{code}` | （需认证）查询配对码状态：`waiting` / `used`（含 `deviceName`）/ `expired` |
| POST | `/api/v1/pair/start` | 配对第一步：`{msg, device}`，返回 `{session, hubId, candidates:[{msg, confirm}]}` |
| POST | `/api/v1/pair/finish` | 配对第二步：`{session, index, confirm}`，成功后返回与登录相同的结果 |

`GET /api/v1/hub/info` 新增 `lan` 字段；心跳中的 `status.endpoints` 是设备可直连的地址：`[{kind, label, addr}]`。

### 客户端本地 API

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/lan/hosts` | 搜索局域网中的主机 |
| POST / DELETE | `/api/lan/host` | 让这台电脑作为主机 / 停止 |
| POST | `/api/pair` | `{hubUrl, hubPin, code}` 用配对码加入 |
| POST | `/api/pair-code`、GET `/api/pair-code/{code}` | 生成配对码 / 查询是否已被使用 |
| POST | `/api/new-devices/{id}/confirm` | 确认一台新电脑，`id` 来自 `/api/state` 的 `newDevices`；智能体不能调用 |
| GET | `/api/setup/suggest?id=&name=` | 某个空间的默认存放位置 |
| POST | `/api/setup` | `{spaces:[{id, sync, path}], autoJoin}` 提交首次选择 |
| POST | `/api/setup/skip` | 全部使用默认位置 |
| POST | `/api/spaces/{id}/relocate` | `{path, move}` 更改本机位置 |
| GET/POST/PATCH/DELETE | `/api/admin/...` | 转发到 Hub 的 `/api/v1/admin/...`（仅管理员） |

`GET /api/state` 新增：`health`、`network`、`lan`、`setupPending`。
- `overall` 新增 `eta`、`history`、`issues`。
- 空间新增 `rate`、`eta`、`diskFree`、`diskTotal`、`conflicts`、`moving`、`moveError`。
- 设备新增 `spaceIds`、`invited`、`upRate`、`downRate`、`paths`、`pathLabel`、`latencyMs`。

这些新接口不对 AI 智能体开放（控制端点使用白名单）。

## 四、智能体防护与内容校验

### 客户端本地 API

| 方法 | 路径 | 说明 | 智能体档位 |
|---|---|---|---|
| GET | `/api/spaces/{id}/checkpoints[?all=1]` | 检查点列表（新的在前）`[{id, time, label?, origin, files, bytes, added, modified, deleted, unprotected, checkpoint}]`；`all=1` 时包含每次改动的自动记录 | 只读 |
| POST | `/api/spaces/{id}/checkpoints` | `{label?, agent?}` 记录当前状态；`agent` 为发起的智能体名称（来源记为 `agent:<名称>`，否则为 `user`） | 可管理 |
| GET | `/api/spaces/{id}/checkpoints/{cp}/diff` | `{checkpoint, added, modified, deleted}`（`cp` 为 id、唯一前缀或名称） | 只读 |
| POST | `/api/spaces/{id}/checkpoints/{cp}/restore` | `{paths?, removeNew?}` → `{generation, beforeRestore, restored, removed, skipped:[{path, reason}]}`；`reason`：`not-stored`（超过大小上限）、`current-not-stored`、`type-conflict`、`error` | 可管理 |
| DELETE | `/api/spaces/{id}/checkpoints/{cp}` | 删除命名检查点 | 仅界面 |
| PATCH | `/api/spaces/{id}/guard` | `{enabled?, brake?: {files, percent, min}}` 开关防护、调整删除保护阈值 | 仅界面 |
| POST | `/api/spaces/{id}/guard/hold` | `{choice: "sync"\|"restore"}` 处理被暂停的删除 | 仅界面 |
| GET | `/api/spaces/{id}/verify` | 请求重新计算本机摘要，返回 `{space, lastLocalChange, held, heldCount?, local: DigestView, peers: [DigestView]}`；`DigestView = {device, thisDevice, online, state, digest?, computedAt?, files}` | 只读 |

其它变化：

- `GET /api/state` 中的空间新增 `guard`：`{enabled, active, failed?, ready, held, holdSince?, holdCount?, holdTotal?, holdSample?, storageBytes, quota, maxFileSize, files, unprotected, unprotectedSample?, generations, checkpoints, lastPoll, lastChange, error?, brake}`。
- `approvals` 中新增 `kind: "brake"` 的请求：`{folderId, space, count, total, sample}`，`expiresAt` 为零值（一直等到用户回答）。`POST /api/approvals/{id}` 的 `approve: true` 表示同步这些删除，`false` 表示恢复这些文件。
- `GET /api/spaces/{id}/versions` 的版本新增 `source`（`syncthing` / `guard`）和 `generation`；`POST /api/spaces/{id}/restore` 可以传 `{path, generation}` 恢复防护保存的版本。

### Hub

心跳 `status.spaces[folderId]` 新增可选字段 `digest`（64 位小写十六进制）、`digestAt`、`digestFiles`。Hub 保留每台设备每个空间最新的有效摘要：后续心跳不带摘要时沿用旧值，格式不正确的值直接丢弃。这些字段随 `GET /state` 中的设备状态转给同账号的其它设备。旧客户端不发送、旧 Hub 不保存，均不影响其它字段。

## 五、多设备智能体（智能体设备、写入租约、暂缓接收）

说明见 [12-AGENT-DEVICES.md](12-AGENT-DEVICES.md)。

### Hub

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/v1/agent-links` | `{spaces: [空间ID或名称], mode?: "receiveonly"|"sendreceive", ttl?: "1h"…"30d", linkTtl?, maxUses?: 1–100, label?}` → `{code, url, label, spaces, spaceNames, mode, ttlSeconds, maxUses, uses, expiresAt, command}`。`ttl` 是设备加入后的有效期（默认 24h），`expiresAt` 是链接本身的到期时间（默认 24 小时） |
| GET | `/api/v1/agent-links` | 当前账号仍可使用的智能体设备链接 `{links: [...]}` |
| DELETE | `/api/v1/agent-links/{code}` | 撤销链接（已加入的设备不受影响，需要另外移除） |
| POST | `/api/v1/spaces/{id}/lease` | `{minutes?: 1–120（默认 30）, reason?, holder?}` 取得或续期写入租约 → `{deviceId, deviceName, holder, reason, acquiredAt, expiresAt}`。只有已加入且不是“仅下载”的设备可以持有；被其它设备持有时返回 409 |
| PATCH | `/api/v1/spaces/{id}/lease` | `{minutes?}` 续期本设备持有的租约 |
| DELETE | `/api/v1/spaces/{id}/lease` | 释放本设备持有的租约 |
| POST | `/api/v1/spaces/{id}/lease/break` | 解除任何人的租约：空间所有者（网页会话或其完整设备）或管理员；智能体设备不能调用 |

- `GET /api/v1/links/{code}` 对智能体设备链接返回 `agent: {spaces, mode, ttlSeconds, label}`；用这种链接登录得到的设备带有 `agent: {linkCode, label, spaces, mode, expiresAt}`，并出现在 `/state` 的设备列表中。
- 空间新增 `lease` 字段（没有租约时省略）。
- **智能体设备令牌只能调用**：`GET /me`、`GET /state`、`POST /heartbeat`、`POST /auth/logout`、修改或移除自己（`/devices/{自己}`）、在自己范围内的空间里加入或退出自己（`/spaces/{id}/members/me`）、租约的取得 / 续期 / 释放。其它请求返回 403；范围外的空间返回 404；它看到的 `/state` 和心跳结果只包含范围内的空间和相关设备。任何人都不能把智能体设备加入范围外的空间，也不能把“仅下载”的智能体设备改成其它方式。
- 到期的智能体设备、过期的租约和用完的链接由 Hub 每 15 秒清理一次；设备的租约不会长于设备自身的有效期。

### 客户端本地 API

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/spaces/{id}/lease` | `{minutes?, reason?, holder?}` 取得或续期租约（转发到 Hub） |
| DELETE | `/api/spaces/{id}/lease` | 释放本机的租约 |
| POST | `/api/spaces/{id}/lease/break` | 解除别人的租约。**只对界面开放**，不在智能体控制端点的白名单上 |
| POST | `/api/spaces/{id}/hold` | `{minutes?: 1–60（默认 15）}` 暂缓接收 → `{ok, until}`。只保存在内存中，到期或重启即恢复 |
| DELETE | `/api/spaces/{id}/hold` | 恢复接收 |
| POST | `/api/agent-links` | 与 Hub 的同名接口参数相同（空间可用 ID、文件夹 ID 或名称） |

`GET /api/state` 新增：
- 空间的 `fleet: {lease?, leaseMine, holdUntil?, effectiveMode, heldPaused?}`。`effectiveMode` 由唯一的函数 `effectiveFolderType` 决定：别人持有有效租约 ⇒ `receiveonly`；否则本机暂缓接收 ⇒ `sendonly`（本机为“仅下载”时保持 `receiveonly` 并暂停）；否则为本机的成员同步方式。
- 设备与 `me` 的 `agent` 字段（智能体设备的范围与到期时间）。

智能体控制端点（可管理档位）新增允许：`POST`/`DELETE /api/spaces/{id}/lease`、`POST`/`DELETE /api/spaces/{id}/hold`、`POST /api/agent-links`。

## 六、Hub：访问令牌、远程 MCP、OAuth、单位账号登录与设备准入

### 访问令牌与审计（需认证）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/tokens` | `{tokens:[{id, name, prefix, scope, createdAt, expiresAt?, lastUsed?}], apps:[{id, name, redirectHost, scope, createdAt, lastUsed?}]}`：自己的个人访问令牌和已授权的 OAuth 应用 |
| POST | `/api/v1/tokens` | `{name, scope:"read"\|"manage", days:7\|30\|90\|0}`（0 = 永不过期），返回 `{token, info}`；`token`（`fnp_…`）只返回这一次，Hub 只保存 SHA-256 哈希；每人最多 50 个 |
| DELETE | `/api/v1/tokens/{id}` | 吊销令牌 |
| DELETE | `/api/v1/apps/{id}` | 撤销对某个应用的授权（连同它的访问令牌和刷新令牌） |
| GET | `/api/v1/audit` | `{entries:[{time, actor, via:"pat"\|"oauth", tool, detail, error?}]}`：智能体通过 `/mcp` 执行的管理操作 |

### 远程 MCP

| 方法 | 路径 | 说明 |
|---|---|---|
| POST/GET/DELETE | `/mcp` | MCP Streamable HTTP。`Authorization: Bearer <fnp_… 或 fna_…>`；网页登录令牌和设备令牌不能用。缺少或无效时返回 401 和 `WWW-Authenticate: Bearer resource_metadata="<hub>/.well-known/oauth-protected-resource/mcp"`。工具见 [09-MCP.md](09-MCP.md) §4 |

### OAuth 2.1 授权服务器

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/.well-known/oauth-protected-resource`、`/.well-known/oauth-protected-resource/mcp` | RFC 9728：`resource` = `<hub>/mcp`，`authorization_servers` = `[<hub>]` |
| GET | `/.well-known/oauth-authorization-server` | RFC 8414 元数据；只支持 `code` + PKCE `S256`、公共客户端（`token_endpoint_auth_method: none`） |
| POST | `/oauth/register` | RFC 7591 动态注册：`{client_name, redirect_uris}`，回调地址必须是 https 或回环地址上的 http，不能带 `#` |
| GET | `/oauth/authorize` | 校验参数后显示 Hub 网页的登录页和授权页；`scope` 为 `read` 或 `read manage` |
| GET | `/api/v1/oauth/request?<authorize 参数>` | （网页会话）授权页用：`{clientName, redirectHost, scope, manageAllowed, username}` |
| POST | `/api/v1/oauth/consent` | （网页会话，仅同源 JSON）`{query, approve, manage}`，返回 `{redirect}`（带 `code` 或 `error=access_denied`） |
| POST | `/oauth/token` | `grant_type=authorization_code`（必须带 `code_verifier`）或 `refresh_token`；访问令牌（`fna_`）1 小时，刷新令牌（`fnr_`）30 天，每次刷新都轮换，旧刷新令牌再次出现时整个授权作废 |
| POST | `/oauth/revoke` | RFC 7009：吊销访问令牌或刷新令牌（刷新令牌连同整个授权） |

### 单位账号登录（OIDC）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/auth/methods` | 公开：`{password, sso, ssoButton}`，登录页据此显示按钮或隐藏密码表单 |
| GET | `/api/v1/auth/oidc/start?next=/…` | 跳转到身份提供方（授权码 + PKCE S256 + state + nonce）；`link=1` 表示把单位账号绑定到当前登录的账号 |
| GET | `/api/v1/auth/oidc/callback` | 身份提供方回调；成功后设置网页会话并跳转到 `next`，失败时跳转到 `/?sso_error=failed\|denied\|domain\|nouser` |

密码登录被关闭时，`POST /api/v1/auth/login` 和 `POST /api/v1/auth/register` 返回 403。

### 管理员

| 方法 | 路径 | 说明 |
|---|---|---|
| GET / PATCH | `/api/v1/admin/access` | `{requireApproval, disablePasswordLogin, ssoConfigured, ssoIssuer}`；只有配置了 SSO 且当前管理员已绑定单位账号时才能关闭密码登录 |
| GET | `/api/v1/admin/devices/pending` | `{devices:[{id, name, platform, username, createdAt, lastSeen, online}]}` |
| POST | `/api/v1/admin/devices/{id}/approve` | 批准：这台电脑收到该用户的所有空间邀请，开始同步 |
| POST | `/api/v1/admin/devices/{id}/reject` | 拒绝：等同于移除这台电脑 |
| GET | `/api/v1/admin/tokens` | 所有人的访问令牌和已授权应用：`{tokens:[{id, name, username, type:"pat"\|"app", prefix, scope, lastUsed?}]}` |
| DELETE | `/api/v1/admin/tokens/{id}` | 吊销任意令牌或应用授权 |

### 等待批准的电脑

开启“新电脑需要管理员批准”后，普通用户新注册的电脑带 `pending: true`：

- 它只能调用 `GET /api/v1/state`、`POST /api/v1/heartbeat`、`GET /api/v1/me`、`POST /api/v1/auth/logout`，其它接口返回 403。
- `GET /api/v1/state` 返回 `pending: true`，`devices` 只有它自己，`spaces` 为空，`network` 中的发现、中继、STUN 列表为空；发现服务和中继也拒绝它。
- 同账号其它电脑的 `state` 和心跳结果里看不到它，`PUT` 空间成员时返回 409。
- 客户端本地 API：`GET /api/state` 的 `overall.state` 为 `pending`，`overall.text` 为“等待管理员批准”。

## 七、服务器断开时的诊断与在客户端里运行服务器

### 客户端本地 API

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/hub/diagnose` | `{kind, host, port, local, canHost, detail, lanHost, hosted}`；`kind` 为 `ok` / `refused`（能连上那台电脑但服务器没运行）/ `timeout`（电脑关机、睡眠、换了 IP 或不在同一网络）/ `dns` / `no-network` / `error`；`local` 表示服务器地址就是这台电脑；`canHost` 表示可以由本客户端运行它 |
| GET | `/api/hub/server-data` | 在这台电脑上找到的服务器数据文件夹（含 `hub.json`）：`[{path, hubId, name, users, modified, ours}]`，`ours` 表示正是当前连接的服务器，排在最前 |
| POST | `/api/hub/pick-server-data` | 打开系统文件夹选择框，返回 `{path}` |
| POST | `/api/hub/host` | `{dir}`：用该数据文件夹在本客户端里运行服务器（端口沿用当前服务器地址的端口，默认 8080/8443/22067/3478），并记住它，随客户端启动；端口被占用时返回错误 |
| DELETE | `/api/hub/host` | 停止运行并不再随客户端启动 |

`GET /api/state` 新增 `hosted: {dataDir?, running, port?, error?}`。

### 局域网应答

`ferrynest-hub` 默认在 UDP 21029 上应答局域网查询（`product: "ferrynest-hub"`、`hubId`、`port`、`scheme`），只应答来自局域网地址（私有、链路本地、本机及 100.64.0.0/10）的查询；客户端在服务器地址失效时按 `hubId` 找到新地址并核对 `/api/v1/hub/info` 后切换。`--no-lan-beacon` 或 `FERRYNEST_NO_LAN_BEACON=true` 关闭。新电脑引导页的“局域网中的主机”列表仍只显示客户端内的局域网主机。
