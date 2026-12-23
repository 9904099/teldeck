# Teldeck

**Teldeck** 是一款跨平台原生互联的自托管 Telegram 高速媒体检索、预览与断点续传下载系统。底层共享纯 Go MTProto 跨 DC 多连接并行分片下载内核，前端按平台采用**各操作系统纯原生界面开发（非 WebView 套壳）**，并支持**本机独立下载与远程节点（飞牛 fnOS / Windows 电脑）一键随时切换操控**。

---

## 平台矩阵与原生架构

| 平台 | 技术栈（纯系统原生） | 发行产物 | 核心能力 |
| --- | --- | --- | --- |
| **Windows 桌面端** | `C# (.NET 8) + WPF` 原生桌面窗口 + 内置 Go 下载内核 | `Teldeck-Windows-x64.exe`（单文件免安装） | Windows 10/11 原生文件夹选择器（任意切盘 `C:\` / `D:\` / `E:\` / 桌面）、资源管理器定位文件、系统托盘常驻、右键任务菜单；既可本地下载，也可关联远程飞牛，或开启被控让手机连接本机 |
| **Android 移动端** | `Android SDK 34` 原生视图 + 内置 `arm64-v8a` Go 下载内核 + 前台传输服务 | `Teldeck-Android-arm64.apk` | **双模随时切换**：不连远程时独立作为手机本地高速下载器；关联飞牛 NAS 或 Windows 电脑后，顶部一键切换，直接远程浏览会话/媒体并下载到飞牛或电脑硬盘 |
| **飞牛 fnOS / Linux NAS 服务端** | 纯静态 Go 服务端 + Web 管理台（仅面向无桌面 NAS） | `Teldeck_<version>_x86.fpk` / Docker 镜像 | 飞牛应用中心原生安装运行、飞牛多共享目录授权、生成 5 分钟一次性配对码供 Android / Windows 原生客户端远程直控 |

---

## 核心亮点

- **拒绝写死目录沙箱，多系统任意选盘选目录**
  - **Windows / Android / 独立主机**：彻底解耦飞牛目录限制，支持自由选择任意盘符（`C:\`、`D:\`、`E:\` 等）与任意系统文件夹，自动检测各分区真实剩余容量。
  - **飞牛 fnOS 专属模式**：仅在飞牛原生环境下按需启用飞牛共享文件夹安全授权。
- **本机 ↔ 远程节点（飞牛 NAS / Windows）自由切换**
  - 在飞牛 NAS 或 Windows 客户端点击 **「生成 5 分钟一次性配对码」**，Android（或另一台 Windows）仅需填入地址与配对码即可完成关联（无需在控制端重复登录 Telegram）。
  - 关联后**本机与多个远程节点并存，顶部一键秒切**：切到「飞牛 NAS」即直接浏览飞牛上的频道/群组/媒体并把文件下载到飞牛磁盘；切回「本机」即操作手机或电脑本地下载队列。
- **免申请 API 凭据 · 开箱一键扫码 / 手机号登录**
  - 内置开源桌面客户端默认 MTProto `API ID / API Hash`，打开软件**无需前往 `my.telegram.org` 申请开发者凭据**，直接一键扫码或输入手机号收验证码即可登录；同时在高级设置中保留可选的自定义 `API ID / Hash` 覆盖能力。
- **跨 DC 多连接并行分片高速引擎**
  - 按 Telegram 数据中心（DC）动态维护 4 连接 MTProto 下载池（`512 KiB` 并行分片），支持运行时热调节同时下载数（1–8）、并行分片数（1–16）与全局限速。
  - `.part` 临时文件与 SQLite 偏移实时落盘，断网、重启后自动校验源文件完整性并无缝断点续传。
- **应用级 `SOCKS5 / HTTP` 代理与默认安全加固**
  - 内置应用级代理池（测速探测、一键切换代理或直连）；服务端非回环监听强制 TLS、管理员 `0600` bcrypt 认证、`__Host-` Secure Cookie、CSRF 与精确 `Origin` 校验。

---

## 快速使用指南

### 1. Windows 原生桌面客户端

直接下载运行单文件 **`Teldeck-Windows-x64.exe`**（内置全部运行时与下载内核，无需额外安装 `.NET` 或浏览器控件）：
- **本机使用**：进入「系统设置」按需配置代理并扫码登录 Telegram；新建下载或更改目录时直接弹出 **Windows 原生文件夹选择对话框**，可任意选择 `C:\`、`D:\`、`E:\` 等任意目录；下载完成后支持右键「在资源管理器中定位文件」。
- **让手机远程控制这台 Windows**：进入「远程互联」勾选 **开启本机远程被控 API 服务（默认端口 `18788`）**，点击「生成本机一次性配对码」，在 Android 端填入显示的局域网/组网地址与配对码即可。
- **从 Windows 远程控制飞牛 NAS**：点击右上角 **「+ 关联飞牛/远程」**，输入飞牛地址与配对码后即可在顶部随时切换「💻 本机」与「🖥️ 飞牛 NAS」。

### 2. Android 原生移动客户端

安装 **`Teldeck-Android-arm64.apk`**：
- **不连飞牛（手机本地下载）**：默认处于 **「📱 本机」** 模式，内置 ARM64 下载内核自动启动，在「互联/设置」配置代理并登录 Telegram 后即可直接把媒体高速下载到手机本地存储。
- **关联飞牛 NAS 或 Windows 电脑**：点击顶部 **「📱 本机 ▾」→「关联新的远程节点」**（或在「互联/设置」点击关联），输入飞牛 HTTPS 地址（或局域网/Tailscale/EasyTier 地址）与 16 位一次性配对码。
- **双端自由切换**：关联成功后，随时点击顶部节点按钮即可在 **「📱 本机」**、**「🖥️ 飞牛 NAS」**、**「💻 Windows 电脑」** 之间一键来回切换。

### 3. 飞牛 fnOS 原生包与 Docker 服务端部署

- **飞牛 fnOS 原生安装**：在飞牛 **应用中心 → 手动安装** 上传 `Teldeck_<version>_x86.fpk`，按向导设置端口、HTTPS Origin 与管理员密码（详见 [packaging/fnos/README.md](./packaging/fnos/README.md)）。
- **Docker Compose 部署**：参见 [compose.yaml](./compose.yaml) 与 [运行手册](./docs/runbook.md)。

---

## 从源码构建全部原生端

前置环境：Go 1.24+、.NET 8 SDK（编译 Windows 原生 WPF 客户端）、JDK 17 + Android SDK Platform 34 / Build-Tools 34.0.0（编译 Android 原生 APK）。

```bash
# 1. 运行核心引擎测试与静态检查
make verify

# 2. 构建 Windows 原生单文件桌面客户端 -> dist/Teldeck-Windows-x64.exe
make windows-native

# 3. 构建 Android 原生移动客户端 -> dist/Teldeck-Android-arm64.apk
make android-apk

# 4. 构建飞牛 fnOS 原生安装包 -> packaging/fnos/Teldeck_<version>_x86.fpk
FNPACK_FLAGS="--nosign" make fnos-package
```

仓库目录结构：
- `cmd/teldeck/`、`internal/`：共享 Go MTProto 高速下载内核、全功能远程控制协议与 NAS 服务端
- `clients/windows/`：Windows 原生 `.NET 8 WPF` 桌面客户端源码
- `clients/android/`：Android 原生移动客户端源码与无 Gradle 纯 SDK 确定性构建脚本
- `packaging/fnos/`：飞牛 fnOS 原生应用中心 FPK 打包清单与生命周期脚本

更多文档：[架构决策](./docs/architecture.md) · [需求与安全边界](./docs/requirements.md) · [运行与备份手册](./docs/runbook.md) · [贡献指南](./CONTRIBUTING.md) · [安全策略](./SECURITY.md) · [更新日志](./CHANGELOG.md)

---

## 许可证

本项目基于 [MIT License](./LICENSE) 开源发布。
