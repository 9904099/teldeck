# 贡献指南 (Contributing to Teldeck)

感谢您对 **Teldeck** 的关注与贡献！在提交 Issue 或 Pull Request 前，请阅读以下规范。

## 开发环境要求

- **Go**: 1.24 或更高版本（纯 Go 构建，`CGO_ENABLED=0`）
- **Node.js**: 20 或更高版本（用于运行 `tests/*.cjs` 前端交互测试）
- **Python**: 3.10 或更高版本（用于运行 `tests/fnos_packaging_contract_test.py`）

## 行尾与代码格式要求

仓库通过 `.gitattributes` 强制使用 **LF (`\n`)** 行尾（尤其是 `packaging/fnos/` 下的生命周期脚本在 CRLF 下会导致飞牛 fnOS 执行失败）。

提交代码前请务必执行：

```bash
gofmt -w .
go vet ./...
go test -race ./...
make cross-build
make fnos-contract
for t in tests/*.cjs; do
  [ "$(basename "$t")" = "proxy_ui_helpers.cjs" ] && continue
  node --test "$t"
done
```

## 安全与隐私红线

1. **严禁提交任何真实凭据或隐私信息**：请勿在代码、测试或文档中包含真实的 Telegram `api_id` / `api_hash`、Session 文件、代理密码、个人域名、内网真实拓扑 IP（测试请统一使用 RFC 5737 `192.0.2.0/24`、`203.0.113.0/24` 与 RFC 2606 `example.com`）。
2. **严禁引入绕过限制的功能**：不接受任何绕过 Telegram 内容保护（`noforwards`）、自毁消息、付费墙或访问控制的 PR。
3. **保持默认安全（Fail-Closed）**：非回环监听必须维持强制 TLS、管理员认证、`__Host-` Secure Cookie、CSRF 与精确 Origin 校验；路径操作不得绕过下载根目录与符号链接检查。
