# AgenTavern

<img src="frontend/public/favicon.svg" alt="AgenTavern" width="96" />

English | [简体中文](README.md)

A SillyTavern alternative written in Go + Svelte  
Agentic writing powered by [GoAI](https://goai.sh/)  
Compatible with *most* SillyTavern Character Cards / Lorebooks / MVU Cards / Frontend Cards

## Quick Start

### Binary Deployment

1. Download and extract the archive for your platform (Linux / macOS / Windows / FreeBSD) from [Releases](https://github.com/ailelix/AgenTavern/releases)
2. Copy [example.toml](example.toml) from the archive to `config.toml`, and customize the listen address, port, access password, or database as needed (omit the config file to use defaults)
3. Enjoy!

```sh
./agentavern start -c config.toml
```

### Docker

```sh
docker run -d --name agentavern \
  -p 28080:28080 \
  -v ./config.toml:/app/config.toml:ro \
  -v ./data:/app/data \
  ghcr.io/ailelix/agentavern:latest
```

Without a mounted `config.toml`, the image listens on `0.0.0.0:28080` by default and persists the SQLite database and asset files under `/app/data`.

### Optional Access Password

Authentication is disabled by default. To protect access on a LAN or public network, set `password` under `[server]` in `config.toml`:

```toml
[server]
host = "0.0.0.0"
port = 28080
password = "your-access-password"
```

Leaving `password` empty or omitted disables login authentication. When enabled, all `/api/*` endpoints (except `/api/health`, `/api/auth/*`, and frontend static assets) require logging in via `/login` with a signed cookie.

## First-Time Setup

1. **Add a Provider and Model Profile**: Open the **Models** page, add a provider and pick its source: one of four Custom protocols (OpenAI Completions / OpenAI Responses / Anthropic Messages / Gemini, prefilled with the official endpoint and changeable to a relay or local server), or a named source such as AWS Bedrock, Azure, Vertex AI, Mistral, xAI, DeepSeek, MiniMax, Cohere, Groq, Perplexity, OpenRouter or Cloudflare Workers AI. Enter its credentials and refresh the model list. Then create a **Model Profile** and set it as default (you can also assign a separate background profile in **Settings**).
2. **Import Cards and Presets**: On the **Characters** page, drag and drop or select SillyTavern character cards (PNG/JSON), preset JSON files, lorebooks, or regex scripts to import. Switch the active preset and edit entries on the **Presets** page.
3. **Start a Chat**: Open an imported character, pick a greeting and persona, and click **Start New Chat** to chat, switch swipes, and inspect state and memory.

## Building from Source & Development

```sh
make all               # Build frontend (web/dist) and compile single binary bin/agentavern
make frontend          # Build frontend only into web/dist (embedded by Go)
make backend           # Compile bin/agentavern only
```

Frontend hot reload: run `make dev` in one terminal and `cd frontend && npm run dev` in another (`/api` proxies to the backend).

## Acknowledgements & References

- **[SillyTavern](https://github.com/SillyTavern/SillyTavern)** (AGPL-3.0): Compatible with its character card (V1–V3 PNG/JSON), lorebook, preset, and regex data formats as well as message DOM conventions; independently implemented without copying its source code.
- **[JS-Slash-Runner (Tavern Helper)](https://github.com/N0VI028/JS-Slash-Runner)** (PolyForm NonCommercial 1.0.0): The same-origin iframe compatibility layer (`TavernHelper`, variables, `getChatMessages`/`setChatMessages`, event bus, `injectPrompts`, worldbook APIs, `generate`/`generateRaw`, etc.) is independently implemented, aligning only with public API names and parameter semantics without copying its source code or type definitions.
- **[LittleWhiteBox](https://github.com/RT15548/LittleWhiteBox)** (Based on LittleWhiteBox by biex): Display-side regex and same-origin code-block splitting, depth limiting (`render_depth`), `/xbgetvar` / `/xbsetvar` slash commands, and compatible generation interfaces are designed with reference to and based on LittleWhiteBox.
- **[ST-Prompt-Template](https://github.com/zonde306/ST-Prompt-Template)** (AGPL-3.0): The EJS prompt template engine and decorator/function semantics are independently implemented from public documentation without copying its source code.
- **[MagVarUpdate (MVU)](https://github.com/MagicalAstrogy/MagVarUpdate)** (MIT): Compatible with MVU variable formats (`[value, description]` tuples, `$meta` templates/rules) and exact schema extraction via Zod v4 `registerMvuSchema`.
- **[models.dev](https://github.com/anomalyco/models.dev)** (MIT): The embedded model catalog and pricing snapshot (`internal/catalog/snapshot.json.gz`) is generated from [models.dev](https://models.dev/).
- **Bundled Third-Party Runtime Libraries**: `DOMPurify`, `jQuery`, `Lodash`, `toastr`, `yaml`, and `zod` bundled in the frontend compatibility layer, as well as `Lodash` embedded in the backend EJS runtime (`internal/ejs/lodash.min.js`), are distributed alongside their respective licenses (see `/compat/vendor/` and `internal/ejs/LICENSE`).

## License

Licensed under the [Apache License 2.0](LICENSE) (`Copyright 2026 Felix Chen`).
