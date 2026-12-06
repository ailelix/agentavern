# AgenTavern

Go + Svelte 的新酒馆：兼容 SillyTavern 的角色卡 / 世界书 / MVU 卡 / 前端卡，并以导演 Agent 驱动叙事。

设计见 [.claude/docs/specs/2026-12-05-agentavern-design.md](.claude/docs/specs/2026-12-05-agentavern-design.md)。

## 构建与启动

```sh
make all               # 构建前端（web/dist）并编译单二进制 bin/agentavern
./bin/agentavern start # 默认监听 http://127.0.0.1:28080
```

也可通过 `-c` 指定配置文件（参考 [example.toml](example.toml)）：

```sh
./bin/agentavern start -c config.toml
```

### 设置可选访问密码

默认不启用密码校验。如需在局域网或公网环境下保护访问，在配置文件的 `[server]` 段设置 `password`：

```toml
[server]
host = "127.0.0.1"
port = 28080
password = "your-access-password"
```

留空或省略该字段即关闭登录认证；启用后，除 `/api/health`、`/api/auth/*` 和前端静态资源外，所有 `/api/*` 请求均需通过 `/login` 页面登录后携带签名 Cookie 访问。

## 首次使用（三步开始）

1. **添加连接并设为主连接**：打开「设置 → 连接」，填写模型接口（`openai_chat` / `openai_responses` / `anthropic` / `gemini`）、模型名称与 API Key 并测试通过，随后在「设置 → 模型与 Agent」中将其设为「主连接」。
2. **导入卡和预设**：在「角色」页面拖放或选择 SillyTavern 角色卡（PNG/JSON）、预设 JSON、世界书或正则脚本导入；导入预设后可直接设为当前预设（或在「设置 → 预设」中切换）。
3. **新建聊天**：点击导入的角色进入详情页，选择开场白与人设后点击「开始新聊天」，即可在聊天界面进行对话、切换 Swipe、查看状态与记忆。

## 开发

```sh
make frontend          # 单独构建前端到 web/dist（被 Go 内嵌）
make backend           # 单独编译 bin/agentavern
```

前端热更新：一个终端运行 `make dev`，另一个终端运行 `cd frontend && npm run dev`（`/api` 会代理到后端）。

## 致谢与兼容说明

- **JS-Slash-Runner（酒馆助手）**：本项目的同源 iframe 兼容层（`TavernHelper`、变量、`getChatMessages`/`setChatMessages`、事件总线、`generate`/`generateRaw` 等）为独立实现，仅对齐公开 API 名称与参数语义，未复制其源码或类型定义文件。
- **Based on LittleWhiteBox by biex**（Apache-2.0）：消息显示侧正则与同源代码块切分、深度限制（`render_depth`）、`/xbgetvar` / `/xbsetvar` 等斜杠命令及兼容生成接口的设计参考并基于 LittleWhiteBox。
- **MagVarUpdate（MVU）**：兼容 MVU 变量格式（`[value, description]` 元组、`$meta` 模板/规则）及 Zod v4 `registerMvuSchema` 精确 schema 提取；内置运行时依赖 `DOMPurify`、`jQuery`、`Lodash`、`toastr`、`yaml` 与 `zod` 均随对应许可证一同打包于 `/compat/vendor/`。
