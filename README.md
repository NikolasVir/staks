# STAKS

[![CI](https://github.com/NikolasVir/staks/actions/workflows/ci.yml/badge.svg)](https://github.com/NikolasVir/staks/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

STAKS (**Simple Ticketing and Knowledge System**) is a self-hosted Kanban board
and Markdown wiki designed for both humans and AI agents. Built with **Go**,
**Angular 21**, and **SQLite**.

---

## Highlights

- **Simple Four-Column Kanban Board:** Track work across **Backlog**,
  **In Progress**, **Blocked**, and **Done** with drag-and-drop ordering,
  inline editing, Markdown descriptions, and activity comments.
- **Permalinks & Automatic Ticket History:** Every ticket has a permanent URL
  (`/tickets/STK-1`) you can share directly with people or AI agents. Completed
  tickets stay on the board for 7 days before moving to **History** — nothing is
  ever deleted automatically.
- **Hierarchical Markdown Wiki:**
  - Organize runbooks and notes into nested categories and subcategories.
  - Full-page Write/Preview editor with a live **On this page** outline and
    one-click code copy buttons.
  - Interlink tickets and pages with `[[wiki-slug]]` references and automatic
    backlinks.
- **Fast Full-Text Search:** Instant `Ctrl+K` command palette powered by SQLite
  FTS5 across wiki pages, tickets, and activity comments.
- **AI-First Access (MCP + REST):** Built-in stateless Streamable HTTP **MCP**
  endpoint (`/mcp`) and matching REST API behind scoped per-agent Bearer keys,
  so every agent's edits and comments are attributed automatically.
- **Owner Auth & Portable Backups:** Single-owner password login with first-run
  setup, API key management in **Settings**, and one-click Markdown `.zip`
  export.
- **Tiny Single-Container Footprint:** One ~28 MB Alpine image serving both the
  Go backend and compiled Angular UI from a single binary and SQLite file.

---

## Quickstart with Docker

The easiest way to run STAKS is with Docker Compose or Podman Compose.

### 1. `compose.yml`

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
      # Optional: bootstrap the initial owner password on first start
      # STAKS_PASSWORD: change-me-please

volumes:
  staks_data:
```

### 2. Start the Container

```bash
docker compose up -d
```

Open `http://localhost:8083` in your browser to complete the one-time owner
password setup.

---

## Connecting AI Agents (MCP)

Create a named API key for each agent in **Settings**, then point your MCP
client at `/mcp` with a Bearer token:

```json
{
  "mcpServers": {
    "staks": {
      "url": "http://localhost:8083/mcp",
      "headers": {
        "Authorization": "Bearer staks_your_token_here"
      }
    }
  }
}
```

---

## Local Development

### Prerequisites

- [Go 1.24+](https://go.dev/dl/)
- [Node.js 22](https://nodejs.org/) with [pnpm 12+](https://pnpm.io/)

### Run Locally

**1. Start the Go Server**

```bash
cd server
go run . -addr 127.0.0.1:8083 -db ../data/staks.db
```

**2. Start the Angular Client**

```bash
cd web
pnpm install
pnpm start
```

The client starts at `http://localhost:4200` with `/api` and `/mcp` proxied to
`:8083`.

---

## Testing

```bash
# Run backend tests (Go)
cd server
go test -v ./...

# Build frontend production bundle (Angular)
cd web
pnpm exec ng build
```

---

## Architecture & Tech Stack

- **Backend:** Go standard library (`net/http`, `crypto/pbkdf2`, `archive/zip`)
  and pure-Go SQLite (`modernc.org/sqlite`) with WAL mode and FTS5 search.
- **Frontend:** Angular 21 (standalone components, signals), Angular Material 3
  (dark-only charcoal & sage theme), Angular CDK drag-and-drop, and `marked`.
- **CI/CD:** GitHub Actions workflows for testing, Commitlint, container builds
  (GHCR), and automated releases (Release Please).

---

## License

This project is licensed under the [MIT License](LICENSE).
