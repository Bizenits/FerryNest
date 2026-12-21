# 服务端（Hub）部署手册

> **只在一个局域网里使用？不需要部署服务器。** 在任意一台常开的电脑上点「让这台电脑作为主机」即可，见[使用手册](05-USER-GUIDE.md)。需要在外网、多个地点之间同步时，再按本手册部署独立的 Hub。

Hub 是一个约 8MB 的单二进制程序，负责：账号与设备管理、同步空间编排、连接链接、设备发现、中继、STUN 打洞，以及客户端下载页。**Hub 不存储、不经手任何文件内容**（中继只转发端到端加密的数据）。

资源需求：最低 1 核 / 256MB 内存。中继流量只在两台设备都无法直连时产生。

> ⚠️ 当前仓库为**私有**仓库：一键脚本与 Docker 镜像都需要先登录 GitHub 才能下载。仓库公开前，请使用“方式三”手动上传二进制文件，并把客户端安装包放入 `data/downloads/`。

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

> 推荐 `--network host`：中继和 STUN 需要看到客户端的真实公网地址，打洞效果最好。若必须使用端口映射，请映射 `8080/tcp 8443/tcp 22067/tcp 3478/udp 3479/udp`，并设置 `FERRYNEST_PUBLIC_IP=<服务器公网IP>`。

## 方式三：直接运行二进制（任何系统，含 macOS / Windows / NAS）

```bash
./ferrynest-hub --data ./data
```

## 首次初始化

浏览器打开 `http://<服务器IP>:8080`（或 `https://<域名>`），创建管理员账号即可。之后：

- **自己的新电脑**：Hub 网页「添加电脑」→ 复制连接链接 → 在新电脑上打开。
- **邀请家人/同事**：「服务器管理」→「生成邀请链接」→ 发给对方，对方打开链接注册即可。
- 也可以不打开网页：直接在客户端输入服务器地址，客户端会引导你创建管理员账号。

## 端口一览

| 端口 | 协议 | 用途 | 必须 |
|---|---|---|---|
| 8080 | TCP | 网页与 API（使用域名时改为 80/443） | ✅ |
| 8443 | TCP | 设备发现 | ✅ |
| 22067 | TCP | 中继（打洞失败时兜底） | 强烈建议 |
| 3478、3479 | UDP | STUN 打洞 | 建议 |

**云服务器请在安全组中放行以上端口。**

## 配置项

所有配置都有合理默认值，通常无需设置。可用命令行参数或环境变量（systemd 方式写在 `/etc/ferrynest-hub.env`）：

| 环境变量 | 参数 | 默认 | 说明 |
|---|---|---|---|
| `FERRYNEST_DATA` | `--data` | `./data` | 数据目录 |
| `FERRYNEST_DOMAIN` | `--domain` | 无 | 自动申请 Let's Encrypt 证书的域名 |
| `FERRYNEST_HTTP` | `--http` | `:8080` | 网页/API 监听地址（无域名时） |
| `FERRYNEST_DISCO` | `--disco` | `:8443` | 发现服务 |
| `FERRYNEST_RELAY` | `--relay` | `:22067` | 中继服务 |
| `FERRYNEST_STUN` | `--stun` | `:3478` | STUN（同时使用 +1 端口） |
| `FERRYNEST_PUBLIC_HOST` | `--public-host` | 自动 | 客户端连接 Hub 用的域名/IP，默认取客户端访问时的地址 |
| `FERRYNEST_PUBLIC_URL` | `--public-url` | 自动 | 生成连接链接用的网址（反向代理时设置） |
| `FERRYNEST_PUBLIC_IP` | — | 自动 | 公网 IP（端口映射/NAT 后的服务器设置） |
| `FERRYNEST_DOWNLOAD_BASE` | `--download-base` | 无 | 本地没有安装包时，下载按钮跳转的地址 |

## 放在反向代理后面（Nginx / Caddy）

只需代理网页/API（8080）；8443、22067、3478/udp 需直接暴露（它们使用证书钉扎，不需要也不能被代理终止 TLS）。

```nginx
server {
  server_name sync.example.com;
  location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_read_timeout 90s;   # 客户端使用 55 秒长轮询
  }
}
```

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
- 密码使用 bcrypt 存储；设备令牌只保存哈希。
- **公网部署请使用域名 + HTTPS**（`DOMAIN=...` 或反向代理），否则登录密码会以明文传输。
