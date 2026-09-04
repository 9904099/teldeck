# 架构决策

## ADR-001：Go 模块化单体与内嵌 Web UI

状态：已接受，2026-07-26。

### 背景

产品既要作为单二进制在桌面或 NAS 启动，也要以 Docker 运行，并要求持久队列、断点续传和本地敏感会话管理。

### 决策

- 使用 Go 模块化单体，不拆微服务。
- 使用 `gotd/td v0.141.0` 作为 MTProto 适配器，不从零实现协议；该版本兼容当前 Go 1.24 工具链。
- Web 静态资源通过 `go:embed` 内嵌。
- SQLite 保存账号非敏感元数据、媒体索引、选择集和队列。
- 下载核心依赖 `Source` 分块读取合同；Telegram 适配器负责用 Chat ID + Message ID 刷新文件引用。
- 数据目录和下载目录独立持久化。

### 后果

- 二进制和容器共享同一运行路径，部署与升级简单。
- 本地状态和下载文件可直接备份与回滚。
- 不依赖 Node/Python 运行时。
- 必须维护完整产品 UI、Telegram 适配和 owner-only 本地凭据存储。

## 边界

```text
Web UI -> HTTP application -> auth/chat/media/queue services
                              |-> gotd Telegram adapter
                              |-> SQLite repositories
                              |-> resumable filesystem downloader
```

队列状态：`queued -> running -> completed`，异常可进入 `paused`、`retry_wait`、`failed`、`canceled` 或 `blocked_source_changed`。启动时仅将中断的 `running` 任务恢复为 `queued`，偏移由 `.part` 实际长度决定。

## ADR-002：单管理员应用认证

状态：已接受，2026-07-26。

- 管理用户名来自启动配置，密码只从普通 `0600` bcrypt 哈希文件读取；提供同一二进制的 `hash-password` 命令，不接收明文密码环境变量。
- 登录成功创建 256-bit 随机会话和独立 CSRF Token；会话仅驻留进程内，最长 12 小时，重启后自动失效。
- Cookie 为 HttpOnly、SameSite=Strict、host-only；HTTPS 使用 `__Host-` Cookie；非回环入口强制 TLS、Secure Cookie 和 HSTS，不允许把登录密码、Telegram 凭据或会话 Cookie 暴露在明文 HTTP。
- 除健康、登录页和登录接口外，HTML、静态资源和全部 API 均在认证中间件之后；写操作同时校验 CSRF 和 Origin。
- 同一来源 5 分钟内最多预占 5 次登录尝试，全局最多 2 个 bcrypt 校验；登录体限制为 1 KiB，尝试来源和会话表均有容量上限，错误响应不区分用户名或密码。
- 非回环进程监听若未配置认证、TLS 或 Secure Cookie 则失败关闭。Docker 容器监听虽为 `0.0.0.0:8787`，宿主实际暴露范围仍由 Compose 的 `TMD_BIND_ADDRESS` 控制。

## ADR-003：选择会话即后台连接

状态：已接受，2026-07-27。

- 选择频道、群组或私聊时先读取 SQLite 已有时间线，再立即启动后台 Telegram 历史扫描；浏览器请求只负责启动任务并返回 `202 Accepted`，不等待完整历史。
- Web UI 轮询会话连接状态和本地消息、话题、媒体，显示“正在连接 / 已连接 / 自动重试”，不再提供必须人工点击的“同步对话”按钮。
- 每个 Telegram 账号严格串行扫描；切换会话采用 latest-wins 待执行项，先取消并等待上一条扫描完全退出，再启动最新会话。同一会话重复连接会去重，避免快速点击造成并发扫描和 FloodWait 风险。
- 首次历史回填可持续较长时间，但每批入库后当前页面即可看到进展；任务使用进程生命周期上下文，HTTP `WriteTimeout` 不再中断后台扫描。进程停止时取消并等待扫描退出后才关闭 SQLite Store。
- 前端 selection generation 隔离快速 A→B→A 切换产生的陈旧响应和定时器；启动请求携带页面级 client ID 和单调 selection，后端拒绝同一页面乱序到达的旧选择。失败自动重连使用最高 60 秒的指数退避。

## ADR-004：受限下载文件库与 Telegram 媒体预览

状态：已接受，2026-07-27。

- `--download-dir` 仍是唯一宿主/容器挂载根；Web UI 只管理其内部相对目录，当前选择保存在 SQLite `settings`，不允许浏览或写入根目录之外。
- 路径解析拒绝绝对路径、`..`、反斜杠和任一子路径符号链接；目录只允许删除空目录，存在队列目标引用时拒绝删除。
- 文件库只投影仍有完成态队列记录且磁盘文件存在的目标，不递归暴露根内其他文件；`.part`、符号链接、越界路径和活动任务目标均失败关闭。
- 批量删除逐路径要求存在完成态 owner 且不存在活动 owner；删除接口与下载 Worker 共享目标路径锁，避免完成发布与删除竞态。文件先原子移动到根内保留目录，持久 journal 记录原路径和暂存路径；SQLite 事务清理全部关联完成任务和媒体 `downloaded` 状态。事务失败或进程在提交前退出时恢复原文件，提交成功后才清理暂存副本，避免崩溃窗口造成数据丢失。
- Telegram 媒体内容使用 `io.SectionReader` 暴露只读可 Seek 流，由标准 `http.ServeContent` 处理 Range；适配器把浏览器任意字节范围对齐为 Telegram `precise` 模式要求的 1 KiB 请求窗口。每次打开仍刷新消息文件引用并校验源身份。完整图片/视频优先复用已完成的本地文件，媒体流端点清除全局 30 秒写截止时间以支持长视频和慢速 Range 响应。
- 图片和视频封面从 Telegram `PhotoSize` 中选择不小于 320 像素的最小可用缩略图，否则取最大较小尺寸；缩略图请求始终走 Telegram 小图源而不把本地全分辨率原图当小图返回，点击后才加载完整图片或视频。

## ADR-005：GramVault 作为独立远程终端

状态：已接受，2026-07-28。

- GramVault 是独立 Android 项目，与本服务不共享 Session、SQLite、文件、签名或管理员认证。
- 管理员为已授权 NAS 账号签发 5 分钟一次性配对码；设备令牌随机生成，服务端只存 SHA-256，支持撤销和最后在线时间。
- 主 Web 监听继续使用 TLS 和应用认证；可选 `TMD_REMOTE_LISTEN` 启动独立明文移动 API，部署层必须把宿主端口只绑定加密覆盖网络私网 IP，处理器只放行健康、配对认领和 `/api/remote/` 设备令牌接口。
- 每个远程请求重新核对设备绑定的 Telegram 用户 ID 与 NAS 当前授权账号，账号退出或切换时失败关闭。
- NAS 从自己的会话目录和消息目录读取 `dialog_id + message_id`，重新获取 Telegram 消息并复核消息级、peer 级保护和 TTL；手机提供的文件名/大小不作为权威。
- 一批最多 100 项，先全部解析、去重和目标冲突检查，再由 SQLite 单事务写入；任一项失败不留下部分队列。

## ADR-006：fnOS共享授权下载根与桌面批量删除

状态：已接受，2026-09-01。

- fnOS原生包使用`@trimjs/web-app`的`pickSharedFile`发起管理员共享目录授权，只声明`trim.file.sharedAccess`；独立bcrypt认证不映射fnOS UID，因此不申请用户个人授权Scope。
- 浏览器选择结果仅是候选。Go后端每次通过本地Unix Socket和进程环境中的`TRIM_API_TOKEN`调用`trim.file.getSharedAccessibleFolders`，对授权根做绝对路径、规范路径、非符号链接、目录和可写检查；Token不进入HTTP响应、日志、文件或SQLite。
- 固定`data-share`继续作为回退根。下载根选择保存在SQLite；只允许在队列为空时切换，避免既有任务绝对路径、`.part`、文件库和删除恢复journal跨根失联。公网独立页面只能使用已授权根，授权入口固定在fnOS桌面宿主。
- 桌面下载任务的全选、反选和删除使用单次`/api/downloads/actions`请求。后端先加载、去重并整批校验，`running`和`retry_wait`要求先暂停或取消；目标锁、根内路径检查、文件staging、持久journal和SQLite跨账号事务与GramVault删除链路共用，任一门禁失败不得留下部分删除。
- fnOS生命周期启动按PID、进程UID和start time确认后台子进程仍存活，在有界窗口内等待`nohup`子进程完成`exec`后再校验目标可执行文件、data-dir和健康，避免把正常启动误判为退出。
