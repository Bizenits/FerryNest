# 智能体设备：沙箱、容器、CI 与服务器

> 状态：v1.x 开发中（分支 `feat/fleet`），尚未发布。

**智能体设备**是用“智能体设备链接”加入账号的电脑、容器或 CI 运行器。和普通的“添加电脑”相比，它：

| | 普通电脑（“添加电脑”链接） | 智能体设备（智能体设备链接） |
|---|---|---|
| 能看到的空间 | 账号下全部空间 | 只有创建链接时选中的空间 |
| 同步方式 | 用户在每台电脑上选择 | 固定：**仅下载**（默认）或双向 |
| 首次选择空间 | 弹出“选择要同步的空间” | 跳过，直接同步链接里的空间 |
| 能否被加入其它空间 | 能 | 不能（Hub 拒绝） |
| 有效期 | 一直有效，直到手动移除 | 1 小时到 30 天，**到期由 Hub 自动移除**（与手动移除设备的效果相同：令牌作废，其它设备不再信任它，发现与中继拒绝它） |
| 加入方式 | 打开链接，界面里确认 | `ferrynest join <链接>`，**没有任何弹窗**（客户端生成的链接） |

文件仍然只在设备之间端到端加密传输，**不经过 Hub**；Hub 只保存账号、设备和空间的元数据。

## 1. 生成智能体设备链接

三种方式，结果相同：

- **Hub 网页**：登录后首页的「智能体设备链接」卡片。
- **客户端**：设备页的「智能体设备链接」按钮。
- **智能体自己**（本机 MCP，需要“可管理”权限）：调用 `create_agent_device_link`。

在客户端里或由本机智能体生成的链接，末尾带有一段只给新设备用的密钥（`#k=…`，不会发给 Hub），用它加入的设备**已经预先确认**，你的其它电脑直接和它同步。请复制完整的链接，并像密码一样保管。在 Hub 网页上生成的链接没有这段密钥，设备加入后需要你在一台已连接的电脑上点一次确认。

可选参数：

| 参数 | 说明 | 默认 |
|---|---|---|
| 空间 | 允许同步的空间（至少一个） | — |
| 同步方式 | `receiveonly`（仅下载：智能体的修改不会同步出去）或 `sendreceive`（双向） | `receiveonly` |
| 设备有效期 | 加入以后多久自动移除，1 小时到 30 天（如 `2h`、`7d`） | 24 小时 |
| 可加入的设备数 | 同一个链接最多能加入几台设备（1–100） | 1 |
| 备注 | 显示在设备列表里，如 `ci`、`sandbox` | — |

链接本身 24 小时内可用，用完次数或过期后作废。设备列表会给智能体设备加上“智能体设备”标记和“到期自动移除”的时间。

## 2. `ferrynest join`

```bash
ferrynest join '<智能体设备链接>' [--root DIR] [--name NAME] [--mcp read|manage] [--exit] [--json]
```

| 选项 | 说明 |
|---|---|
| `--root DIR` | 空间放在哪个目录下（默认：FerryNest 文件夹） |
| `--name NAME` | 在其它电脑上显示的设备名（默认：主机名） |
| `--mcp off\|read\|manage` | 本机智能体（`ferrynest mcp`）的权限。容器里没有人能点“允许”，所以由运维在这里直接设定；默认不改 |
| `--exit` | 加入并建好本地文件夹后就退出（默认：留在前台持续同步，相当于 `--headless`） |
| `--json` | 以 JSON 打印加入结果 |
| `--wait 90s` | 最多等多久让各空间在本地建好，再打印结果 |
| `--config-dir DIR` | 配置目录（也可以用环境变量 `FERRYNEST_HOME`） |
| `--allow-full-account` | 也接受普通“添加电脑”链接（见下） |

- 链接也可以放在环境变量 `FERRYNEST_JOIN_LINK` 里，适合 CI 的密钥。
- 运行命令本身就是运维的明确操作，所以**不弹出确认**。
- **默认拒绝普通“添加电脑”链接**（退出码 2）：普通链接让这台机器访问账号下的全部空间，不适合放进沙箱或 CI。确有需要时加 `--allow-full-account`。被拒绝时不会修改本机的任何设置。
- 加入成功后打印加入了什么，例如：

```
FerryNest: joined 我的服务器 (https://hub.example.com) as "runner", account alice
  agent device: receiveonly, removed automatically at 2026-12-22T10:00:00+08:00
  space "demo" → /sync/demo (receiveonly)
```

- 已经加入过的设备（例如容器重启后保留了配置卷）不会再消耗链接，直接继续同步，输出为 `already joined`。
- 也可以用旧的启动方式：`ferrynest --headless --join '<链接>'`，规则相同（同样拒绝普通链接，除非加 `--allow-full-account`）。

退出码：`0` 成功；`1` 加入失败（链接无效或过期、网络等，原因会打印出来）；`2` 用法错误或拒绝普通链接。

## 3. Docker

仓库提供 `deploy/Dockerfile.client`：无界面客户端 + 未修改的 Syncthing 同步引擎（构建时按官方校验和下载），以非 root 用户（uid 1000）运行，两个卷：

| 卷 | 内容 |
|---|---|
| `/sync` | 空间的文件（`--root /sync`） |
| `/config` | 设备身份、令牌、同步引擎配置。**保留这个卷**，容器重启后才能沿用同一台设备，而不会再次消耗链接 |

```bash
docker build -f deploy/Dockerfile.client -t ferrynest-client .
docker run -d --name fn --restart unless-stopped \
  -v fn-sync:/sync -v fn-config:/config \
  ferrynest-client '<智能体设备链接>' --name sandbox-1
```

- 链接也可以用 `-e FERRYNEST_JOIN_LINK=...` 传入。
- 同步端口固定为 `22000`（`FERRYNEST_LISTEN_PORT`）。不映射端口也能用：连不上时走 Hub 中继；需要直连时加 `-p 22000:22000/tcp -p 22000:22000/udp`，或使用 `--network host`。
- 健康检查：客户端运行后会在 `/config/control.json` 写出本机控制端点信息。

### docker compose：给智能体容器加一个同步“边车”

智能体容器与 FerryNest 边车共享同一个卷，智能体只管读写 `/work`：

```yaml
services:
  ferrynest:
    build: { context: ., dockerfile: deploy/Dockerfile.client }
    command: ["--name", "agent-sandbox", "--mcp", "manage"]
    environment:
      FERRYNEST_JOIN_LINK: ${FERRYNEST_JOIN_LINK}
    volumes:
      - work:/sync
      - fn-config:/config
    restart: unless-stopped

  agent:
    image: your-agent-image
    volumes:
      - work:/work          # 空间在 /work/<空间名>
    depends_on: [ferrynest]

volumes:
  work:
  fn-config:
```

注意两个容器的文件属主：边车以 uid 1000 运行，智能体容器写入的文件也应该是 uid 1000 可读写的。

**在边车里使用 MCP**：控制端点只监听容器内部的回环地址，所以 `ferrynest mcp` 必须在边车容器里运行。智能体（或宿主机上的 Claude Code）可以把 MCP 命令配置成：

```bash
docker exec -i fn ferrynest mcp
```

边车需要用 `--mcp read` 或 `--mcp manage` 启动，否则所有调用都会等待一个没人能点的授权弹窗，然后被拒绝。

## 4. GitHub Actions

在仓库的 Secrets 里保存一个智能体设备链接（例如 `FERRYNEST_LINK`，建议“仅下载”、有效期 30 天、可加入设备数按并发数设置），然后：

```yaml
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - name: FerryNest
        env:
          FERRYNEST_JOIN_LINK: ${{ secrets.FERRYNEST_LINK }}
          FERRYNEST_HOME: ${{ runner.temp }}/ferrynest
        run: |
          # 安装方式按你的发布渠道调整：需要 ferrynest 与同目录下的 syncthing
          ferrynest join --root "$RUNNER_TEMP/sync" --name "ci-$GITHUB_RUN_ID" > "$RUNNER_TEMP/fn.out" 2>&1 &
          for i in $(seq 1 60); do grep -q "joined" "$RUNNER_TEMP/fn.out" && break; sleep 2; done
          cat "$RUNNER_TEMP/fn.out"
          # 等待同步完成：无界面客户端的本地 API（只监听 127.0.0.1）
          tok=$(cat "$FERRYNEST_HOME/headless-token")
          for i in $(seq 1 150); do
            curl -s -b "ferrynest=$tok" http://127.0.0.1:8385/api/state | grep -q '"overall":{"state":"synced"' && break
            sleep 2
          done
      - run: ls "$RUNNER_TEMP/sync"
```

说明：

- 每次运行都是一台新设备，会消耗链接的一次使用次数；设备在链接设定的有效期后由 Hub 自动移除。并发多的仓库请把“可加入的设备数”设大，或者每次运行前用 Hub API 生成新链接。
- `"state":"synced"` 在刚加入、还没发现远端文件的瞬间也可能出现。更稳妥的办法是等待某个已知文件出现，或者在运行器上用 `ferrynest mcp` 的 `wait_for_sync`。
- GitHub 托管的运行器一般无法直连你的电脑，流量会走 Hub 中继（端到端加密）。

## 5. 多台机器上的智能体轮流写：写入租约与暂缓接收

- **写入租约**（每个空间最多一个）：持有租约的设备可以写，其它设备上这个空间临时变为“仅接收”，所以只有持有者的修改会同步出去。时长 1–120 分钟，可以续期；到期自动失效（智能体设备的租约不会超过它自身的有效期）。MCP：`acquire_lease` / `release_lease`。用户可以在界面上“解除租约”，智能体不能解除别人的租约。
- **暂缓接收**（只影响本机，1–60 分钟）：智能体工作期间，本机的这个空间变为“仅发送”，远程改动先不落地，本机的修改照常发出；到期或 FerryNest 重启时自动恢复。MCP：`hold_incoming` / `release_incoming`。如果本机对这个空间本来就是“仅下载”，暂缓期间改为暂停这个空间。
- 两者同时存在时，“别人持有租约 ⇒ 仅接收”优先。完整规则见 `internal/agent/fleet.go` 中的 `effectiveFolderType`。

推荐的一轮工作：`hold_incoming` → 修改文件 → `release_incoming` → `wait_for_sync`。两台电脑上的智能体会同时修改同一个项目时，再加上租约：`acquire_lease` → 上面这一轮 → `release_lease`。

## 6. 安全说明

- **最小授权**：优先使用“仅下载”；只给智能体真正需要的空间；有效期尽量短。沙箱里的智能体被攻破时，仅下载的设备不能把修改同步回你的电脑。
- **把链接当作密码**：在链接有效期内、使用次数用完前，拿到链接的人都可以加入。放进 CI Secrets，不要写进代码或日志。不再需要时可以用 Hub API `DELETE /api/v1/agent-links/{code}` 撤销（界面里暂时没有撤销按钮）；已经加入的设备在设备列表里移除。
- **设备自动过期**：Hub 每 15 秒检查一次，过期的智能体设备会被移除，其它设备随即不再与它同步。也可以随时在设备列表里手动移除。
- **智能体设备的权限受 Hub 限制**：它只能读取自己范围内的空间和相关设备，不能生成连接链接、邀请设备、建空间或修改其它设备；有人想把它加入范围外的空间，或者把“仅下载”的它改成双向，Hub 都会拒绝。
- **普通链接默认被拒绝**：`ferrynest join` 不接受“添加电脑”链接，除非显式加 `--allow-full-account`。
- **`--mcp manage` 要谨慎**：它让本机的智能体无需确认就能管理同步（新建空间、恢复版本等，仍然受白名单、限流和审计约束，并且不能解除别人的租约）。只在确实需要智能体管理同步的环境里使用。
- **文件不经过服务器**：Hub 只编排；中继只转发端到端加密的数据。
