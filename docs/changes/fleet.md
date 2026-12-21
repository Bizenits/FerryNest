# feat/fleet：无人值守的智能体设备、写入租约、暂缓接收、Mindpool 接入

## 用户可见的变化

- **智能体设备链接**：在 Hub 网页首页、客户端设备页，或通过 MCP 工具 `create_agent_device_link` 生成。用它加入的设备只同步选中的空间，同步方式固定（默认“仅下载”，可选双向），有效期 1 小时到 30 天，到期由 Hub 自动移除；不能被加入其它空间，跳过首次“选择空间”。设备列表中标出“智能体设备”和自动移除的时间。
- **`ferrynest join <链接>`**：无弹窗加入，支持 `--root`、`--name`、`--mcp read|manage`、`--exit`、`--json`，链接也可以放在 `FERRYNEST_JOIN_LINK`。默认拒绝普通“添加电脑”链接（退出码 2），需要时加 `--allow-full-account`；被拒绝时不改本机设置。加入后打印加入的空间、路径和同步方式。`ferrynest --headless --join` 遵循相同规则。
- **Docker 客户端镜像** `deploy/Dockerfile.client`：无界面客户端 + 未修改的 Syncthing 引擎，非 root，卷 `/sync`、`/config`，同步端口 22000。
- **写入租约**：每个空间同一时间最多一个，1–120 分钟可续期；持有期间其它电脑上该空间只接收。MCP `acquire_lease` / `release_lease`；空间列表与详情显示租约徽标，用户可以“解除租约”（智能体不能）。
- **暂缓接收**：MCP `hold_incoming` / `release_incoming`（1–60 分钟），本机暂不应用远程改动，本机修改照常发出；到期和重启自动恢复。界面显示徽标，可“立即恢复”。
- 本机实际同步方式由唯一的 `effectiveFolderType` 决定（成员方式 → 别人持有租约则仅接收 → 暂缓则仅发送），同步编排统一使用它。
- 新文档：`docs/11-MINDPOOL.md`（与 Mindpool / Octop 配合）、`docs/12-AGENT-DEVICES.md`（Docker、compose 边车、GitHub Actions、安全说明）；`docs/08-API.md`、`docs/09-MCP.md` 补充了新接口和新工具。

## 限制

- 界面里还没有“撤销智能体设备链接”的按钮，只能用 Hub API `DELETE /api/v1/agent-links/{code}`，或等链接过期 / 用完。
- 租约是“协作约定”：由各客户端执行（把文件夹切为仅接收），Hub 不检查文件内容；离线的电脑在重新连上 Hub 之前不知道有新租约。
- 暂缓接收只保存在内存中，FerryNest 重启即恢复（这是有意的，避免永久卡住）。
- 本机为“仅下载”的空间不能持有租约；暂缓接收时改为暂停整个空间。
- 智能体设备过期由 Hub 每 15 秒检查一次，可能有最多约 15 秒的延迟。
- Docker 镜像构建时需要从 GitHub 下载 Syncthing；仓库为私有期间没有发布现成镜像。
