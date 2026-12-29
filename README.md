# STAKS — Simple Ticketing and Knowledge System

Self-hosted, single-container Kanban board and Markdown wiki built for both humans and AI agents.

## Architecture

* **Frontend (`web/`):** Angular 21 + Angular Material 3 (dark-only neutral charcoal + sage theme, `marked` Markdown rendering, CDK drag-and-drop, automatic `[[slug]]` wiki links and backlinks).
* **Backend (`server/`):** Go standard library (`net/http`, `crypto/pbkdf2`, `archive/zip`) + SQLite (`modernc.org/sqlite`, WAL mode + FTS5 full-text search). Serves `/api/*`, stateless Streamable HTTP `/mcp`, and the compiled Angular SPA from a single binary on port `8083`.
* **Storage:** Single SQLite database file (`/data/staks.db`).

## Authentication & Agent Access

* **Browser UI:** Single-owner password login (first-run setup screen or `STAKS_PASSWORD` env var) with `HttpOnly` `SameSite=Lax` session cookies.
* **AI Agents & Scripts:** Create scoped per-agent Bearer tokens (e.g., `claude`, `codex`, `ci-bot`) in **Settings**. Every REST and MCP write automatically records the token's actor name.
* **MCP Endpoint:** Stateless Streamable HTTP JSON-RPC 2.0 at `POST /mcp` (same Bearer token) exposing 9 compact tools (`list_board`, `get_ticket`, `create_ticket`, `update_ticket`, `add_comment`, `list_wiki`, `get_wiki`, `upsert_wiki`, `search`).

## REST API

| Method & Path | Purpose |
| :--- | :--- |
| `GET /api/health` | Public health check |
| `GET /api/auth/status` | Auth & first-run setup state |
| `POST /api/auth/setup` | One-time owner password setup |
| `POST /api/auth/login` / `logout` | Session login & logout |
| `GET / POST / DELETE /api/keys` | Manage per-agent Bearer API keys (owner only) |
| `GET /api/tickets[?status=...&summary=1]` | List tickets (compact summary mode for agents) |
| `POST /api/tickets` | Create a ticket (`title`, `status`, `description`) |
| `GET / PATCH / DELETE /api/tickets/{id}` | Fetch, update, reorder, or delete a ticket |
| `POST /api/tickets/{id}/comments` | Append a comment (`body`) |
| `GET /api/wiki[?summary=1]` | List wiki pages (compact summary mode for agents) |
| `POST /api/wiki` | Create a wiki page (`categoryPath`, `title`, `content`) |
| `GET / PUT / DELETE /api/wiki/{slug}` | Fetch, update, or delete a wiki page |
| `GET /api/search?q=...` | SQLite FTS5 full-text search across tickets & wiki |
| `GET /api/export` | Download `.zip` Markdown export of all wiki pages & tickets |
| `POST /mcp` | Stateless Streamable HTTP MCP endpoint |

## Local Development

```bash
# Terminal 1 — Go API + SQLite
cd server
go run . -addr 127.0.0.1:8083 -db ../local-dev/staks.db

# Terminal 2 — Angular dev server (proxies /api & /mcp -> 127.0.0.1:8083)
cd web
pnpm install
pnpm start
```

## Container Deployment

```bash
podman build -t staks:local -f Containerfile .
podman compose up -d
```
