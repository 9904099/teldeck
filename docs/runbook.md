# 运行、备份与回滚手册

## 1. 本地启动与验证

```bash
make verify
./dist/teldeck --data-dir ./runtime/data --download-dir ./runtime/downloads
```

只读健康检查：

```bash
curl --fail http://127.0.0.1:8787/api/health
```

## 2. 启用管理员认证与 TLS（局域网 / 服务器部署必选）

### 生成或轮换管理员密码哈希

```bash
install -d -m 0700 ./runtime/data/auth
read -rsp '管理员密码（12–72 位 ASCII 字符）: ' TELDECK_ADMIN_PASSWORD; printf '\n'
printf '%s\n' "$TELDECK_ADMIN_PASSWORD" | ./dist/teldeck hash-password > ./runtime/data/auth/password.bcrypt
unset TELDECK_ADMIN_PASSWORD
chmod 0600 ./runtime/data/auth/password.bcrypt
```

- `hash-password` 从标准输入读取单行 `12–72` 字节密码，仅向标准输出打印 bcrypt 哈希。
- 轮换密码哈希文件后需重启 `teldeck` 进程，既有内存登录会话随重启自动失效。

### 生成自签名 TLS 证书（以局域网地址 `192.0.2.10` 为例）

```bash
install -d -m 0700 ./runtime/data/tls
openssl req -x509 -newkey rsa:3072 -sha256 -days 825 -nodes \
  -keyout ./runtime/data/tls/server.key -out ./runtime/data/tls/server.crt \
  -subj '/CN=192.0.2.10' -addext 'subjectAltName=IP:192.0.2.10'
chmod 0600 ./runtime/data/tls/server.key
chmod 0644 ./runtime/data/tls/server.crt
openssl x509 -in ./runtime/data/tls/server.crt -noout -fingerprint -sha256 -dates -ext subjectAltName
```

若使用 Nginx / OpenResty / Caddy 终止外部域名证书并反向代理至本机 `https://127.0.0.1:18787`，请确保：
1. `--auth-allowed-origin`（或 `TELDECK_AUTH_ALLOWED_ORIGIN`）与浏览器访问的外部 `https://域名[:端口]` 逐字符一致；
2. 反向代理正确传递 `Host $host` 与真实客户端 `X-Real-IP`（参考 [packaging/fnos/openresty/root.conf](../packaging/fnos/openresty/root.conf)）。

## 3. 安全停止

向进程发送 `SIGTERM`（或执行 `docker compose stop` / 飞牛应用中心点击停止）：
- HTTP 服务与后台会话扫描器会优雅退出并刷盘 SQLite；
- 已落盘的 `.part` 分片进度完整保留，下次启动后自动恢复为 `queued` 并继续下载。

## 4. 目录与文件删除边界

- Web UI 内的子目录操作均限制在已授权下载根（如 `--download-dir` 或飞牛共享授权目录）内部。
- 仅允许删除**空目录**且当前无任何下载任务引用该目录。
- 在「已完成」队列中删除任务时：
  - **默认不勾选「同时删除本地已下载文件」**：仅清理队列记录，磁盘文件完好保留；
  - **显式勾选「同时删除本地已下载文件」**：永久删除磁盘对应文件（不进入系统回收站），内部通过 `.teldeck-trash` 崩溃恢复日志保障数据库与磁盘一致性，请勿手工改动该隐藏目录。

## 5. 备份与回滚

### 冷备份（推荐）

先停止 Teldeck 服务（**切勿在运行中复制正在被写入的 Session 或让两个实例同时连接同一 Telegram Session**），然后成对备份：

1. **数据目录（`data/`）**：包含 `state.sqlite3`（及 `-wal`）、`accounts/`（Telegram Session 与凭据）、`auth/`、`tls/`、`proxy.json`；
2. **下载目录（`downloads/`）**：包含已完成文件与未完成的 `.part` 文件（仅备份数据库而不保留 `.part` 将无法从断点偏移续传）。

### 版本回滚

1. 停止新版本进程或容器，保留当前目录快照以备排障；
2. 恢复升级前成对备份的 `data/` 与 `downloads/`（若跨大版本表结构变更）；
3. 启动上一版本二进制、容器镜像或飞牛 FPK；
4. 验证 `GET /api/health` 返回 `200 OK`、未登录访问 `/api/downloads` 返回 `401`，登录后确认账号在线与队列正常。
