# AgenTavern

<img src="frontend/public/favicon.svg" alt="AgenTavern" width="96" />

简体中文 | [English](README_EN.md)

用Go+Svelte编写的SillyTavern Alternative  
利用[GoAI](https://goai.sh/)实现Agentic写作  
兼容*大部分* SillyTavern 角色卡 / 世界书 / MVU卡 / 前端卡

## 快速开始

### 二进制部署

1. 从 [Releases](https://github.com/ailelix/AgenTavern/releases) 下载对应平台（Linux / macOS / Windows / FreeBSD）的压缩包并解压
2. 复制压缩包内的 [example.toml](example.toml) 为 `config.toml`，按需修改监听地址、端口、访问密码或数据库（省略配置文件则使用默认设置）
3. Enjoy！

```sh
./agentavern start -c config.toml
```

### Docker 启动

```sh
docker run -d --name agentavern \
  -p 28080:28080 \
  -v ./config.toml:/app/config.toml:ro \
  -v ./data:/app/data \
  ghcr.io/ailelix/agentavern:latest
```

不挂载 `config.toml` 时，镜像默认监听 `0.0.0.0:28080`，并将 SQLite 数据库与资源文件保存在 `/app/data`

### 设置可选访问密码

默认不启用密码校验。如需在局域网或公网环境下保护访问，在 `config.toml` 的 `[server]` 段设置 `password`：

```toml
[server]
host = "0.0.0.0"
port = 28080
password = "your-access-password"
```

留空或省略该字段即关闭登录认证；启用后，除 `/api/health`、`/api/auth/*` 和前端静态资源外，所有 `/api/*` 请求均需通过 `/login` 页面登录后携带签名 Cookie 访问

## 首次使用

1. **添加供应商并创建模型方案**：打开「模型」页面添加供应商并选择来源：4 个 Custom 协议（OpenAI Completions / OpenAI Responses / Anthropic Messages / Gemini，默认预填官方地址，也可改成中转或本地地址），或 AWS Bedrock、Azure、Vertex AI、Mistral、xAI、DeepSeek、MiniMax、Cohere、Groq、Perplexity、OpenRouter、Cloudflare Workers AI 等具名来源；填写对应凭据后刷新模型列表，随后新建「模型方案」并设为默认（也可在「设置」中单独指定后台模型方案）
2. **导入卡和预设**：在「角色卡」页面拖放或选择 SillyTavern 角色卡（PNG/JSON）、预设 JSON、世界书或正则脚本导入；可在「预设」页面切换当前预设并编辑条目
3. **新建聊天**：点击导入的角色进入详情页，选择开场白与人设后点击「开始新聊天」，即可在聊天界面进行对话、切换 Swipe、查看状态与记忆

## 从源码构建与开发

```sh
make all               # 构建前端（web/dist）并编译单二进制 bin/agentavern
make frontend          # 单独构建前端到 web/dist（被 Go 内嵌）
make backend           # 单独编译 bin/agentavern
```

前端热更新：一个终端运行 `make dev`，另一个终端运行 `cd frontend && npm run dev`（`/api` 会代理到后端）

## 致谢与参考项目

- **[SillyTavern](https://github.com/SillyTavern/SillyTavern)**（AGPL-3.0）：兼容其角色卡（V1–V3 PNG/JSON）、世界书、预设与正则数据格式及消息 DOM 约定；为独立实现，未复制其源码
- **[JS-Slash-Runner（酒馆助手）](https://github.com/N0VI028/JS-Slash-Runner)**（PolyForm NonCommercial 1.0.0）：本项目的同源 iframe 兼容层（`TavernHelper`、变量、`getChatMessages`/`setChatMessages`、事件总线、`injectPrompts`、世界书 API、`generate`/`generateRaw` 等）为独立实现，仅对齐公开 API 名称与参数语义，未复制其源码或类型定义文件
- **[LittleWhiteBox（小白X）](https://github.com/RT15548/LittleWhiteBox)**（Based on LittleWhiteBox by biex）：消息显示侧正则与同源代码块切分、深度限制（`render_depth`）、`/xbgetvar` / `/xbsetvar` 等斜杠命令及兼容生成接口的设计参考并基于 LittleWhiteBox
- **[ST-Prompt-Template](https://github.com/zonde306/ST-Prompt-Template)**（AGPL-3.0）：EJS 提示词模板引擎与装饰器/函数语义为独立实现，仅依据公开文档对齐行为，未复制其源码。
- **[MagVarUpdate（MVU）](https://github.com/MagicalAstrogy/MagVarUpdate)**（MIT）：兼容 MVU 变量格式（`[value, description]` 元组、`$meta` 模板/规则）及 Zod v4 `registerMvuSchema` 精确 schema 提取
- **[models.dev](https://github.com/anomalyco/models.dev)**（MIT）：内置的模型目录与定价快照（`internal/catalog/snapshot.json.gz`）生成自 [models.dev](https://models.dev/)。
- **内置第三方运行时库**：前端兼容层打包的 `DOMPurify`、`jQuery`、`Lodash`、`toastr`、`yaml`、`zod` 及后端 EJS 内嵌的 `Lodash`（`internal/ejs/lodash.min.js`）均随各自许可证一同分发（见 `/compat/vendor/` 与 `internal/ejs/LICENSE`）

## 许可证

本项目基于 [Apache License 2.0](LICENSE) 开源（`Copyright 2026 Felix Chen`）
