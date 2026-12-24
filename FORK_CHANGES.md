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
- 放置方式：在末尾以 `\n `（换行加一个前导空格）拼接为一行空格分隔的标签，不做去重处理。前导空格可避免同步到 Obsidian 等 Markdown 单行列表折叠换行时，首个标签紧贴前文无法解析。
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

## 回复确认消息补打标签（Reply-to-Tag）

回复 Bot 的 Memo 保存/更新确认消息并发送纯文本时，不创建新 Memo，而是解析目标 `memos/<uid>` 并追加标签到原 Memo。

- 触发条件：被回复消息来自 Bot 且包含合法的 `memos/<uid>`，当前消息不是转发消息且不带附件。
- 标签解析：按空白字符或中英文逗号分隔，自动补全前导 `#` 并去重（保留输入顺序）。
- 写入规则：对比 Memo 已有标签去重；若正文最后一行全为 `#tag`，则在同一行以空格追加，否则另起一行并在首个标签前加一个空格（`\n #tag`）追加，兼容折叠换行的 Markdown/Obsidian 单行列表同步。
- 反馈方式：在用户回复的标签消息上添加 Emoji Reaction（新增成功 `👍`、全部已存在 `👌`），并原地编辑原确认卡片展示 `Tags: ...`（优先使用服务端返回的 `memo.Tags`，保留原按钮）；若原消息不可编辑则自动回退为静默回复。

## 转发附言自动打标（双向短窗口 + 多选批量）

针对 Telegram 客户端转发时同时输入附言会拆成两条独立消息、且发送顺序随入口不同（先转发后附言 / 先附言后转发）的问题，新增基于纯 `#tag` 识别与双向短窗口的自动打标：

- 识别条件：非转发、无附件、非回复 Bot 确认消息，且文本中每个词均以 `#` 开头（支持空白及中英文逗号分隔）。普通文本消息零延迟、不会被拦截。
- **转发在前、附言在后（5s 窗口）**：等待同一会话最近一批转发消息（含多选转发的多条消息）全部完成创建后，统一 `PATCH` 追加标签并发送一条汇总确认（相册多图自动去重）。
- **附言在前、转发在后（2s 窗口）**：暂存纯 `#tag` 附言，窗口内到达的转发消息（含多选批量转发）直接把标签并入 `CreateMemo` 正文（零额外 `PATCH`）；窗口超时无转发则回落为普通 Memo 创建。

## 自动镜像构建（GitHub Actions）

新增 `.github/workflows/docker.yml`，不修改官方 `Dockerfile` 与 `release.yml`：

- **推送目标**：GHCR（`ghcr.io/<owner>/<repo>`），使用内置 `GITHUB_TOKEN`（`packages: write`）。
- **目标架构**：`linux/amd64,linux/arm64`。
- **触发条件**：`push` 到 `main` 分支（含 `paths` 过滤：`cmd/**`、`internal/**`、`go.mod`、`go.sum`、`Dockerfile`、`.dockerignore`、`scripts/release_version.sh`、`.github/workflows/docker.yml`）以及手动触发 `workflow_dispatch`。
- **镜像标签**：默认分支推送打 `latest` 和 `sha-<commit>`。
- **构建参数与缓存**：复用 `scripts/release_version.sh development-version` 生成 `VERSION`，传入 `COMMIT=${{ github.sha }}`，并启用 `type=gha` 构建缓存。

## 修改文件清单

- `internal/config/config.go`、`internal/config/config_test.go`：解析并校验 `FORWARD_ORIGIN_POSITION` 和 `DEFAULT_TAGS`。
- `internal/bot/service.go`：在 `bot.Options` 和 `Service` 中新增 `ForwardOriginPosition` 与 `DefaultTags`，并初始化 `forwardTags`。
- `internal/bot/content.go`、`internal/bot/content_test.go`：新增 `formatMessageContent` 和 `appendDefaultTags` 及对应单元测试。
- `internal/bot/capture.go`：在空消息校验之前调用 `formatMessageContent`，校验通过后再调用 `appendDefaultTags`；回复 Bot 确认消息的纯文本分流至 `handleReplyTag`；纯 `#tag` 与转发消息接入双向短窗口打标，核心创建逻辑提取为 `saveMessageAsMemo`。
- `internal/bot/reply.go`：新增 `react` 辅助方法调用 Telegram `SetMessageReaction`。
- `internal/bot/tag.go`、`internal/bot/tag_test.go`：实现 Reply-to-Tag 解析、标签去重追加、原地更新确认卡片 + Emoji Reaction 反馈（含回退回复）、批量 `applyTagsToMemos` 及对应单元/集成测试。
- `internal/bot/forward_tags.go`、`internal/bot/forward_tags_test.go`：实现双向短窗口转发附言关联与多选批量打标及并发测试。
- `cmd/memogram/main.go`：将新增配置项透传给 `bot.New`。
- `.github/workflows/docker.yml`：新增 GHCR 多架构镜像自动构建工作流。
