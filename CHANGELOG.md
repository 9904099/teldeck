# Changelog

All notable changes to **Teldeck** are documented in this file.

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
