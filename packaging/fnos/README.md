# 飞牛原生 FPK

本目录把 Telegram Downloader 的同一份 Go 源码构建为飞牛 fnOS 原生应用，不使用 Docker 作为运行时。

## 构建

前置条件：Go 1.24、飞牛官方 `fnpack`。若 `fnpack` 不在 `PATH`，通过 `FNPACK_BIN` 指定绝对路径。

```bash
make fnos-package
```

输出：

```text
packaging/fnos/Teldeck_<version>_x86.fpk
packaging/fnos/Teldeck_<version>_x86.fpk.sha256
```

包内二进制为 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64` 静态构建。构建前会运行 `tests/fnos_packaging_contract_test.py`。

## 运行模型

- 应用名：`Teldeck`；独立用户与组同名，`run-as=package`。
- HTTPS 管理端口：`18787`。
- GramVault 移动 API：默认绑定 `203.0.113.2:18788`，可在安装向导中留空关闭。
- 私有状态：`${TRIM_PKGVAR}/data`，包括 SQLite、账号配置、Telegram Session、设备配对、bcrypt 哈希和 TLS。
- 下载目录：飞牛共享目录 `Teldeck/downloads`，生命周期脚本从 `TRIM_DATA_SHARE_PATHS` 解析实际路径。
- 桌面入口：应用中心同源 CGI 入口以 `302` 跳转到 `https://teldeck.example.com/`，并在 HTTPS iframe 中显示；公网不直接开放 `18787`。
- 停止：先发送 `SIGTERM`，最多等待 30 秒完成安全停止，超时才发送 `SIGKILL`。
- 状态：PID 必须指向包内精确二进制，且 `GET /api/health` 成功。

## 安全边界

- 安装向导不提供默认密码，强制至少 12 个字符；回调只保存 `0600` bcrypt 哈希。
- 非回环管理入口继续强制 TLS、Secure Cookie 和精确 Origin；CSP `frame-ancestors` 只允许 `https://nas.example.com`，其他站点不能嵌入。
- Telegram API Hash、Session、2FA、代理密码和管理员明文不得进入 FPK、Git、普通日志或命令行。
- 升级只替换包内二进制、UI 与生命周期脚本，不删除 `${TRIM_PKGVAR}` 或下载共享目录。
- 卸载、清除数据、覆盖正式 Session、同时启动 Docker/原生双实例均属于生产高风险操作，必须先备份并取得二次确认。

## Docker 迁移注意事项

正式迁移必须冷停旧容器后进行，严禁两个实例同时使用同一 Telegram Session。迁移时除复制 `state/data` 与 `state/downloads` 外，还要：

1. 将 SQLite `downloads.target_path/temp_path` 中的 `/app/downloads` 前缀替换为原生共享目录；
2. 将账号代理从 Docker 网关地址改成 FNOS 原生可达的实际代理地址；
3. 递归调整为 `Teldeck` 包用户所有权，并保持私有目录 `0700`、敏感文件 `0600`；
4. 核对 SQLite `quick_check`、账号 `authorized`、Session 权限、下载文件与 `.part`；
5. 验证 HTTPS 管理、移动 API、应用中心启停、重启持久化和一次真实续传。

失败时先停止原生应用，再恢复迁移前冷备份和旧 Compose；不得让两个实例并行回滚。
