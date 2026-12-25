# 架构决策记录 (ADR)

## ADR-001：Go 模块化单体与内嵌 Web UI

- 使用 Go 模块化单体与纯 Go SQLite（`modernc.org/sqlite`，`CGO_ENABLED=0`），无需外部数据库或 Node/Python 运行时，轻松交叉编译至 Linux、macOS、Windows 及 NAS 环境。
- 使用 `gotd/td` 作为 MTProto 协议层，通过 `go:embed` 将全部前端静态资源内嵌进单一可执行文件 `teldeck`。
- 数据目录（`--data-dir`）与下载目录（`--download-dir`）物理分离，便于独立备份与迁移。

```text
Web UI (PC Desktop / Mobile H5) -> HTTP Server & Auth/CSRF Guard
                                     |-> gotd Telegram Service & Per-DC Download Pool
                                     |-> SQLite Catalog, Selection & Persistent Queue
                                     |-> Resumable Filesystem Downloader & Safe Deletion Journal
```

队列生命周期：`queued -> running -> completed`，异常或人工干预可进入 `paused`、`retry_wait`、`failed`、`canceled` 或 `blocked_source_changed`。进程启动时自动将上次中断的 `running` 任务恢复为 `queued`，并按 `.part` 实际字节长度无缝续传。

## ADR-002：单管理员应用认证与非回环强制加密

- 管理员密码仅从 `0600` 的 bcrypt 哈希文件读取（由 `teldeck hash-password` 从标准输入生成），绝不接受明文密码参数或环境变量。
- 登录成功后签发 256-bit 随机会话与独立 CSRF Token；Cookie 启用 `HttpOnly`、`SameSite=Strict`，HTTPS 下强制使用 `__Host-` 前缀。
- 非回环监听地址强制要求同时启用管理员认证、TLS 证书与 Secure Cookie，否则启动即失败关闭（Fail-Closed）。
- 登录接口实施按客户端 IP（仅信任回环反向代理透传的 `X-Real-IP`）与全局 bcrypt 并发双重限流。

## ADR-003：选择会话即后台增量连接

- 用户在前端点击群组、频道或私聊时立即展示本地 SQLite 已缓存时间线，同时异步触发后台历史消息增量扫描（返回 `202 Accepted`），彻底解耦浏览器请求超时与长历史回填。
- 每个 Telegram 账号严格串行扫描，快速切换会话采用 `latest-wins` 抢占取消机制，防止并发请求触发 Telegram `FloodWait`。

## ADR-004：受限下载目录沙箱、崩溃安全删除与流媒体预览

- 目录浏览、创建与删除严格限制在已授权下载根内部的相对路径，拒绝绝对路径、`..`、反斜杠及任意子路径符号链接。
- 删除已下载本地文件时采用「两阶段恢复日志（Deletion Journal）」：先将目标文件原子移入根内保留暂存区并写入持久化 Journal，再在单次 SQLite 事务中清理队列记录与媒体 `downloaded` 标记；若中途崩溃，下次启动自动依据事务提交状态恢复原文件或清理暂存区。
- 在线媒体预览基于 `io.SectionReader` 与 `http.ServeContent` 支持标准 HTTP `Range` 请求（自动对齐 Telegram `1 KiB` 精确分块边界），已完成任务优先直接流式读取本地磁盘文件。

## ADR-005：可选的配对移动客户端远程 API

- 管理员可在 HTTPS Web 管理端为当前已授权 Telegram 账号签发 5 分钟有效的一次性配对码；配对认领时校验相同 Telegram User ID，服务端仅存储设备令牌的 SHA-256 哈希，支持随时吊销。
- 可选 `--remote-listen`（`TELDECK_REMOTE_LISTEN`）仅暴露 `/api/health`、`/api/device-pairings/claim` 与 `/api/remote/*` 路由，不暴露管理登录页或宿主机绝对磁盘路径；当绑定的组网网卡尚未就绪（`EADDRNOTAVAIL`）时后台指数退避重试，不影响主 HTTPS 服务可用性。

## ADR-006：飞牛 fnOS 多共享目录授权与原生生命周期

- 在飞牛 fnOS 原生环境中，前端通过固定校验哈希的本地 SDK 发起共享目录授权（`trim.file.sharedAccess`），Go 后端每次通过本机 Unix Socket 向飞牛网关核验真实可写路径列表，绝不盲信前端传参。
- 原生安装向导支持任意用户自定义 HTTPS Origin、端口与可选的桌面嵌入 `frame-ancestor`，升级回调自动修复持久目录 `0700`/`0600` 权限并无损保留用户既有配置。

## ADR-007：跨 DC 连接池、按层级懒加载目录与双端自适应工作台（2.0）

- **跨 DC 并行连接池**：针对 Telegram 媒体常驻不同数据中心（DC）的特性，下载器按目标 DC 建立独立 4 连接池并以 `512 KiB` 分片并发拉取，支持运行时热调节并发与全局限速。
- **按层级懒加载目录树**：提供 `/api/download-directories/children` 与 `X-Directory-Mode: roots` 快速通道，避免大盘递归扫描超时。
- **PC 桌面传输工作台 + 手机 H5 双端统一**：桌面端提供三栏工作台、新建下载配置弹窗、右键菜单与底部实时速度曲线栏；手机端通过响应式断点切换为底部导航栏、折叠筛选抽屉与底部动作面板。
