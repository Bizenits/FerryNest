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
| GET | `/hub/info` | `{product:"ferrynest-hub", name, version, needsSetup, registration, hubId}` |
| POST | `/setup` | 首次初始化管理员。`{username, password, device?}` → `LoginResponse`；已初始化时返回 409 |
| POST | `/auth/register` | `{username, password, invite?, device?}` → `LoginResponse`。注册策略为 `invite` 时必须带有效邀请码 |
| POST | `/auth/login` | `{username, password, device?}` → `LoginResponse` |
| POST | `/join` | **连接链接加入**。`{code, device}` → `LoginResponse` |
| GET | `/links/{code}` | 连接链接信息 `{valid, username, hubName, expiresAt}` |
| GET | `/invites/{code}` | 邀请信息 `{valid, invitedBy, hubName}` |
| GET | `/downloads` | 可下载的客户端 `{mac|windows|linux: {file?, size?, url}}` |
| GET | `/download/{os}` | （不在 `/api/v1` 下）下载安装包，`os` 为 `mac`、`windows`、`linux` |

`device`（`DeviceInfo`）：`{deviceId: "<Syncthing 设备 ID>", name, platform, version}`。带 `device` 时返回**设备令牌**（长期有效，移除设备即失效）；不带时返回 30 天有效的网页会话令牌，并同时写入 Cookie。

`LoginResponse`：`{token, user: {id, username, isAdmin}, device?: DeviceView, hubId}`

### 账号与设备（需认证）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/me` | 当前用户与设备 |
| POST | `/auth/logout` | 注销网页会话 |
| POST | `/account/password` | `{old, new}` |
| POST | `/links` | 生成连接链接 `{code, url, expiresAt}`（7 天、最多 20 台设备） |
| PATCH | `/devices/{id\|me}` | `{name?, autoJoin?}` |
| DELETE | `/devices/{id\|me}` | 移除设备：吊销令牌、从所有空间移除、发现与中继拒绝该设备 |
| POST | `/heartbeat` | 仅设备令牌可用。`{status: DeviceStatus, platform, version}` → `{devices: [DeviceView]}` |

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
| POST | `/approvals/{id}` | 回应智能体的授权请求 `{approve, grantManage}`。待处理的请求在 `/state` 的 `approvals` 字段中。**此接口只对界面开放**，不在智能体控制端点的白名单上 |

### 智能体控制端点

客户端运行时会在 `127.0.0.1` 的随机端口开放控制端点，地址和令牌写在 `<配置目录>/control.json`（权限 0600），供 `ferrynest mcp` 使用。请求需要带 `Authorization: Bearer <token>`。它暴露的是上面本地 API 的一个**白名单子集**，并且受「设置 → 智能体（MCP）」中的权限档位约束：

| 档位 | 允许 |
|---|---|
| 关闭（默认） | `GET /api/control/ping`；其它请求会触发授权弹窗，用户允许后自动升级权限并继续 |
| 只读 | `GET /state`、`/activity`、`/templates`、`/spaces/{id}/versions`、`/spaces/{id}/conflicts`；`POST /inspect`、`/spaces/{id}/scan` |
| 可管理 | 另外允许：新建空间、`PATCH /spaces/{id}`、加入/离开、恢复版本、处理冲突、邀请设备、生成连接链接 |

此外，`POST /api/agent/join {link}`（智能体配对）在任何档位都可以调用，但每次都必须由用户在弹窗中确认。

可管理档位下的修改每分钟最多 30 次；每次修改都写入文件动态（`dir: "agent"`，描述取自 `X-FerryNest-Action` 请求头），并发送通知。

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
| GET | `/api/setup/suggest?name=` | 某个空间的默认存放位置 |
| POST | `/api/setup` | `{spaces:[{id, sync, path}], autoJoin}` 提交首次选择 |
| POST | `/api/setup/skip` | 全部使用默认位置 |
| POST | `/api/spaces/{id}/relocate` | `{path, move}` 更改本机位置 |
| GET/POST/PATCH/DELETE | `/api/admin/...` | 转发到 Hub 的 `/api/v1/admin/...`（仅管理员） |

`GET /api/state` 新增：`health`、`network`、`lan`、`setupPending`。
- `overall` 新增 `eta`、`history`、`issues`。
- 空间新增 `rate`、`eta`、`diskFree`、`diskTotal`、`conflicts`、`moving`、`moveError`。
- 设备新增 `spaceIds`、`invited`、`upRate`、`downRate`、`paths`、`pathLabel`、`latencyMs`。

这些新接口不对 AI 智能体开放（控制端点使用白名单）。

## 四、Hub：访问令牌、远程 MCP、OAuth、单位账号登录与设备准入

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
