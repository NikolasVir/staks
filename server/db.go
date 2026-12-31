package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	username   TEXT NOT NULL,
	expires_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS api_keys (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	name         TEXT NOT NULL,
	key_prefix   TEXT NOT NULL,
	key_hash     TEXT NOT NULL UNIQUE,
	created_at   TEXT NOT NULL,
	last_used_at TEXT
);

CREATE TABLE IF NOT EXISTS wiki_pages (
	id            TEXT PRIMARY KEY,
	category_path TEXT NOT NULL,
	title         TEXT NOT NULL,
	content       TEXT NOT NULL,
	updated_at    TEXT NOT NULL,
	updated_by    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS tickets (
	id           TEXT PRIMARY KEY,
	title        TEXT NOT NULL,
	status       TEXT NOT NULL CHECK (status IN ('backlog', 'in_progress', 'blocked', 'done')),
	position     INTEGER NOT NULL DEFAULT 0,
	description  TEXT NOT NULL DEFAULT '',
	needs_human  INTEGER NOT NULL DEFAULT 0,
	author       TEXT NOT NULL,
	updated_at   TEXT NOT NULL,
	completed_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_tickets_status_pos ON tickets(status, position);

CREATE TABLE IF NOT EXISTS ticket_comments (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	ticket_id  TEXT NOT NULL REFERENCES tickets(id) ON DELETE CASCADE,
	author     TEXT NOT NULL,
	body       TEXT NOT NULL,
	created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_ticket_comments_ticket ON ticket_comments(ticket_id, id);

CREATE TABLE IF NOT EXISTS attachments (
	id          TEXT PRIMARY KEY,
	filename    TEXT NOT NULL,
	storage_key TEXT NOT NULL UNIQUE,
	mime_type   TEXT NOT NULL,
	size_bytes  INTEGER NOT NULL,
	sha256      TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	uploaded_by TEXT NOT NULL,
	created_at  TEXT NOT NULL,
	updated_at  TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_attachments_updated ON attachments(updated_at DESC);

CREATE VIRTUAL TABLE IF NOT EXISTS wiki_fts USING fts5(
	id UNINDEXED,
	title,
	category,
	content
);

CREATE VIRTUAL TABLE IF NOT EXISTS tickets_fts USING fts5(
	id,
	title,
	description,
	comments
);
`

func openDB(dbPath string) (*sql.DB, error) {
	if dbPath != ":memory:" && !strings.HasPrefix(dbPath, "file:") {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, fmt.Errorf("create db directory: %w", err)
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Single connection serializes SQLite writers cleanly without SQLITE_BUSY races.
	db.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA foreign_keys = ON;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA synchronous = NORMAL;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("apply pragma %q: %w", p, err)
		}
	}

	if _, err := db.Exec(schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}
	if err := migrateDB(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate schema: %w", err)
	}
	return db, nil
}

func migrateDB(db *sql.DB) error {
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('tickets') WHERE name = 'completed_at'`).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		if _, err := db.Exec(`ALTER TABLE tickets ADD COLUMN completed_at TEXT`); err != nil {
			return err
		}
	}
	if _, err := db.Exec(`UPDATE tickets SET completed_at = updated_at WHERE status = 'done' AND completed_at IS NULL`); err != nil {
		return err
	}

	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('tickets') WHERE name = 'needs_human'`).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		if _, err := db.Exec(`ALTER TABLE tickets ADD COLUMN needs_human INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	return nil
}

func indexWikiTx(ctx context.Context, tx *sql.Tx, page WikiPage) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM wiki_fts WHERE id = ?`, page.ID); err != nil {
		return err
	}
	_, err := tx.ExecContext(
		ctx,
		`INSERT INTO wiki_fts (id, title, category, content) VALUES (?, ?, ?, ?)`,
		page.ID,
		page.Title,
		strings.Join(page.CategoryPath, " / "),
		page.Content,
	)
	return err
}

func deleteWikiIndexTx(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM wiki_fts WHERE id = ?`, id)
	return err
}

func indexTicketTx(ctx context.Context, tx *sql.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM tickets_fts WHERE id = ?`, id); err != nil {
		return err
	}
	var title, description string
	err := tx.QueryRowContext(
		ctx,
		`SELECT title, description FROM tickets WHERE id = ?`,
		id,
	).Scan(&title, &description)
	if err != nil {
		return err
	}

	rows, err := tx.QueryContext(ctx, `SELECT body FROM ticket_comments WHERE ticket_id = ? ORDER BY id ASC`, id)
	if err != nil {
		return err
	}
	defer rows.Close()

	var comments []string
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return err
		}
		comments = append(comments, body)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO tickets_fts (id, title, description, comments) VALUES (?, ?, ?, ?)`,
		id,
		title,
		description,
		strings.Join(comments, "\n"),
	)
	return err
}

func deleteTicketIndexTx(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM tickets_fts WHERE id = ?`, id)
	return err
}
