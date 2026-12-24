# Fork 修改说明

本 Fork 基于官方 `usememos/telegram-integration`，新增了两个环境变量配置项。为减少后续同步上游时的合并冲突，`README.md` 和 `.env.example` 保持未修改。

## 新增环境变量

### `FORWARD_ORIGIN_POSITION`

控制转发消息的 `Forwarded from ...` 来源行开关及放置位置。

- 可选值（大小写不敏感，自动去除首尾空白）：
  - `top`（默认）：放在消息正文之前（与官方行为一致）。
  - `bottom`：放在消息正文之后。
  - `none`：不输出 `Forwarded from ...` 来源行。
- 传入其他非法值时，服务会在启动阶段报错退出。

### `DEFAULT_TAGS`

为保存的 Memo 自动附带默认标签。

- 格式：逗号分隔（与 `ALLOWED_USERNAMES` 风格一致），自动忽略空项。
- 兼容带或不带前导 `#`（例如 `telegram, #inbox` 会规范化为 `#telegram #inbox`）。
- 放置方式：在末尾以单个 `\n` 拼接为一行空格分隔的标签，不做去重处理。
- 空消息或不支持的消息（无文本、无转发来源且无附件）仍会被拒绝，不会仅因配置了默认标签而创建 Memo。
- 纯附件消息（如无文字说明的图片/文件/语音）同样会附带默认标签作为 Memo 正文。

## 配置与输出示例

```env
FORWARD_ORIGIN_POSITION=bottom
DEFAULT_TAGS=telegram,inbox
```

转发一条文本消息后，生成的 Memo 内容为：

```text
正文内容
Forwarded from [Name](https://t.me/username)
#telegram #inbox
```

## 自动镜像构建（GitHub Actions）

新增 `.github/workflows/docker.yml`，不修改官方 `Dockerfile` 与 `release.yml`：

- **推送目标**：GHCR（`ghcr.io/<owner>/<repo>`），使用内置 `GITHUB_TOKEN`（`packages: write`）。
- **目标架构**：`linux/amd64,linux/arm64`。
- **触发条件**：`push` 到 `main` 分支（含 `paths` 过滤：`cmd/**`、`internal/**`、`go.mod`、`go.sum`、`Dockerfile`、`.dockerignore`、`scripts/release_version.sh`、`.github/workflows/docker.yml`）以及手动触发 `workflow_dispatch`。
- **镜像标签**：默认分支推送打 `latest` 和 `sha-<commit>`。
- **构建参数与缓存**：复用 `scripts/release_version.sh development-version` 生成 `VERSION`，传入 `COMMIT=${{ github.sha }}`，并启用 `type=gha` 构建缓存。

## 修改文件清单

- `internal/config/config.go`、`internal/config/config_test.go`：解析并校验 `FORWARD_ORIGIN_POSITION` 和 `DEFAULT_TAGS`。
- `internal/bot/service.go`：在 `bot.Options` 和 `Service` 中新增 `ForwardOriginPosition` 与 `DefaultTags`。
- `internal/bot/content.go`、`internal/bot/content_test.go`：新增 `formatMessageContent` 和 `appendDefaultTags` 及对应单元测试。
- `internal/bot/capture.go`：在空消息校验之前调用 `formatMessageContent`，校验通过后再调用 `appendDefaultTags`。
- `cmd/memogram/main.go`：将新增配置项透传给 `bot.New`。
- `.github/workflows/docker.yml`：新增 GHCR 多架构镜像自动构建工作流。
