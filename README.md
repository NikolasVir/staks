# <img src="web/public/favicon.svg" alt="" width="30" height="30" align="absmiddle" /> STAKS

[![CI](https://github.com/NikolasVir/staks/actions/workflows/ci.yml/badge.svg)](https://github.com/NikolasVir/staks/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

**Simple Ticketing and Knowledge System** — a self-hosted Kanban board and Markdown wiki built for both humans and AI agents (**Go**, **Angular 21**, **SQLite**).

![STAKS Kanban Board](docs/screenshots/board.png)

## Highlights

- **Kanban Board & Full-Page Tickets:** Four columns (**Backlog**, **In Progress**, **Blocked**, **Done**) with drag-and-drop, a **Needs human** flag (`All` / `AI-ready` / `Needs human` filter) to separate hardware or manual tasks from AI-executable work, full-page ticket views with comments and shareable `/tickets/STK-N` permalinks, and a 7-day **Done** retention before moving to **History** (nothing is auto-deleted).
- **Markdown Wiki:** Nested categories, full-page Write/Preview editor, live outline, bidirectional `[[wiki-slug]]` and `[[STK-N]]` interlinking with automatic backlinks, and instant `Ctrl+K` FTS5 search.
- **File Attachments:** Built-in local file storage (`/data/uploads`, configurable via `STAKS_UPLOADS_DIR` and `STAKS_MAX_UPLOAD_MB`) for images, CSVs, PDFs, logs, and configs — paste or drop into any editor, manage with full CRUD in the **Files** view, REST API, or MCP, and automatically included in `.zip` exports.
- **AI-First (MCP + REST):** Built-in Streamable HTTP `/mcp` endpoint (15 compact tools) and REST API with per-agent Bearer keys so every agent's writes are attributed automatically.
- **Self-Contained:** Owner password auth, one-click Markdown `.zip` export, and a single ~28 MB container backed by one SQLite file.

<details>
<summary>More screenshots (Ticket view &amp; Markdown Wiki)</summary>

![STAKS Full-Page Ticket View](docs/screenshots/ticket.png)

![STAKS Markdown Wiki](docs/screenshots/wiki.png)

</details>

## Quickstart (Docker / Podman)

```yaml
services:
  staks:
    image: ghcr.io/nikolasvir/staks:latest
    container_name: staks
    restart: unless-stopped
    ports:
      - "8083:8083"
    volumes:
      - staks_data:/data
    environment:
      STAKS_DEFAULT_USER: admin
      # STAKS_PASSWORD: change-me-please # optional first-run bootstrap

volumes:
  staks_data:
```

```bash
docker compose up -d
```

Open `http://localhost:8083` to set the owner password.

## Connecting AI Agents (MCP)

Mint a named API key in **Settings**, then configure your MCP client:

```json
{
  "mcpServers": {
    "staks": {
      "url": "http://localhost:8083/mcp",
      "headers": { "Authorization": "Bearer staks_your_token_here" }
    }
  }
}
```

**Available MCP tools:** `list_board`, `get_ticket`, `create_ticket`, `update_ticket`, `add_comment`, `list_wiki`, `get_wiki`, `upsert_wiki`, `search`, `list_attachments`, `get_attachment`, `upload_attachment`, `create_upload_url`, `update_attachment`, `delete_attachment`.

## Development

Requires **Go 1.24+** and **Node.js 22** (`pnpm 12+`).

```bash
# Backend (:8083)
cd server && go run . -addr 127.0.0.1:8083 -db ../data/staks.db

# Frontend (:4200, proxies /api and /mcp -> :8083)
cd web && pnpm install && pnpm start

# Checks
cd server && go test ./...
cd web && pnpm exec ng build
```

## License

[MIT](LICENSE)
