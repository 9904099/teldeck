# Teldeck

**Teldeck** 是一款基于 Go 与 `gotd/td` 构建的自托管 Telegram 高速媒体检索、预览与断点续传下载工作站。单二进制内嵌纯静态 Web 界面与纯 Go SQLite 存储，支持 **Linux / macOS / Windows 单文件运行**、**Docker Compose 部署** 以及 **飞牛 fnOS 原生应用中心安装包（`.fpk`）**。

---

## 核心特性

- **PC 迅雷桌面风 + 手机 H5 双端自适应界面（2.0 全新设计）**
  - **桌面端**：经典三栏传输工作台、新建单个/批量下载配置弹窗（支持改名、选目录、平铺存储、插队优先、添加后暂停）、右键上下文任务菜单、底部实时 SVG 速度曲线状态栏、快捷并发/限速浮层与磁盘剩余空间仪表。
  - **手机 H5 端**：适配 `100dvh` 与全面屏安全区（`safe-area-inset`）、底部 6 入口导航栏、主从对话抽屉、紧凑媒体卡片流与移动端底部动作抽屉（Bottom Sheet）。
- **跨 DC 多连接并行分片高速下载**
  - 按 Telegram 数据中心（DC）动态维护 4 连接 MTProto 下载池（`512 KiB` 分片并行流水线），彻底解决跨 DC 大文件限速或 `0 B/s` 卡死问题。
  - 支持运行时动态调整并发任务数（1–8）、单文件并行分片数与全局限速，实时写入持久化配置无需重启。
- **可靠的断点续传与源完整性校验**
  - 下载过程写入 `.part` 临时文件并在 SQLite 落盘偏移；进程重启、断电或容器重建后自动按实际落盘长度续传。
  - 续传时通过 `Chat ID + Message ID` 自动刷新 Telegram 文件引用并校验文件大小/身份，拒绝拼接被篡改或已替换的源文件。
- **按层级懒加载目录选择器与飞牛多共享根集成**
  - 目录树按层级实时懒加载（`/api/download-directories/children`），支持万级媒体目录秒开、面包屑导航、快速筛选与新建/删除空子目录。
  - 在飞牛 fnOS 原生环境下支持通过官方 SDK 授权多个飞牛共享文件夹，安全删除支持「仅移除任务记录」与「同时删除本地已下载文件」（带崩溃恢复 Journal）。
- **会话自动增量索引与在线流媒体预览**
  - 点击群组、频道、私聊或 Forum Topic 即刻展示本地时间线并在后台串行增量回填，支持按关键词、媒体类型、大小区间、日期与下载状态毫秒级筛选。
  - 支持图片缩略图视口懒加载队列与长视频 HTTP `Range` 拖动播放（已完成任务自动优先复用本地磁盘文件）。
- **应用级代理管理与默认安全加固**
  - 内置应用级 `SOCKS5 / HTTP` 代理池，支持连通性测速探测、一键切换代理或直连，无需逐个账号重复配置。
  - 非回环监听强制启用管理员认证（`0600` bcrypt 哈希）、TLS、HSTS、`__Host-` Secure Cookie、CSRF Token 与精确 `Origin` 校验。

---

## 快速开始

### 方式一：单二进制本地启动（Linux / macOS / Windows）

仅绑定本机回环地址 `127.0.0.1:8787` 时无需配置 TLS 证书即可开箱体验：

```bash
# 编译当前平台二进制
make build

# 启动（仅本机浏览器访问 http://127.0.0.1:8787）
./dist/teldeck \
  --listen 127.0.0.1:8787 \
  --data-dir ./runtime/data \
  --download-dir ./runtime/downloads
```

若需在局域网或服务器上监听非回环地址（如 `0.0.0.0:18787`），Teldeck 强制要求配置管理员密码哈希、精确 HTTPS Origin 与 TLS 证书（详见 [运行手册](./docs/runbook.md)）：

```bash
install -d -m 0700 ./runtime/data/auth ./runtime/data/tls

# 1. 生成管理员密码 bcrypt 哈希（12–72 位 ASCII 字符）
read -rsp 'Admin password (12-72 chars): ' TELDECK_ADMIN_PASSWORD; printf '\n'
printf '%s\n' "$TELDECK_ADMIN_PASSWORD" | ./dist/teldeck hash-password > ./runtime/data/auth/password.bcrypt
unset TELDECK_ADMIN_PASSWORD
chmod 0600 ./runtime/data/auth/password.bcrypt

# 2. 生成自签名 TLS 证书（以局域网 IP 192.168.1.100 为例）
openssl req -x509 -newkey rsa:3072 -sha256 -days 825 -nodes \
  -keyout ./runtime/data/tls/server.key -out ./runtime/data/tls/server.crt \
  -subj '/CN=192.168.1.100' -addext 'subjectAltName=IP:192.168.1.100'
chmod 0600 ./runtime/data/tls/server.key

# 3. 启动 HTTPS 服务
./dist/teldeck \
  --listen 0.0.0.0:18787 \
  --data-dir ./runtime/data \
  --download-dir ./runtime/downloads \
  --auth-username admin \
  --auth-password-hash-file ./runtime/data/auth/password.bcrypt \
  --auth-allowed-origin https://192.168.1.100:18787 \
  --auth-secure-cookie \
  --tls-cert-file ./runtime/data/tls/server.crt \
  --tls-key-file ./runtime/data/tls/server.key
```

---

### 方式二：Docker Compose 部署

1. 按上方步骤在 `./runtime/data/auth/password.bcrypt` 与 `./runtime/data/tls/server.{crt,key}` 准备好密码哈希和证书（注意容器默认以 `1000:1000` 运行，确保文件属主匹配 `TELDECK_UID:TELDECK_GID`）。
2. 启动容器：

```bash
export TELDECK_BIND_ADDRESS=0.0.0.0
export TELDECK_PORT=18787
export TELDECK_AUTH_ALLOWED_ORIGIN=https://192.168.1.100:18787

docker compose up -d --build
```

---

### 方式三：飞牛 fnOS 原生应用中心安装（`.fpk`）

Teldeck 提供原生飞牛 fnOS 安装包，无需 Docker，以独立系统包用户 `teldeck` 运行并原生对接飞牛共享文件夹授权选择器：

1. 从 [GitHub Releases](https://github.com/9904099/teldeck/releases) 下载 `Teldeck_<version>_x86.fpk`（或本地执行 `FNPACK_FLAGS="--nosign" make fnos-package` 构建）。
2. 打开飞牛 fnOS **应用中心 → 手动安装**，上传 `.fpk` 文件。
3. 在安装向导中填写：
   - **HTTPS 管理端口**：默认 `18787`（范围 `1024–65535`）。
   - **管理入口 Origin**：与您浏览器实际访问地址逐字符一致的 HTTPS Origin（如局域网直连 `https://192.168.1.100:18787`，或经反向代理后的 `https://teldeck.example.com`）。
   - **允许嵌入的飞牛桌面 Origin（可选）**：若需在飞牛 HTTPS 桌面内通过 iframe 直接打开，填写飞牛桌面的 HTTPS Origin（如 `https://nas.example.com`）；留空则禁止外部嵌入。
   - **管理员密码**：12–72 位 ASCII 可打印字符（默认管理员用户名 `admin`）。
4. 如需使用域名与反向代理访问，可参考 [packaging/fnos/README.md](./packaging/fnos/README.md) 及 OpenResty 配置模板 [teldeck.example.com.conf](./packaging/fnos/openresty/teldeck.example.com.conf)。

---

## Telegram 账号首次配置

1. 登录 Teldeck Web 界面后进入 **设置**。
2. 如所在网络环境需要代理才能连接 Telegram，先在 **应用代理** 卡片中添加并启用 `socks5://` 或 `http://` 代理（支持一键测速探测）。
3. 前往 [https://my.telegram.org](https://my.telegram.org) 申请您的 Telegram `API ID` 与 `API Hash`。
4. 在 **设置 → 账号 → 新增 Telegram 账号** 中填入 `API ID` 与 `API Hash`，使用 Telegram 手机端扫码（或手机号验证码 + 两步验证密码）完成授权。所有凭据与 Session 仅以 `0600` 权限保存在您的本地数据目录中。

---

## 配置参数参考

所有参数均支持命令行 Flag 与环境变量（优先读取 `TELDECK_*`，同时向后兼容旧版 `TMD_*` 环境变量；命令行 Flag 优先级最高）：

| 命令行参数 | 环境变量（兼容 `TMD_*`） | 默认值 | 说明 |
| --- | --- | --- | --- |
| `--listen` | `TELDECK_LISTEN` | `127.0.0.1:8787` | Web UI 与管理 API 监听地址 |
| `--remote-listen` | `TELDECK_REMOTE_LISTEN` | 空（关闭） | 可选的已配对移动客户端 API 监听地址 |
| `--data-dir` | `TELDECK_DATA_DIR` | `./data` | 持久化状态目录（SQLite、Session、凭据，自动收紧为 `0700`） |
| `--download-dir` | `TELDECK_DOWNLOAD_DIR` | `./downloads` | 默认下载根目录 |
| `--max-concurrent` | `TELDECK_MAX_CONCURRENT` | `2` | 同时下载任务数（`1–8`，可在 Web UI 动态调整） |
| `--retry-limit` | `TELDECK_RETRY_LIMIT` | `3` | 单任务自动重试上限（`0–10`） |
| `--speed-limit` | `TELDECK_SPEED_LIMIT` | `0` | 单任务限速（字节/秒，`0` 为不限速；全局限速可在 Web UI 设置） |
| `--auth-username` | `TELDECK_AUTH_USERNAME` | 空 | 应用管理员用户名（非回环监听必填） |
| `--auth-password-hash-file` | `TELDECK_AUTH_PASSWORD_HASH_FILE` | 空 | `0600` 权限的 bcrypt 密码哈希文件路径 |
| `--auth-allowed-origin` | `TELDECK_AUTH_ALLOWED_ORIGIN` | 空 | 允许提交登录请求的精确浏览器 Origin |
| `--frame-ancestor` | `TELDECK_FRAME_ANCESTOR` | 空 | 可选允许通过 iframe 嵌入本应用的精确 HTTPS Origin |
| `--auth-secure-cookie` | `TELDECK_AUTH_SECURE_COOKIE` | `false` | 启用 HTTPS `__Host-` Secure Cookie（非回环监听强制 `true`） |
| `--tls-cert-file` | `TELDECK_TLS_CERT_FILE` | 空 | TLS 证书文件路径（非回环监听必填） |
| `--tls-key-file` | `TELDECK_TLS_KEY_FILE` | 空 | `0600` 权限的 TLS 私钥文件路径（非回环监听必填） |

---

## 安全与合规说明

- **严格遵循权限边界**：Teldeck 仅读取您本人登录 Telegram 账号有权访问的聊天与媒体，**不提供任何绕过 Telegram 内容保护（`noforwards`）、付费内容、Secret Chat 或自毁媒体的能力**。
- **零明文落盘与防越权**：不提供默认管理员密码，不接受环境变量传入明文密码；下载目录解析严格拒绝路径穿越（`..`）与符号链接逃逸。
- **建议访问方式**：请勿在未配置强密码与 TLS 的情况下将端口暴露至不可信网络；建议调高并发前留意 Telegram 官方 FloodWait 限制。

---

## 开发、跨平台编译与测试

前置工具链：Go 1.24+（编译与后端测试）、Node.js 20+（前端交互回归测试）、Python 3.10+（飞牛打包契约测试）。

```bash
# 运行 Go 单元测试、go vet 与本地构建
make verify

# 一键交叉编译 Linux (amd64/arm64)、macOS (arm64)、Windows (amd64)
make cross-build

# 运行前端交互与性能回归测试
for t in tests/*.cjs; do
  [ "$(basename "$t")" = "proxy_ui_helpers.cjs" ] && continue
  node --test "$t"
done

# 运行飞牛 fnOS 打包契约测试
make fnos-contract
```

更多设计与运维细节请参阅：
- [架构决策记录 (ADR)](./docs/architecture.md)
- [产品需求与安全边界](./docs/requirements.md)
- [运行、备份与回滚手册](./docs/runbook.md)
- [贡献指南](./CONTRIBUTING.md) · [安全策略](./SECURITY.md) · [更新日志](./CHANGELOG.md)

---

## 许可证

本项目基于 [MIT License](./LICENSE) 开源发布。
