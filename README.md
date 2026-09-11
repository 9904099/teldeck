# Teldeck

本地优先的 Telegram 群组 / 频道媒体检索与可续传下载器。

单一 Go 二进制交付，无外部运行时依赖；同一代码库用于构建 Docker 镜像和飞牛 fnOS 原生应用包。所有数据（Telegram Session、SQLite 索引、下载文件）都留在你自己机器上。

> **平台要求：Linux。** 授权目录的可写性校验走 POSIX `access(2)`（`internal/server/library.go`），因此代码无法在 Windows 上直接编译。构建与运行请使用 Linux 或 Docker；Windows 用户可在 WSL2 中开发。

## 特性

**Telegram 接入**

- QR 码、手机号 + 验证码、2FA 三种登录方式，多账号本地 Session
- 活动 / 归档频道、群组、私聊及 Forum Topic 同步
- SOCKS5、HTTP / HTTPS CONNECT 代理
- 代理配置为应用级设置，所有账号共享选定出口；支持多个已保存配置，保存不等于连接，手动断开会持久保留

**检索与浏览**

- Telegram 式对话时间线；选中会话立即显示本地内容，后台增量同步
- 对话内图片以缩略图展示、可点击放大；视频走 Telegram 封面 + HTTP Range 播放
- SQLite / WAL / FTS5 媒体索引，支持独立媒体检索与跨页持久选择

**下载**

- 有界并发、优先级、暂停、继续、取消、重试、自动重试与限速
- `.part` 真实偏移续传、安全停止回队、容器重建后恢复
- 每次续传前按「账号 + Chat ID + Message ID」重新解析 Telegram 源并校验文件身份，源变化即阻断
- 可在配置的下载根内新建、选择和删除空子目录，新任务写入当前所选目录
- 已下载文件库支持单选 / 多选 / 全选 / 反选、图片视频预览与确认后批量删除
- 可恢复网络错误进入持久化网络等待，后台探测恢复后继续；暂停、取消与永久错误仍有独立处理
- 后台连接监督不依赖浏览器保持打开；批量创建与暂停/继续提供实际结果反馈

**安全**

- bcrypt 管理员密码、HttpOnly + SameSite 会话、CSRF、同源检查、登录限流、退出即失效
- 内嵌 Web UI、静态 amd64 / arm64 二进制、非 root Docker / Compose

## 快速开始

### 单二进制

```bash
make verify
./dist/teldeck \
  --listen 127.0.0.1:8787 \
  --data-dir ./runtime/data \
  --download-dir ./runtime/downloads
```

访问 `http://127.0.0.1:8787`。

### Docker Compose

宿主目录必须允许容器 UID / GID 写入：

```bash
mkdir -p runtime/data/auth runtime/data/tls runtime/downloads
chmod 700 runtime/data runtime/data/auth runtime/data/tls

read -rsp '管理密码（至少 12 字节）: ' TMD_ADMIN_PASSWORD; printf '\n'
printf '%s\n' "$TMD_ADMIN_PASSWORD" | ./dist/teldeck hash-password > runtime/data/auth/password.bcrypt
unset TMD_ADMIN_PASSWORD
chmod 600 runtime/data/auth/password.bcrypt

openssl req -x509 -newkey rsa:3072 -sha256 -days 825 -nodes \
  -keyout runtime/data/tls/server.key -out runtime/data/tls/server.crt \
  -subj '/CN=127.0.0.1' -addext 'subjectAltName=IP:127.0.0.1'
chmod 600 runtime/data/tls/server.key

TMD_UID=$(id -u) TMD_GID=$(id -g) \
TMD_AUTH_ALLOWED_ORIGIN=https://127.0.0.1:18787 \
docker compose up --build
```

Compose 默认入口为 `https://127.0.0.1:18787`，默认管理员用户名 `admin`。

> 密码明文不要写进 `.env`、命令历史、Git 或浏览器存储；`hash-password` 只输出 bcrypt 哈希。
> 应用会话最长 12 小时，进程或容器重启后需要重新登录。

### 飞牛 fnOS 原生应用

同一份静态二进制可打包为 fnOS 原生 `.fpk`，由应用中心负责安装、升级、启停、独立用户、共享下载目录与持久状态，不依赖 Docker 运行时：

```bash
make fnos-package
```

打包结构、运行边界、迁移门禁与回滚要求见 [packaging/fnos/README.md](./packaging/fnos/README.md)。

> 从既有 Docker 实例迁移到 fnOS 前，**必须先冷备份并停止旧容器** —— 两个实例同时使用同一份 Telegram Session 会导致 Session 失效。

## 配置

优先级：命令行参数 > 环境变量 > 默认值。

| 参数 | 环境变量 | 默认值 |
| --- | --- | --- |
| `--listen` | `TMD_LISTEN` | `127.0.0.1:8787` |
| `--data-dir` | `TMD_DATA_DIR` | `./data` |
| `--download-dir` | `TMD_DOWNLOAD_DIR` | `./downloads` |
| `--max-concurrent` | `TMD_MAX_CONCURRENT` | `2`，允许 `1-8` |
| `--retry-limit` | `TMD_RETRY_LIMIT` | `3` |
| `--speed-limit` | `TMD_SPEED_LIMIT` | `0`，不限速；单位字节/秒 |
| `--auth-username` | `TMD_AUTH_USERNAME` | 裸二进制本机默认关闭；Compose 默认 `admin`；fnOS 包强制认证 |
| `--auth-password-hash-file` | `TMD_AUTH_PASSWORD_HASH_FILE` | Compose 默认 `/app/data/auth/password.bcrypt` |
| `--auth-allowed-origin` | `TMD_AUTH_ALLOWED_ORIGIN` | 无；启用认证时必须配置浏览器实际访问 Origin |
| `--auth-secure-cookie` | `TMD_AUTH_SECURE_COOKIE` | 裸二进制本机默认 `false`；Compose 与 fnOS 包使用 `true` 及 TLS |
| `--tls-cert-file` | `TMD_TLS_CERT_FILE` | Compose 默认 `/app/data/tls/server.crt` |
| `--tls-key-file` | `TMD_TLS_KEY_FILE` | Compose 默认 `/app/data/tls/server.key` |

增加并发会提高 Telegram FloodWait 与账号风控概率，默认保持 `2`。

## 安全须知

- 启用认证必须配置精确的 `http(s)://host[:port]` Origin
- 非回环 `--listen` 必须同时配置 TLS 证书 / 私钥与 Secure Cookie，三者缺一程序拒绝启动
- 密码哈希文件与 TLS 私钥必须是普通 `0600` 文件
- 只在可信局域网内才设置 `TMD_BIND_ADDRESS=<LAN IP>`，且证书 SAN 必须包含该 IP
- 自签证书首次访问会有浏览器信任提示，核对指纹后可导入客户端信任库
- 长期运行应收窄到固定 LAN IP，或配置源地址防火墙；不要直接暴露到公网

## 开发

1.1.0 使用独立公开版本号。离线回归涵盖连接生命周期、真实 RPC 引擎 ACK 重试耗尽、网络等待与重启、执行所有权竞争、应用级代理和 UI 状态。隔离测试不等于真实 Telegram 账号长时下载或公网故障恢复验收，不承诺所有网络故障都能自动恢复。

```bash
make verify              # go test ./... + go build + go vet
go test -race ./...      # 竞态检测
docker compose config --quiet
```

测试覆盖：应用登录、Cookie、CSRF、限流、退出失效、凭据权限与脱敏、Telegram 登录状态、聊天 / 话题 / 对话 / 媒体转换、缩略图选择、HTTP Range、FTS5 搜索、跨页选择、目录路径与符号链接边界、文件批量删除、活动任务保护、队列竞争、并发控制、代理隧道、自动重试、限速、进程中断恢复、已有 `.part` 续传、源变化阻断、内嵌页面与 API。

## 文档

- [需求边界](./docs/requirements.md)
- [架构决策](./docs/architecture.md)
- [运行手册](./docs/runbook.md)
- [飞牛原生 FPK 打包](./packaging/fnos/README.md)

## 许可证

[MIT](./LICENSE)
