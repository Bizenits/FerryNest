# 服务端（Hub）部署手册

> **只在一个局域网里使用？不需要部署服务器。** 在任意一台常开的电脑上点「让这台电脑作为主机」即可，见[使用手册](05-USER-GUIDE.md)。需要在外网、多个地点之间同步时，再按本手册部署独立的 Hub。

Hub 是一个约 8MB 的单二进制程序，负责：账号与设备管理、同步空间编排、连接链接、设备发现、中继、STUN 打洞，以及客户端下载页。**Hub 不存储、不经手任何文件内容**（中继只转发端到端加密的数据）。

资源需求：最低 1 核 / 256MB 内存。中继流量只在两台设备都无法直连时产生。

> **要从外网访问？** 放行 TCP 22080–22082 和 UDP 22083–22084，步骤见 [端口与外网映射指引](13-PORTS.md)。

## 方式一：一键脚本（推荐，Linux + systemd）

```bash
curl -fsSL https://github.com/Bizenits/FerryNest/releases/latest/download/install-hub.sh | sudo bash
```

有域名时自动配置 HTTPS（需要域名已解析到本机，并开放 80/443 端口）：

```bash
curl -fsSL https://github.com/Bizenits/FerryNest/releases/latest/download/install-hub.sh | sudo DOMAIN=sync.example.com bash
```

脚本会完成：安装二进制 → 创建 `ferrynest` 系统用户与 systemd 服务 → 下载三端客户端安装包到 `/var/lib/ferrynest-hub/downloads`（Hub 网页的“下载”按钮直接可用）→ 放行 ufw/firewalld 端口 → 打印访问地址。

## 方式二：Docker

```bash
docker run -d --name ferrynest-hub --restart unless-stopped \
  --network host -v /opt/ferrynest:/data ghcr.io/bizenits/ferrynest-hub:latest
```

或使用 `deploy/docker-compose.yml`：

```bash
cd deploy && docker compose up -d
```

> 推荐 `--network host`：中继和 STUN 需要看到客户端的真实公网地址，打洞效果最好。若必须使用端口映射，见 [端口与外网映射指引](13-PORTS.md) 第 7 节。

## 方式三：飞牛 NAS（fnOS）

发布页有两个飞牛安装包（ARM 机型选 `arm64`），在飞牛「应用中心」→ 右上角「手动安装」选择文件即可：

| 安装包 | 作用 |
|---|---|
| `FerryNest-Hub-<版本>-fnos-amd64.fpk` | **服务器**：账号、电脑和空间的管理，设备发现、中继和打洞；网页端口 22080 |
| `FerryNest-<版本>-fnos-amd64.fpk` | **客户端**：让这台 NAS 作为一台电脑加入同步，文件存在 NAS 上；管理网页端口 8385 |

两个可以只装一个，也可以都装在同一台飞牛上。

**服务器**：安装后在应用中心点「打开」，第一次打开时创建管理员账号，初始化码在应用共享文件夹 `ferrynest-hub/data` 的 `setup-code` 文件里；客户端输入 `飞牛IP:22080` 连接。数据在飞牛「文件管理」里的应用共享文件夹 `ferrynest-hub/data`，可以直接备份。从其它电脑搬过来：先在应用中心停止 FerryNest 服务器、并停掉原来的服务器，把原来 `data` 文件夹里的全部文件复制进去，再启动。账号、空间和已连接的电脑都会保留，客户端会在局域网里按服务器标识自动找到新地址。

**客户端**：安装时设置管理密码（至少 8 位），之后点「打开」用这个密码登录，输入服务器地址或粘贴连接链接加入。同步的文件默认放在应用共享文件夹 `ferrynest/sync`；要同步 NAS 上已有的文件夹，先在应用「设置」里给它授权，再在 FerryNest 里选择。修改管理密码：应用中心 → FerryNest 客户端 → 设置。客户端以 root 运行，这样能读写你授权的任何文件夹，也能接管下面的 Syncthing。

**已经装了 Syncthing 套件**：客户端会自动发现它（飞牛把它的配置放在 `/vol1/@appdata/syncthing`），和 Mac、Windows 上一样，在“从 Syncthing 迁移”里原地接管它的文件夹，文件不重新下载；接管的文件夹会在 Syncthing 里暂停，全部接管后可以在应用中心停用 Syncthing。

升级：下载新版本的 `.fpk` 再手动安装一次，数据保留。卸载时可以选择保留或删除设置；同步的文件不会被删除。

## 方式四：直接运行二进制（任何系统，含 macOS / Windows / NAS）

```bash
./ferrynest-hub --data ./data
```

> **服务器就在你日常用的 Mac / Windows 电脑上？** 不必一直开着终端窗口：在这台电脑的 FerryNest 应用里，「设置」或「服务器管理」会提示“服务器没有在这台电脑上运行”，点「在这里启动」即可。应用会自动找到原来的 `data` 文件夹，用同样的数据和端口运行服务器（账号、空间和其它电脑都不用重新设置），之后随 FerryNest 自动启动。先关掉终端里的那份再启动，两份不能同时运行。
>
> 想要一台不需要服务器的局域网，用客户端的「让这台电脑作为主机」更简单（见用户指南）。

## 首次初始化

浏览器打开 `http://<服务器IP>:22080`（或 `https://<域名>`），创建管理员账号即可。

页面会要求填写**初始化码**，这样别人先发现你的新服务器也没法抢先成为管理员。初始化码只能用一次，可以在这些地方看到：

- 一键脚本安装结束时会打印，并给出带初始化码的网址，直接打开即可；
- 启动日志：`journalctl -u ferrynest-hub`，Docker 用 `docker logs ferrynest-hub`；
- 数据目录里的 `setup-code` 文件（创建账号后自动删除）。

脚本化安装可以用环境变量 `FERRYNEST_SETUP_CODE` 预先指定（至少 8 位字母或数字）。之后：

- **自己的新电脑**：Hub 网页「添加电脑」→ 复制连接链接 → 在新电脑上打开。
- **邀请家人/同事**：「服务器管理」→「生成邀请链接」→ 发给对方，对方打开链接注册即可。
- 也可以不打开网页：直接在客户端输入服务器地址，客户端会引导你创建管理员账号。

## 端口一览

| 端口 | 协议 | 用途 | 必须 |
|---|---|---|---|
| 22080 | TCP | 网页与 API（使用域名时改为 80/443） | ✅ |
| 22081 | TCP | 设备发现 | ✅ |
| 22082 | TCP | 中继（打洞失败时兜底） | ✅ |
| 22083、22084 | UDP | STUN 打洞 | 建议 |

云服务器在安全组放行，家里或公司在路由器做映射，**内外端口号必须相同**。具体步骤、检查方法和更换端口见 [端口与外网映射指引](13-PORTS.md)。

从 1.4.0 或更早版本升级的服务器保持原来的端口（TCP 8080、8443、22067，UDP 3478、3479），不需要改任何设置。

## 配置项

所有配置都有合理默认值，通常无需设置。可用命令行参数或环境变量（systemd 方式写在 `/etc/ferrynest-hub.env`）：

| 环境变量 | 参数 | 默认 | 说明 |
|---|---|---|---|
| `FERRYNEST_DATA` | `--data` | `./data` | 数据目录 |
| `FERRYNEST_DOMAIN` | `--domain` | 无 | 自动申请 Let's Encrypt 证书的域名 |
| `FERRYNEST_BASE_PORT` | `--base-port` | `22080` | 整段更换端口：从这个数字起连续 5 个 |
| `FERRYNEST_HTTP` | `--http` | `:22080` | 网页/API 监听地址（无域名时） |
| `FERRYNEST_DISCO` | `--disco` | `:22081` | 发现服务 |
| `FERRYNEST_RELAY` | `--relay` | `:22082` | 中继服务 |
| `FERRYNEST_STUN` | `--stun` | `:22083` | STUN（同时使用 +1 端口） |
| `FERRYNEST_PUBLIC_HOST` | `--public-host` | 自动 | 客户端连接 Hub 用的域名/IP，默认取客户端访问时的地址 |
| `FERRYNEST_PUBLIC_URL` | `--public-url` | 自动 | 生成连接链接用的网址（反向代理时设置） |
| `FERRYNEST_PUBLIC_IP` | — | 自动 | 公网 IP（端口映射/NAT 后的服务器设置） |
| `FERRYNEST_SETUP_CODE` | — | 自动生成 | 第一次创建管理员账号要填的初始化码 |
| `FERRYNEST_TRUSTED_PROXIES` | — | 仅本机 | 反向代理不在本机时填它的地址或网段（逗号分隔），登录限速才能分清是谁在尝试 |
| `FERRYNEST_DOWNLOAD_BASE` | `--download-base` | 无 | 本地没有安装包时，下载按钮跳转的地址 |
| `FERRYNEST_OIDC_ISSUER` | `--oidc-issuer` | 无 | 单位账号登录（SSO）：OpenID Connect 签发者地址（https），见下文 |
| `FERRYNEST_OIDC_CLIENT_ID` | `--oidc-client-id` | 无 | SSO：在身份提供方注册的客户端 ID |
| `FERRYNEST_OIDC_CLIENT_SECRET` | `--oidc-client-secret` | 无 | SSO：客户端密钥（建议用环境变量，不要写在命令行） |
| `FERRYNEST_OIDC_ALLOWED_DOMAINS` | `--oidc-allowed-domains` | 不限 | SSO：允许登录的邮箱域名，逗号分隔，例如 `example.com,example.cn` |
| `FERRYNEST_OIDC_AUTO_CREATE` | `--oidc-auto-create` | `false` | SSO：设为 `true` 时，首次用单位账号登录自动创建 Hub 账号 |
| `FERRYNEST_OIDC_BUTTON` | `--oidc-button` | 用单位账号登录 | SSO：登录页按钮文字 |

## 放在反向代理后面（Nginx / Caddy）

只需代理网页/API（22080）；22081、22082 和 UDP 22083、22084 需直接暴露（它们使用证书钉扎，不需要也不能被代理终止 TLS）。

```nginx
server {
  server_name sync.example.com;
  location / {
    proxy_pass http://127.0.0.1:22080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;   # 登录限速按来源地址计算
    proxy_read_timeout 90s;   # 客户端使用 55 秒长轮询
    proxy_buffering off;      # 远程 MCP（/mcp）使用流式响应
  }
}
```

反向代理时请设置 `FERRYNEST_PUBLIC_URL=https://sync.example.com`：OAuth 元数据、SSO 回调地址和连接链接都以它为准。

## 单位账号登录（SSO）

Hub 网页可以用单位的身份提供方登录（任何支持 OpenID Connect 的服务，例如 Microsoft Entra ID、Google Workspace、Okta、Keycloak、Authentik）。客户端软件不受影响，仍然通过连接链接或配对码加入。

1. 在身份提供方创建一个 Web 应用（机密客户端），回调地址填 `https://<hub>/api/v1/auth/oidc/callback`，授权范围需要 `openid email profile`。
2. 在 Hub 的配置中设置 `FERRYNEST_OIDC_ISSUER`、`FERRYNEST_OIDC_CLIENT_ID`、`FERRYNEST_OIDC_CLIENT_SECRET`，按需设置允许的邮箱域名和自动创建账号，重启 Hub。
3. 登录页出现“用单位账号登录”按钮。Hub 使用授权码 + PKCE（S256）+ state + nonce，并从 userinfo 读取邮箱。

账号对应规则：

- 已绑定过的单位账号（按 `sub`）直接登录对应的 Hub 账号。
- 已有 Hub 账号的人可以先用密码登录，在「账号 → 单位账号」中点“绑定单位账号”。
- 只有身份提供方标记为**已验证**的邮箱才会用来匹配已有账号或检查允许的域名。
- 开启自动创建时，新单位账号会得到一个以邮箱前缀命名的普通账号；关闭时，没有对应账号的人会看到“请联系管理员”。

### 只允许单位账号登录

管理员可以在「服务器管理 → 访问控制」中勾选“只允许用单位账号登录（关闭密码登录）”。为了防止把自己锁在外面，管理员必须先用单位账号登录过（已绑定）才能勾选。之后密码登录和密码注册都会被拒绝。

**恢复方法**（身份提供方故障或配置错误时）：先停止 Hub，然后在服务器上执行（一键脚本安装的 Hub 以 `ferrynest` 用户运行，命令也用这个用户执行，以免数据文件属主变成 root）：

```bash
sudo systemctl stop ferrynest-hub
# 重新打开密码登录
sudo -u ferrynest /usr/local/bin/ferrynest-hub --data /var/lib/ferrynest-hub --enable-password-login
# 如果也忘了密码：为某个用户生成新的随机密码并打印出来
sudo -u ferrynest /usr/local/bin/ferrynest-hub --data /var/lib/ferrynest-hub --reset-password admin
sudo systemctl start ferrynest-hub
```

命令执行完立即退出。Docker 部署：`docker stop ferrynest-hub && docker run --rm -v /opt/ferrynest:/data ghcr.io/bizenits/ferrynest-hub:latest --enable-password-login`，然后 `docker start ferrynest-hub`（数据目录按你的部署调整）。

## 新电脑需要管理员批准

管理员可以在「服务器管理 → 访问控制」中勾选“新电脑需要管理员批准”。开启后，**普通用户**新连接的电脑处于“等待批准”状态：

- 不会收到任何空间，不会被加入其它电脑的信任列表，发现服务、中继和 STUN 也不为它服务；
- 客户端显示“等待管理员批准”，批准后自动开始同步，无需任何操作；
- 管理员在「服务器管理 → 等待批准的电脑」中批准或拒绝；拒绝等同于移除这台电脑（不会删除它上面的文件）。

管理员自己的电脑不需要批准；开启前已经连接的电脑不受影响。

## 客户端安装包

Hub 网页的下载按钮会从数据目录下的 `downloads/` 中寻找安装包（`*.dmg`、`*setup*.exe`、`*.tar.gz`、`*.deb`）。一键脚本会自动下载；手动部署时把发布页的安装包放进去即可。

## 备份与迁移

全部状态都在数据目录中：

- `hub.json`：账号、设备、空间（JSON，便于审计）
- `hub-cert.pem` / `hub-key.pem`：Hub 身份证书。**请务必一起备份**，更换证书会导致所有客户端需要重新连接。

迁移：停止服务 → 复制数据目录到新服务器 → 启动 → 更新 DNS。

## 无界面客户端（服务器 / NAS 作为同步节点）

```bash
ferrynest --headless --join https://sync.example.com/j/XXXXXXXX
```

管理界面地址会打印在日志中（仅监听 127.0.0.1，远程使用 `ssh -L 8385:127.0.0.1:8385 服务器` 访问）。

## 安全说明

- 文件内容：设备之间 TLS 端到端加密，Hub 与中继无法解密。
- 发现服务：只接受已注册设备的地址公告，也只返回已注册设备的地址。
- 中继：需要口令，只为已注册设备服务。
- 移除设备：立即吊销其令牌，其它设备自动解除信任，发现与中继同时拒绝该设备。
- 密码使用 bcrypt 存储；设备令牌、访问令牌和 OAuth 令牌只保存哈希。
- 远程 MCP（`/mcp`）只提供账号级信息（电脑、空间、同步进度），看不到文件名和文件内容，也没有删除类工具，详见 [09-MCP.md](09-MCP.md) §4。
- **公网部署请使用域名 + HTTPS**（`DOMAIN=...` 或反向代理），否则登录密码会以明文传输。
