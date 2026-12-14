# 更新日志

## [未发布]

### 变更
- **产品更名为 FoldFerry · 摆渡**（原名 OpenSync）：程序名 `foldferry` / `foldferry-hub`、安装包、界面、托盘、链接协议 `foldferry://`、Docker 镜像 `foldferry-hub`、环境变量 `FOLDFERRY_*`。
- 兼容旧版：`opensync://` 链接仍然可用；旧配置目录（`OpenSync`）首次启动时自动迁移；`OPENSYNC_*` 环境变量继续有效；旧版客户端可以连接新服务器，新客户端也可以连接旧服务器。
- 公测期间全部功能免费，介绍页与发布文案相应调整。

## [1.2.0] - 2026-12-14

### 新增
- **从 Syncthing 一键迁移**：自动找到本机已有的 Syncthing 配置，把选中的文件夹原地变成 OpenSync 空间（文件不移动、不重新下载，原有忽略规则保留）。
  - 迁移时自动暂停旧 Syncthing 中对应的文件夹，避免两个程序同时处理同一批文件。旧 Syncthing 正在运行时通过它的接口暂停，没在运行时修改它的配置文件（并保留备份）。
  - 多台电脑之间会识别出“同一个文件夹”：其它电脑不会另外下载一份，而是一键接管本机已有的文件夹，两边内容自动合并。
  - 会提示哪些旧设备（例如手机）迁移后将不再同步。
  - 智能体工具新增 `syncthing_folders`、`migrate_from_syncthing`。

## [1.1.0] - 2026-12-12

### 新增
- **AI 智能体接入（MCP）**：`opensync mcp` 子命令（stdio），可以接入 Claude Code、Claude Desktop、Cursor 等工具。
  - 9 个只读工具：`sync_status`、`list_spaces`、`get_space`、`list_devices`、`recent_activity`、`list_versions`、`list_conflicts`、`locate_path`、`wait_for_sync`。
  - 11 个管理工具：`create_space`、`join_space`、`leave_space`、`pause_space`、`resume_space`、`rescan`、`invite_device`、`update_ignore`、`restore_version`、`resolve_conflict`、`create_connection_link`。
  - 权限档位（关闭 / 只读 / 可管理，默认关闭）、白名单、写操作限流、文件动态审计与通知。
  - OpenSync 没有运行时自动在后台启动。
  - 设置页新增“智能体（MCP）”，可以一键复制 Claude Code 和 Claude Desktop 的接入配置。
- **一键授权**：智能体权限不够时不再直接报错，而是弹窗请用户“允许 / 拒绝”，允许后立即继续；用户不需要事先去设置里开启。
- **智能体配对新电脑**：新增 `join_with_link` 工具，弹窗显示服务器和账号，点一次「允许」即可完成配对和授权。
- **多语言**：客户端、托盘菜单、通知、错误提示和服务器网页都支持简体中文、繁體中文、English；默认跟随系统语言，可以随时切换；其它语言显示英文。
- 已打开连接页时，点击 `opensync://` 链接也会自动连接；开启智能体权限后直接显示接入配置。

### 变更
- 命令行参数和日志改为英文；MCP 工具返回给模型的文字改为英文。

## [1.0.1] - 2026-12-12

### 修复
- 发布流程：修复 macOS 打包脚本使用相对路径导致 zip 写到系统根目录而失败的问题（Linux 打包脚本做了同样的加固）。

### 文档
- 新增 API 参考、MCP 智能体接入规划、故障排查、安全说明。

## [1.0.0] - 2026-12-11

首个版本。

### 服务端 Hub
- 账号、设备、同步空间编排；连接链接（一个链接加入一台电脑）；邀请注册；管理后台；客户端下载页。
- 内置 Syncthing 兼容的全局发现、中继（带口令）和双端口 STUN；只服务已注册设备。
- 单二进制、JSON 存储、可选 Let's Encrypt 自动证书；提供一键安装脚本与 Docker 镜像。

### 客户端
- macOS / Windows / Linux 桌面版（Wails v3，免 CGO）：窗口、托盘状态图标、拖入文件夹、开机自启、通知、`opensync://` 链接唤起、单实例。
- 无界面模式（`--headless`），适合服务器和 NAS；Linux 缺少图形运行库时自动降级为无界面模式。
- 网盘式界面：同步空间、进度与速度、设备在线状态与连接方式、文件动态。
- 自动识别项目类型并排除依赖目录；忽略规则在所有设备上统一生效。
- 历史版本（默认 30 天）与恢复；冲突中心（保留当前 / 用对方的 / 都保留）。
- 双向同步、仅上传、仅下载三种同步方式。

### 已知限制
- 安装包未签名（macOS 需要右键打开；Windows 会触发 SmartScreen 提示）。
- 仅提供中文界面。
