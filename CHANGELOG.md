# Changelog

All notable changes to **Teldeck** are documented in this file.

## [2.2.2] - 2026-12-25

### Fixed
- 飞牛 fnOS 桌面图标点击打开方式调整为在飞牛桌面窗口内直接内嵌打开（`"type": "iframe"`，保留 `"allUsers": true` 与 `"noDisplay": false` 桌面图标可见性），并在安装向导预填飞牛 HTTPS 桌面默认 `frame-ancestor` 示例以便开箱内嵌运行并调用飞牛原生目录授权选择器。

## [2.2.1] - 2026-12-25

### Fixed
- 修复飞牛 fnOS 安装 `.fpk` 后桌面未自动显示快捷图标的问题（在 `app/ui/config` 中启用 `"allUsers": true`、`"noDisplay": false` 与独立标签页 `"type": "url"` 跳转，并移除 `manifest` 中非网关应用的 `micro_app = true` 标记，避免桌面图标被系统隐藏或内嵌 CSP 拦截）。

## [2.2.0] - 2026-12-24

### Added
- **媒体检索新增一键「过滤已下载」与「对话多选勾选筛选」（飞牛 Web / Windows / Android 三端同步）**:
  - 媒体检索工具栏新增一键「过滤已下载」开关（`downloaded=false`），点击即刷新并自动隐藏已完成下载的媒体条目；所有已下载媒体展示醒目的 `✓ 已下载` 标记。
  - 媒体检索新增「对话多选勾选器」，支持勾选任意一个、多个或全部对话联合检索（`GET /api/accounts/{account}/media?chats=...` 与 `GET /api/remote/media?chats=...`），结果条目自动标注 `💬 所属对话标题`，支持一键「全选当前未下载」与跨对话批量新建下载（`POST /api/accounts/{account}/downloads`）。
- **对话浏览新增「消息筛选 + 多选勾选批量下载」（飞牛 Web / Windows / Android 三端同步）**:
  - 对话浏览消息流顶部新增「只看含媒体」「过滤已下载」、关键词实时搜索与「勾选本页未下载」快捷按钮（`GET .../chats/{chat}/messages?media_only=true&downloaded=false&q=...`）。
  - Windows 与 Android 原生端对话浏览消息流补齐媒体消息复选框与一键批量新建下载流程。

## [2.1.4] - 2026-12-23

### Fixed
- 强化飞牛 fnOS 原位升级启动脚本自愈能力（自动校准 `0600`/`0700` 凭据权限、双二进制名回退、非空 `TRIM_DATA_SHARE_PATHS` 下的安全回退下载目录以及共享目录 ACL `EPERM` 容错），消除原位覆盖升级后的启动失败风险。

## [2.1.3] - 2026-12-23

### Added
- **免申请 API 凭据 · 开箱一键扫码 / 手机号登录（Windows / Android / Web / 飞牛 fnOS 全端同步）**:
  - 内置开源桌面客户端默认 MTProto `API ID / API Hash`（支持通过环境变量 `TELDECK_DEFAULT_API_ID` / `TELDECK_DEFAULT_API_HASH` 或界面折叠的「高级选项：自定义 API ID / Hash（可选）」按需覆盖），用户打开软件无需前往 `my.telegram.org` 申请开发者凭据即可直接一键扫码或输入手机号收验证码登录。
  - `StartQR` 与 `StartPhone` 支持首次登录自动初始化默认 `primary` 账号；设备连接标识更新为 `Teldeck (<platform>) 2.1.3`。
  - Windows 与 Android 原生端新增白底高对比二维码渲染框、扫码/2FA(`password_required`) 实时状态自动监听、连接异常即时反馈与一键退出登录按钮。

### Fixed
- 修复 Windows 目录句柄只读 `Sync()` (`FlushFileBuffers`) 导致的 `ERROR_ACCESS_DENIED`（应用级代理持久化与删除日志同步）及客户端严格 JSON 字段对齐（`v2.1.1`–`v2.1.2`）。

## [2.1.0] - 2026-12-22

### Added
- **Pure Native Windows Desktop Client (`clients/windows/`, .NET 8 WPF)**:
  - Self-contained single-file `Teldeck-Windows-x64.exe` with embedded Go core engine (`-H windowsgui` + Win32 Job Object lifecycle protection) and zero WebView dependency.
  - Native Windows 10/11 `OpenFolderDialog` supporting arbitrary drive (`C:\`, `D:\`, `E:\`, etc.) and folder selection, Windows Explorer file reveal (`explorer.exe /select`), dark immersive titlebar, right-click task context menu, and system tray mode.
  - Built-in remote host toggle (`--remote-listen`) + 1-click pairing code generator so Android phones can pair directly with Windows PCs, alongside remote client mode to control fnOS NAS nodes.
- **Pure Native Android Mobile Client (`clients/android/`, Android SDK 34)**:
  - Native Android UI (`Teldeck-Android-arm64.apk`) embedding the static `arm64-v8a` Go download engine (`libteldeck_engine.so`) with ForegroundService background persistence and dynamic Android network DNS detection.
  - Instant top-bar **Workspace Node Switcher** (`📱 本机` ↔ `🖥️ 飞牛 NAS` ↔ `💻 Windows 电脑`): operates standalone on phone storage when unlinked or switched to Local, and directly controls remote chats, media search, directory selection, and downloads on fnOS or Windows when switched to a paired remote node.
- **Multi-OS Arbitrary Directory Support & Full Remote Control Protocol**:
  - Removed fnOS directory sandbox restrictions on non-fnOS platforms (`AllowAnyDownloadRoot`), added Windows `GetDiskFreeSpaceExW` disk free-space reporting, automatic drive root discovery, `POST /api/download-directories/roots`, and automatic hiding of fnOS authorization UI outside fnOS.
  - Upgraded `/api/device-pairings/claim` to support code-only pairing without requiring duplicate local Telegram login on the controller device, and added full remote endpoints (`/api/remote/chats`, `/api/remote/chats/{chat}/media`, `/api/remote/chats/{chat}/messages`, `/api/remote/download-directories/children`, `POST /api/remote/download-directories`, `GET/PUT /api/remote/settings/download`).

## [2.0.0] - 2026-12-22

### Added
- Unified **Teldeck** open-source identity (`github.com/9904099/teldeck`), per-DC 4-connection parallel chunk download engine (`512 KiB`), lazy per-level directory picker, runtime speed/concurrency tuning, generalized multi-user fnOS installer wizard, and MIT open-source documentation.
