# AgenTavern

Go + Svelte 的新酒馆：兼容 SillyTavern 的角色卡 / 世界书 / MVU 卡 / 前端卡，并以导演 Agent 驱动叙事。

设计见 [.claude/docs/specs/2026-12-05-agentavern-design.md](.claude/docs/specs/2026-12-05-agentavern-design.md)。

## 开发

```sh
make frontend          # 构建前端到 web/dist（被 Go 内嵌）
make backend           # 构建 bin/agentavern
./bin/agentavern start # 默认 127.0.0.1:28080；可用 -c config.toml（参考 example.toml）
```

前端热更新：一个终端 `make dev`，另一个 `cd frontend && npm run dev`（`/api` 会代理到后端）。
