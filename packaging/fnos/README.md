# 飞牛 fnOS 原生 FPK 打包与运行说明

本目录将 Teldeck 的同一份 Go 源码构建为飞牛 fnOS 原生应用安装包（`.fpk`），无需依赖 Docker 运行时。

## 构建

前置条件：Go 1.24+、飞牛官方打包工具 `fnpack`。若 `fnpack` 不在 `PATH` 中，可通过 `FNPACK_BIN` 指定绝对路径；本地未配置开发者签名证书时可设置 `FNPACK_FLAGS="--nosign"`。

```bash
FNPACK_FLAGS="--nosign" make fnos-package
```

输出产物：

```text
packaging/fnos/Teldeck_<version>_x86.fpk
packaging/fnos/Teldeck_<version>_x86.fpk.sha256
```

包内二进制为 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64` 纯静态构建，打包前会自动执行 `tests/fnos_packaging_contract_test.py` 与脚本行尾/语法守卫。

## 运行模型

- 应用标识：`appname = teldeck`，显示名称 `Teldeck`，以独立包用户 `teldeck:teldeck`（`run-as=package`）隔离运行。
- HTTPS 管理端口：默认 `18787`（安装向导支持配置 `1024–65535`）。
- 管理入口 Origin：安装向导支持自定义任意精确 HTTPS Origin（如局域网直连 `https://192.168.1.100:18787` 或反向代理域名 `https://teldeck.example.com`），应用自动按该主机名/IP 生成自签名后端 TLS 证书。
- 飞牛桌面嵌入（可选）：安装向导支持填写飞牛桌面的精确 HTTPS Origin（如 `https://nas.example.com`）以开放 CSP `frame-ancestors`；留空则默认 `frame-ancestors 'none'` 禁止任何页面嵌入。
- 远程配对移动 API（可选）：默认留空关闭；如需启用，可绑定组网网卡单播 IPv4:端口（如 `100.64.0.10:18788`），不允许绑定 `0.0.0.0` 或 `127.0.0.1`。
- 私有状态目录：`${TRIM_PKGVAR}/data`（`0700`），保存 SQLite、账号配置、Telegram Session、设备配对、管理员 bcrypt 哈希与 TLS 私钥。
- 默认下载共享目录：`teldeck/downloads`（生命周期脚本从 `TRIM_DATA_SHARE_PATHS` 自动解析，亦可在应用内授权飞牛其他共享文件夹）。
- 桌面入口：`app/ui/config` 注册飞牛桌面图标（`"type": "iframe"`、`"allUsers": true`），点击桌面图标直接在飞牛桌面窗口内经同源 CGI（`/cgi/ThirdParty/teldeck/index.cgi`）`302 Found` 加载管理入口。
- 启停与健康检查：停止时先发送 `SIGTERM`，最多等待 30 秒完成数据库与分片安全落盘，超时才发送 `SIGKILL`；运行状态同时校验包内二进制身份与 `GET /api/health`。

## 反向代理参考

若使用飞牛内置 OpenResty / Nginx 为 Teldeck 提供公网或内网域名证书终止，可参考：

- 站点模板：`packaging/fnos/openresty/teldeck.example.com.conf`
- 反向代理片段：`packaging/fnos/openresty/root.conf`

务必确保安装向导填写的 `wizard_access_origin` 与浏览器实际访问的 `https://域名[:端口]` 逐字符一致。

## 安全与升级注意事项

- 安装向导不提供默认密码，强制 12–72 位 ASCII 可打印字符；仅写入 `0600` 的 bcrypt 哈希文件。
- 原位升级会自动修复 `${TRIM_PKGVAR}/data` 与 `${TRIM_PKGVAR}/runtime` 的 `0700`/`0600` 权限，并完整保留已配置的 `access.origin`、`web.access`、Telegram Session 与下载任务队列。
- 严禁多个实例（例如旧容器与原生 FPK）同时挂载或复用同一份 Telegram Session，迁移前必须先冷停旧实例并备份数据目录。
