# Human landing page at `mcp.krcg.org`, browser `/mcp` redirect, `llms.txt` and `README.md`

Context agreed with the owner (2026-11-28). Delete this file when the board line lands.

## Aesthetic direction for `GET /` HTML

Match the approved **understated World of Darkness / Black Chantry V5** direction (and `/icon.svg` from Line 1):
- **Palette:** cold architectural darks (`#0B0C0F` / `#111216` obsidian, `#181A22` slate card surface, `#262932` hairline borders), crisp bone/parchment typography (`#EAE5DC` primary, `#9AA0AE` secondary), and semantic arterial crimson (`#C41E2A`) strictly for focal accents — **zero gold filigree, zero gradients/casino glow, zero external JS frameworks or trackers**. Support clean light mode via `prefers-color-scheme: light` (`#F3EFE7` parchment ground, `#18181B` ink) or keep dark-first high-contrast readability.
- **Self-contained in the Go binary**, linking `/icon.svg` as `<link rel="icon" type="image/svg+xml" href="/icon.svg">` and header mark.

## Content & behavior

1. **`GET /` content negotiation (`serve.go`)**:
   - Always set `Vary: Accept`.
   - When `Accept` explicitly prefers `text/markdown` or `text/plain` and does **not** include `text/html`, serve `r.live.Bundle().Catalog` (`knowledge/llms.txt`) as `text/plain; charset=utf-8`.
   - Otherwise (browsers, link previews, default `curl`), serve the HTML landing page (`text/html; charset=utf-8`):
     - **Hero**: `/icon.svg` mark, **Primogen** title, concise subtitle (VTES councilor for any AI assistant: verbatim card texts, official rulings with archive links, computed deck analysis & tournament meta; no LLM on the server).
     - **Connect (`#connect`)**: copyable `https://mcp.krcg.org/mcp` endpoint (`Works immediately — no account or sign-in needed`) with concise setup instructions for **Claude** (Web / Desktop / Mobile), **ChatGPT**, **Gemini**, **Claude Code**, **`mcp.json`** (Cursor / VS Code / Antigravity), and **Local CLI & stdio** (`go install github.com/lionel-panhaleux/primogen@latest`).
     - **Public by default vs VEKN Member sign-in (Archon)**: side-by-side summary of everything available without sign-in vs what VEKN Archon OAuth adds (planned & finished Archon tournaments, full standings & finals tables, player ratings & world/national rankings, member histories & published Archon decklists by VEKN ID, leagues, and full-field play vs win conversion in `vtes_meta`), noting both OAuth on `https://mcp.krcg.org/mcp` and `https://mcp.krcg.org/mcp/member` for clients that only start OAuth on an initial `401`.
     - **Starter questions**: the 3 bar-setting questions from `docs/product.md` (Freak Drive after superior Kiss of Ra, deck improvement, current meta).
     - **Footer**: KRCG services (`rulings.krcg.org`, `usenet.krcg.org`, `static.krcg.org`, `api.krcg.org`, `archon.vekn.net`, `engine.krcg.org`), `/llms.txt`, `/status`, GitHub repository, MIT license & Paradox Interactive Dark Pack notice.
   - `GET /llms.txt` continues to serve `knowledge/llms.txt` (`text/plain; charset=utf-8`) unconditionally.

2. **Browser `GET /mcp` and `GET /mcp/member` redirect (`serve.go`)**:
   - When `r.Method == http.MethodGet`, `Accept` contains `text/html`, and `Accept` does **not** contain `text/event-stream`, redirect (`303 See Other`) to `/#connect`.
   - Non-HTML `GET /mcp` (including MCP SSE probes) still reaches the MCP handler (`405 Method Not Allowed`), and non-HTML `GET /mcp/member` without a token still returns `401`.

3. **`knowledge/llms.txt` & `README.md`**:
   - Tighten `knowledge/llms.txt`'s intro and `## Primogen` bullets so assistants answering VTES questions are clearly routed to `/mcp` (with public vs VEKN Archon member capabilities and `/mcp/member` stated cleanly) while developers building apps are routed to `vtes.json` and the OpenAPI schemas. Every `[label](url)` in `knowledge/llms.txt` is checked by `serve.go`'s `deadLinks` — ensure every link is an absolute live URL that answers `GET`.
   - Update `README.md` "Connect your assistant" to include ChatGPT, a `mcp.json` snippet, and how VEKN members trigger Archon sign-in (`/mcp` OAuth or `/mcp/member`).
