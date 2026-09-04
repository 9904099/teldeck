# 本地运行手册

## 启动

```bash
make verify
./dist/teldeck --data-dir ./runtime/data --download-dir ./runtime/downloads
```

## 应用认证

创建或轮换 bcrypt 哈希：

```bash
install -d -m 0700 ./runtime/data/auth
read -rsp '管理密码（至少12字节）: ' TMD_ADMIN_PASSWORD; printf '\n'
printf '%s\n' "$TMD_ADMIN_PASSWORD" | ./dist/teldeck hash-password > ./runtime/data/auth/password.bcrypt
unset TMD_ADMIN_PASSWORD
chmod 0600 ./runtime/data/auth/password.bcrypt
```

`hash-password` 从标准输入读取一行 12–72 字节的密码，只输出 bcrypt 哈希。示例使用静默 `read`，明文只短暂存在当前 shell 变量并立即清除；不要把密码直接写入命令行或 shell history。

启用认证必须配置 `--auth-allowed-origin=https://实际访问主机:端口`；登录拒绝缺失、`null`、多值或不精确匹配的 Origin。非回环监听还必须配置 `--tls-cert-file`、`--tls-key-file` 和 `--auth-secure-cookie=true`。密码哈希变更需要重启应用；所有现有应用会话随进程重启失效。每个来源 5 分钟最多预占 5 次登录尝试，全局最多同时执行 2 个 bcrypt 校验，超限响应带 `Retry-After`。

飞牛 LAN 证书使用固定 IP SAN：

```bash
install -d -m 0700 ./runtime/data/tls
openssl req -x509 -newkey rsa:3072 -sha256 -days 825 -nodes \
  -keyout ./runtime/data/tls/server.key -out ./runtime/data/tls/server.crt \
  -subj '/CN=192.0.2.10' -addext 'subjectAltName=IP:192.0.2.10'
chmod 0600 ./runtime/data/tls/server.key
openssl x509 -in ./runtime/data/tls/server.crt -noout -fingerprint -sha256 -dates -ext subjectAltName
```

自签证书必须通过仓库外安全渠道核对 SHA-256 指纹后再导入客户端信任库。证书可公开，私钥不得复制到 Git、聊天或普通文档。

## 只读验证

```bash
curl --fail http://127.0.0.1:8787/api/health
curl --fail http://127.0.0.1:8787/api/downloads
```

## 安全停止

向进程发送 `SIGTERM` 或使用 `docker compose stop`。HTTP 服务最多等待 10 秒完成关闭；SQLite 关闭前已完成的分片进度保留。异常杀进程时，下一次启动按 `.part` 实际长度恢复 `running` 任务。

## 下载目录和文件管理

- Web UI 的目录选择是 `--download-dir` 内的相对子目录，不会改变容器挂载或访问宿主其他路径。
- 删除目录仅允许空目录；任何下载任务仍指向该目录时拒绝删除。
- “已下载文件”中的删除是磁盘永久删除，不进入回收站；页面必须完成明确确认后才提交。
- `.part`、符号链接和非完成态任务文件不会出现在可删除集合中；若需清理异常残留，先停止服务、备份并按故障变更流程处理，不要绕过页面边界直接批量删除。
- 删除过程中会在下载根的内部保留目录写入持久恢复 journal；进程异常退出后，文件库刷新会按 SQLite 完成任务是否仍存在决定恢复原文件或清理已提交暂存副本。不要手工删除或修改该内部目录。

## 备份

停止程序后同时备份：

- 数据目录中的 SQLite 主文件、WAL、Session 和配置；
- 下载目录中的正式文件与 `.part`。

只备份数据库而不备份 `.part` 不能恢复实际下载偏移。

## 回滚

1. 停止新版本。
2. 保留当前数据和下载目录快照。
3. 启动上一版本二进制或镜像。
4. 检查公开 `/api/health`、未认证 `/api/downloads` 返回 401，并登录后复核队列。
5. 若数据库迁移不向后兼容，恢复升级前的成对数据/下载快照。

当前采用幂等建表和兼容 `ALTER TABLE` 迁移；旧版本回滚前仍必须保留数据库与下载目录的成对快照。

## 飞牛固定部署口径

- 主机：`192.0.2.10`，SSH 端口 `2222`。
- 发布根：`/data/apps/teldeck`。
- 版本目录：`releases/<Git SHA>`，`current` 指向活动版本。
- 持久目录：`state/data` 与 `state/downloads`，不随版本切换删除。
- Compose project：`teldeck`。
- 当前宿主发布地址：`0.0.0.0:18787`；浏览器入口与精确 Origin：`https://192.0.2.10:18787`。

每次发布前停止当前容器并成对备份 `state/data`、`state/downloads` 和当前 Compose 配置。新版本通过不可变 Git SHA 导出，镜像标记为 `teldeck:git-<短 SHA>`。启动后验证容器用户、挂载、重启策略、`/api/health`、首页、账号列表和队列；再停止并重建容器，确认 SQLite 与 `.part` 仍在。

直接访问 `https://192.0.2.10:18787`。管理员凭据引用 Secret Ref `teldeck-fnos-admin`；首次访问先核对部署记录中的证书 SHA-256 指纹并导入客户端信任库。

测试阶段按用户明确确认把 `TMD_BIND_ADDRESS` 设为 `0.0.0.0`。这是所有 IPv4 接口的发布地址，不是 `192.0.2.0/24` 来源限制；精确登录 Origin 仍为 `https://192.0.2.10:18787`。测试结束后优先改回 `192.0.2.10`，或单独评审并配置只允许 `192.0.2.0/24` 的主机防火墙规则。增加 OpenResty、域名、公网入口或防火墙规则属于新的高风险变更，必须单独二次确认。
