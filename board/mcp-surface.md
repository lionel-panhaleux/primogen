# MCP surface, instructions, prompts, protocol compliance and unauthenticated Archon UX

Context agreed with the owner (2026-11-28). Delete this file when the board line lands.

## Approved `/icon.svg` (Proposal `1A` — V5 Dagger Signet `P` with centered VTES blood drop)

Serve verbatim at `GET /icon.svg` (`Content-Type: image/svg+xml; charset=utf-8`, `Cache-Control: public, max-age=86400`, with CORS) and reference from `mcp.Implementation.Icons` and `/.well-known/mcp.json`:

```xml
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" fill="none">
  <rect x="3" y="3" width="58" height="58" rx="12" fill="#111216" stroke="#262932" stroke-width="1.5"/>
  <path fill-rule="evenodd" clip-rule="evenodd" d="M16.8 10.2H36.4C46.0 10.2 51.8 16.2 51.8 25.5C51.8 34.8 46.0 40.8 36.4 40.8H26.6L23.6 57.5L20.6 40.8H16.4L20.6 36.4V14.6L16.8 10.2ZM26.2 15.4V35.6H35.8C42.2 35.6 46.2 31.8 46.2 25.5C46.2 19.2 42.2 15.4 35.8 15.4H26.2Z" fill="#EAE5DC"/>
  <path d="M 35.80 17.20 C 35.99 22.47, 40.50 25.71, 40.50 28.18 C 40.50 30.62, 38.40 32.60, 35.80 32.60 C 33.20 32.60, 31.10 30.62, 31.10 28.18 C 31.10 25.71, 35.61 22.47, 35.80 17.20 Z" fill="#C41E2A"/>
</svg>
```

## Key details & Go SDK traps to avoid

1. **MCP `Implementation` & `ServerOptions` (`internal/tools/server.go`)**:
   - `Name: "primogen"`, `Title: "Primogen"`, `Description` (~200 chars: official card texts and rulings, rules evidence, deck analysis and tournament meta; public tools need no sign-in; VEKN Archon sign-in adds standings, player ratings and full-field meta), `Version: Version()`, `WebsiteURL: "https://mcp.krcg.org"`, `Icons: []mcp.Icon{{Source: "https://mcp.krcg.org/icon.svg", MIMEType: "image/svg+xml", Sizes: []string{"any"}}}`.
   - Explicit `Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}, Prompts: &mcp.PromptCapabilities{}}` (otherwise Go SDK `v1.8.0` advertises unused `"logging": {}` and stateless-impossible `"listChanged": true`).
   - `StreamableHTTPOptions` in `serve.go`: set `PropagateRequestCancellation: true`.
   - `GET /.well-known/mcp.json`: server card (`name: "org.krcg.mcp/primogen"`, `title`, `description`, `version`, `websiteUrl`, `icons`, `remotes` with `streamable-http` at `base + "/mcp"`, `authentication` with `required: false`, `methods: ["none", "oauth2"]` when Archon is configured else `["none"]`, and `memberUrl: base + "/mcp/member"` when Archon is configured).

2. **`instructions` (`internal/tools/server.go`)**:
   - Keep the opening paragraph **under 512 characters** (ChatGPT's standalone truncation bound) and include `vtes_card_stats` and `Public tools need no sign-in.`
   - Keep rules quoting + link citing + `vtes_rulings_archive` (`directors: true`) before calling a point unsettled + `vtes_feedback`.
   - Direct the model: when VEKN Archon sign-in would add data (full-field meta, standings, ratings, member records or published Archon decks), give what public data covers first and offer sign-in, naming what it adds.

3. **MCP `Prompts` (`internal/tools/server.go`)**:
   - Register 3 prompts matching `docs/product.md`: `rules` (required `question`), `deck` (required `deck`, optional `goal`), `meta` (optional `scope`).

4. **Tool annotations, descriptions & stale result prose**:
   - Set `DestructiveHint: new(false)` explicitly on all 10 read tools (satisfies OpenAI/Claude connector schema linters where omitted `destructiveHint` defaults to `true`).
   - Trim `vtes_deck` (from 957 chars) and `vtes_rulings_archive` descriptions; reorder `vtes_events` description so unauthenticated capabilities (`links: true` and finished TWDA tournament winners) precede VEKN Archon sign-in features.
   - `internal/tools/deck.go`: replace the stale `"Primogen does not serve theory.md and modules.md..."` sentence (false since `v0.8.0` shipped `vtes_guide`) with a pointer to `vtes_guide` (`topic: "theory"` or `"modules"`), and omit `b.DeckAnalysis` when `dk.draft` is `true` (`b.DeckAdvice` alone closes a draft).
   - `internal/tools/stats.go`: include `b.CardComparison` before `b.DeckAdvice` under `## How to answer`.
   - `internal/tools/meta.go`: deduplicate `## How to answer` against `meta-reading.md` and, when unlogged, instruct the model to note what VEKN Archon sign-in unlocks when full-field play shares, conversion rates or non-winning tournament decklists would help.

5. **Unlogged `vtes_events` TWDA answers & plain-language Archon upsell (`internal/tools/events.go`, `internal/tools/deck.go`, `internal/tools/archon.go`)**:
   - When `MemberFrom(req) == ""`:
     - `linksOnly` (`links: true` alone): unchanged on hosted server.
     - Member-only modes (`member`, `rankings`, `category`, `league`, `rank`, or `state` other than empty/`Finished`): return an actionable error naming what VEKN Archon sign-in unlocks and how to connect (`https://mcp.krcg.org/mcp` with OAuth, or `https://mcp.krcg.org/mcp/member` if their client did not prompt to sign in; or, if `NoVEKNFrom(req)`, telling them to link their VEKN ID at `https://archon.vekn.net`), without raw HTTP `401` jargon. Same plain-language upsell on Archon deck targets in `vtes_deck`.
     - Tournament queries (`tournament`, `country`, `from`/`to`, `format`, `state` empty or `Finished`): serve matching **public TWDA winning-deck events** from `d.b.Decks` (both hosted and local installs — zero Archon export data touched!), clearly labeled as TWDA winners only, followed by a `## More with VEKN Archon sign-in` section explaining what signing in adds and how to connect. If zero TWDA decks match (e.g. an Archon-only code like `MU-2606`), return an actionable error explaining that no public TWDA winner matched and how VEKN Archon sign-in unlocks all Archon tournaments and codes.

6. **OAuth RFC 8707 `resource` binding, CORS & non-VEKN fallback (`archon.go`, `serve.go`)**:
   - Set `ResourceDocumentation: base` on `ProtectedResourceMetadata`.
   - Validate `resource` (RFC 8707) when provided on `/oauth/authorize` (`error=invalid_target` redirect) and `/oauth/token` (`400 invalid_target`) against this server's canonical URIs (`base`, `base+"/"`, `base+"/mcp"`, `base+"/mcp?login=1"`, `base+"/mcp/member"`), seal `Aud: base` into `tokenClaims`, and verify `claims.Aud` in `verifyBearer`.
   - In `/oauth/callback`, when `info.VEKNID == ""`, issue a public-scope code/token (`vekn: ""`, `scope: "public"`) instead of failing with `access_denied`.
   - **Trap in Go SDK `auth.RequireBearerToken`:** if `opts.Scopes` is `[]string{"member"}` while `TokenInfo.Scopes` is `[]string{"public"}`, `RequireBearerToken` rejects the request with `403`. In `requireBearer`, pass `Scopes: []string{"public"}` when the bearer token unseals as a valid non-VEKN access token (`TokenInfo{UserID: "", Scopes: []string{"public"}, Extra: map[string]any{"no_vekn": true}}`), and keep `Scopes: []string{"member"}` otherwise so missing/invalid/expired tokens still get `401` with `WWW-Authenticate: Bearer resource_metadata=..., scope="member"`.
   - Wrap `/mcp`, `/mcp/member`, `/.well-known/mcp.json` and `/icon.svg` with CORS (`Access-Control-Allow-Origin: *`, `Access-Control-Allow-Methods: GET, POST, DELETE, OPTIONS`, `Access-Control-Allow-Headers: Authorization, Content-Type, Accept, MCP-Protocol-Version, Mcp-Session-Id, Last-Event-ID, Mcp-Method, Mcp-Name`, `Access-Control-Expose-Headers: WWW-Authenticate, Mcp-Session-Id`, `204` on `OPTIONS`).
