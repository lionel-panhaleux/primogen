# Board

What must change. The goal is zero. Completion is deletion: no closed state,
no archive. Context lives in [`docs/`](docs/index.md), never here. Order is
priority, by the ranking rules of [`docs/roadmap.md`](docs/roadmap.md). At
most 12 lines: adding a thirteenth means removing one. A line waiting on a
date or an outside event is not a line.

---

- **Human landing page at `mcp.krcg.org`, browser `/mcp` redirect, `llms.txt` and `README.md`** (`board/landing-page.md`): `GET /` serves a self-contained Black Chantry V5 / WoD HTML landing page for humans (reusing `/icon.svg`, copyable `/mcp` endpoint, setup for Claude, ChatGPT, Gemini, Claude Code, `mcp.json` and local CLI/stdio, what works without sign-in vs what VEKN Archon sign-in adds and `/mcp/member`, starter questions, and KRCG/status/`llms.txt`/GitHub/Dark Pack links) while returning `knowledge/llms.txt` when `Accept` prefers `text/markdown` or `text/plain` (`Vary: Accept`) and keeping `/llms.txt` unchanged; browser `GET` requests (`Accept: text/html` without `text/event-stream`) to `/mcp` and `/mcp/member` redirect to `/#connect`; `knowledge/llms.txt` separates assistant `/mcp` usage (and public vs Archon member data) from app-builder APIs with every link answering; and `README.md` adds ChatGPT, `mcp.json` and `/mcp/member` sign-in guidance. Done when `GET /` serves valid HTML by default and `knowledge/llms.txt` under `Accept: text/markdown` or `text/plain`, browser `GET /mcp` redirects while non-HTML `GET /mcp` still returns `405`, every link of `knowledge/llms.txt` passes the catalog check, `gofmt -l .` is empty, and `go vet ./...` and `go test ./...` pass. Docs: product.md, operations.md.

<!-- completed-since-upkeep: 3 -->
