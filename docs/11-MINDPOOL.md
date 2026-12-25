# 与 Mindpool（Octop 本地 AI 工作台）配合使用

> 状态：v1.x 开发中（分支 `feat/fleet`），尚未发布。本文说明 FerryNest 这一侧的接入方式；Octop / Mindpool 的设置项名称以其当前版本为准。

Mindpool 是基于开源 Octop 的本地 AI 工作台，主线是“本地客户端 + 本地工作文件夹”。FerryNest 在其中的角色是**智能体的跨电脑文件同步层**：

- 同一个工作文件夹出现在用户的几台电脑上（以及需要时的服务器、沙箱、CI 上）；
- 智能体通过 MCP 知道同步状态，能在一轮工作的前后“暂缓接收 / 恢复接收”，能等待改动同步到其它电脑；
- 两台电脑上的智能体修改同一个项目时，用写入租约轮流写，避免互相覆盖；
- **文件从不经过服务器**：只在设备之间端到端加密传输。Hub（包括企业自建的 Hub）只保存账号、设备和空间的元数据。

## 1. 把 FerryNest 注册为 Octop 的 MCP 连接器

FerryNest 客户端自带本机 MCP 服务器，用 stdio 方式运行：

| 项 | 值 |
|---|---|
| 名称 | `ferrynest` |
| 传输 | stdio |
| 命令 | FerryNest 可执行文件的完整路径（macOS：`/Applications/FerryNest.app/Contents/MacOS/FerryNest`；Linux：`ferrynest`；Windows：`FerryNest.exe` 的安装路径） |
| 参数 | `mcp` |

在 Octop 的 MCP 连接器设置中添加一个 stdio 服务器，填入上面的命令和参数即可。FerryNest 设置页「智能体（MCP）」里的“一键复制接入配置”会给出本机的准确路径（JSON 格式与 Claude Desktop 的 `mcpServers` 相同）。

```jsonc
{ "mcpServers": { "ferrynest": { "command": "/Applications/FerryNest.app/Contents/MacOS/FerryNest", "args": ["mcp"] } } }
```

权限：

- 第一次调用时 FerryNest 会弹窗请用户允许；下面的工作协议需要“可管理”档位（`hold_incoming`、`acquire_lease` 等都是管理类工具）。
- 也可以提前在「设置 → 智能体（MCP）」中选“可管理”。
- 无人值守的机器（服务器、容器）上没人能点弹窗，用 `ferrynest join <链接> --mcp manage` 在加入时直接设定，见 [12-AGENT-DEVICES.md](12-AGENT-DEVICES.md)。

## 2. 每一轮工作的协议

Mindpool 的任务通常是“智能体在工作文件夹里做一轮修改”。建议每一轮都按下面的顺序调用 FerryNest 的工具：

```
hold_incoming(space, minutes)    # 开始：其它电脑的改动先不落地，避免文件在智能体脚下变化
  … 智能体读写工作文件夹 …
release_incoming(space)          # 结束：恢复接收，期间被暂缓的远程改动此时到达
wait_for_sync(space)             # 确认本轮的修改已经到达其它电脑，再告诉用户“完成”
```

要点：

- `minutes` 最多 60，默认 15。按任务的预计时长给，留一点余量；到期会自动恢复，FerryNest 重启也会恢复，不会“卡住”。
- 暂缓期间本机的修改照常发出，只是远程改动暂不应用。如果同一个文件在两边都被改了，恢复后会产生冲突副本（`list_conflicts` / `resolve_conflict` 处理，被替换的版本进入历史版本，可以恢复）。
- 智能体出错或被中断时，也应尽量调用 `release_incoming`；没调用的话，到期自动恢复。
- 工作文件夹在空间里的路径，可以用 `locate_path` 或 `list_spaces` 查到。

## 3. 两台电脑上的智能体：写入租约

例如：笔记本上的 Mindpool 和办公室工作站上的 Mindpool 都在处理同一个项目。只靠暂缓接收，两边仍可能同时写出改动。这时在外层加写入租约：

```
acquire_lease(space, minutes, reason="整理第 3 章", holder="mindpool@laptop")
  hold_incoming → 工作 → release_incoming → wait_for_sync
release_lease(space)
```

- 一个空间同一时间只有一个租约。持有期间，其它电脑上这个空间临时变为“仅接收”，只有持有者的修改会同步出去。
- `acquire_lease` 被占用时会失败，错误里写明由谁持有、到几点为止。Mindpool 可以把它显示给用户，或者稍后重试。
- 时长 1–120 分钟，长任务在到期前再次调用 `acquire_lease` 续期。
- 用户可以在 FerryNest 界面（空间详情、Hub 网页）里“解除租约”；智能体不能解除别人的租约。
- `list_spaces` / `get_space` 的结果里会带上当前租约和暂缓状态（`fleet` 字段），Mindpool 可以在任务开始前先看一眼。

## 4. 不要同步 `.octop/` 和 `.mindpool/`

工作台在工作文件夹里保存的本机状态（会话、索引、缓存等）不应该在电脑之间同步，否则两台电脑会互相覆盖各自的状态。把它们加入空间的忽略规则：

- 界面：空间详情 → 忽略规则 → 自定义，加入两行：

```
.octop
.mindpool
```

- 或者让智能体调用 `update_ignore`，在自定义规则中加入 `.octop` 和 `.mindpool`。

忽略规则对空间的所有设备同时生效。如果项目本身是 Git 仓库，新建空间时会自动勾选“排除 Git 仓库数据”：同时在两台电脑上写同一个 `.git` 可能损坏仓库，历史请照常用 `git push` / `git pull` 管理。

## 5. 服务器、沙箱和 CI 上的智能体

让 Mindpool 的任务在服务器或容器里运行时，不要把那台机器作为普通电脑加入账号，而是生成**智能体设备链接**（客户端设备页、Hub 网页，或者 MCP 工具 `create_agent_device_link`）：

- 只同步选中的空间；默认“仅下载”，确实需要把结果同步回来时才选双向；
- 设定有效期（1 小时到 30 天），到期由 Hub 自动移除；
- 在那台机器上运行 `ferrynest join '<链接>' --root /work --mcp manage`，没有任何弹窗。

Docker、compose 边车、GitHub Actions 的写法见 [12-AGENT-DEVICES.md](12-AGENT-DEVICES.md)。

## 6. 企业部署

- 企业自建 Hub（见 [04-DEPLOY.md](04-DEPLOY.md)），员工的电脑和公司服务器都连到这个 Hub。
- Hub 只编排：账号、设备、空间成员、连接链接、租约。**文件内容从不经过 Hub**，设备之间直连；无法直连时经 Hub 中继，中继只转发端到端加密的数据。
- 智能体设备的权限由 Hub 强制限制：只能看到并同步链接里的空间，不能生成链接、邀请设备或建空间，到期自动移除。
- 每一次智能体的管理操作都会写入文件动态（标记为“由智能体执行”），用户可以在界面里看到。

## 7. 工具速查

| 工具 | 用途 | 权限 |
|---|---|---|
| `list_spaces` / `get_space` | 找到工作文件夹，查看租约与暂缓状态 | 只读 |
| `locate_path` | 某个路径属于哪个空间、其它电脑是否已同步 | 只读 |
| `wait_for_sync` | 等待改动到达其它电脑 | 只读 |
| `hold_incoming` / `release_incoming` | 一轮工作期间暂缓 / 恢复接收远程改动 | 可管理 |
| `acquire_lease` / `release_lease` | 多台电脑轮流写 | 可管理 |
| `update_ignore` | 忽略 `.octop`、`.mindpool` | 可管理 |
| `create_agent_device_link` | 给服务器、沙箱、CI 生成智能体设备链接 | 可管理 |

完整的工具说明见 [09-MCP.md](09-MCP.md)。
