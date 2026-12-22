# 安全策略 (Security Policy)

## 支持版本

| 版本 | 安全更新支持 |
| --- | --- |
| `2.0.x` | 支持 |
| `< 2.0` | 不再维护，请升级至 `2.0.0+` |

## 安全设计原则

- **非回环强制加密与认证**：当 `--listen` 绑定非回环地址（如 `0.0.0.0` 或局域网 IP）时，进程强制要求启用管理员认证、TLS 证书与 Secure Cookie，缺失任一项均直接拒绝启动。
- **最小权限文件存储**：数据目录强制 `0700`，管理员密码仅存储 `0600` 的 bcrypt 哈希，TLS 私钥与 Telegram 账号凭据强制 `0600`。
- **同源与嵌入防护**：所有状态变更 API 强制校验会话 CSRF Token 与精确浏览器 `Origin`；默认输出 `Content-Security-Policy: frame-ancestors 'none'`，仅在显式配置 `--frame-ancestor`（精确 HTTPS Origin）时允许指定桌面宿主嵌入。
- **目录沙箱隔离**：所有目录浏览、下载落盘与文件删除严格限制在已授权下载根目录内，拒绝 `..` 路径穿越与任何层级的符号链接逃逸。

## 报告安全漏洞

如果您在 Teldeck 中发现了潜在的安全漏洞（如认证绕过、CSRF、路径穿越、敏感信息泄露等）：

1. **请勿在公开 Issue 中披露漏洞细节。**
2. 请通过 GitHub 仓库的 **Security → Report a vulnerability**（Private Vulnerability Reporting）提交详细复现步骤与影响范围说明。
3. 我们将在核实后尽快提供修复补丁并在发布说明中致谢。
