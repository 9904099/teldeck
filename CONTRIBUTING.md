# 贡献指南

感谢你愿意给 Teldeck 提改进。

## 开工前

- 提 **Bug** 请说明：复现步骤、期望行为、实际行为、版本号（`./dist/teldeck --version`）、系统与部署方式（单二进制 / Docker / fnOS）
- 提 **需求** 请先确认它没有超出 [需求边界](./docs/requirements.md)

涉及 Telegram 账号、Session、下载目录或凭据的问题，**请不要在 issue 里贴 Session 文件、密码哈希、API Hash 或完整路径**。

## 本地开发

```bash
git clone https://github.com/9904099/teldeck.git
cd teldeck
make verify          # go test ./... + go build + go vet
go test -race ./...  # 竞态检测
```

需要 Go 1.24 或更高版本。

## 提交前门禁

以下几项必须全绿，CI 也会跑同样的一套：

```bash
gofmt -l .      # 必须为空
go vet ./...
go test ./...
go test -race ./...
go build ./...
```

如果要改动飞牛 fnOS 打包（`packaging/fnos/`），还要跑打包契约测试：

```bash
bash tests/fnos_packaging_contract_test.py
```

## 代码约定

- 行尾统一 **LF**。Windows 上请确认 `core.autocrlf` 不会把 `packaging/fnos/cmd/*` 生命周期脚本写成 CRLF —— 这类脚本带 CRLF 在 fnOS 上会直接 `syntax error near unexpected token`
- 前端资产通过 `//go:embed` 内嵌进二进制，改完必须重新编译才生效
- 新增 HTTP 路由要同步更新 `internal/server/app_test.go`；修改前端结构要同步更新 `internal/server/server_test.go` 里的契约断言

## 提交信息

用中文或英文均可，一句话说清「改了什么、为什么」。涉及版本发布时在正文中写明门禁与验证结果。
