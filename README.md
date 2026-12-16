# AgenTavern

Go + Svelte 的新酒馆：兼容 SillyTavern 的角色卡 / 世界书 / MVU 卡 / 前端卡，并以导演 Agent 驱动叙事。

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

1. **添加供应商并创建模型方案**：打开「模型」页面，添加供应商（支持 `openai_chat` / `openai_responses` / `anthropic` / `gemini`）、填写 Base URL 与 API Key 并刷新模型列表，随后新建「模型方案」并设为默认（也可在「设置」中单独指定后台模型方案）。
2. **导入卡和预设**：在「角色卡」页面拖放或选择 SillyTavern 角色卡（PNG/JSON）、预设 JSON、世界书或正则脚本导入；可在「预设」页面切换当前预设并编辑条目。
3. **新建聊天**：点击导入的角色进入详情页，选择开场白与人设后点击「开始新聊天」，即可在聊天界面进行对话、切换 Swipe、查看状态与记忆。

## 开发

```sh
make frontend          # 单独构建前端到 web/dist（被 Go 内嵌）
make backend           # 单独编译 bin/agentavern
```

前端热更新：一个终端运行 `make dev`，另一个终端运行 `cd frontend && npm run dev`（`/api` 会代理到后端）。

## 致谢与参考项目

- **[SillyTavern](https://github.com/SillyTavern/SillyTavern)**（AGPL-3.0）：兼容其角色卡（V1–V3 PNG/JSON）、世界书、预设与正则数据格式及消息 DOM 约定；为独立实现，未复制其源码。
- **[JS-Slash-Runner（酒馆助手）](https://github.com/N0VI028/JS-Slash-Runner)**（PolyForm NonCommercial 1.0.0）：本项目的同源 iframe 兼容层（`TavernHelper`、变量、`getChatMessages`/`setChatMessages`、事件总线、`injectPrompts`、世界书 API、`generate`/`generateRaw` 等）为独立实现，仅对齐公开 API 名称与参数语义，未复制其源码或类型定义文件。
- **[LittleWhiteBox（小白X）](https://github.com/RT15548/LittleWhiteBox)**（Based on LittleWhiteBox by biex）：消息显示侧正则与同源代码块切分、深度限制（`render_depth`）、`/xbgetvar` / `/xbsetvar` 等斜杠命令及兼容生成接口的设计参考并基于 LittleWhiteBox。
- **[ST-Prompt-Template](https://github.com/zonde306/ST-Prompt-Template)**（AGPL-3.0）：EJS 提示词模板引擎与装饰器/函数语义为独立实现，仅依据公开文档对齐行为，未复制其源码。
- **[MagVarUpdate（MVU）](https://github.com/MagicalAstrogy/MagVarUpdate)**（MIT）：兼容 MVU 变量格式（`[value, description]` 元组、`$meta` 模板/规则）及 Zod v4 `registerMvuSchema` 精确 schema 提取。
- **[models.dev](https://github.com/anomalyco/models.dev)**（MIT）：内置的模型目录与定价快照（`internal/catalog/snapshot.json.gz`）生成自 [models.dev](https://models.dev/)。
- **内置第三方运行时库**：前端兼容层打包的 `DOMPurify`、`jQuery`、`Lodash`、`toastr`、`yaml`、`zod` 及后端 EJS 内嵌的 `Lodash`（`internal/ejs/lodash.min.js`）均随各自许可证一同分发（见 `/compat/vendor/` 与 `internal/ejs/LICENSE`）。

## 许可证

本项目基于 [Apache License 2.0](LICENSE) 开源（`Copyright 2026 Felix Chen`）。
