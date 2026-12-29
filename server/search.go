package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

func (s *Server) searchAll(ctx context.Context, rawQuery string) ([]SearchHit, error) {
	q := strings.TrimSpace(rawQuery)
	hits := make([]SearchHit, 0)
	if q == "" {
		return hits, nil
	}
	ftsQuery := buildFTSQuery(q)
	if ftsQuery == "" {
		return hits, nil
	}

	wRows, err := s.db.QueryContext(
		ctx,
		`SELECT id, title, category
		 FROM wiki_fts
		 WHERE wiki_fts MATCH ?
		 ORDER BY bm25(wiki_fts)
		 LIMIT 25`,
		ftsQuery,
	)
	if err != nil {
		return nil, err
	}
	defer wRows.Close()

	for wRows.Next() {
		var id, title, cat string
		if err := wRows.Scan(&id, &title, &cat); err != nil {
			return nil, err
		}
		hits = append(hits, SearchHit{
			Kind:  "wiki",
			ID:    id,
			Title: title,
			Meta:  cat,
		})
	}
	if err := wRows.Err(); err != nil {
		return nil, err
	}

	tRows, err := s.db.QueryContext(
		ctx,
		`SELECT t.id, t.title, t.status
		 FROM tickets_fts f
		 JOIN tickets t ON t.id = f.id
		 WHERE tickets_fts MATCH ?
		 ORDER BY bm25(tickets_fts)
		 LIMIT 25`,
		ftsQuery,
	)
	if err != nil {
		return nil, err
	}
	defer tRows.Close()

	for tRows.Next() {
		var id, title, status string
		if err := tRows.Scan(&id, &title, &status); err != nil {
			return nil, err
		}
		hits = append(hits, SearchHit{
			Kind:  "ticket",
			ID:    id,
			Title: fmt.Sprintf("%s — %s", id, title),
			Meta:  status,
		})
	}
	return hits, tRows.Err()
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	hits, err := s.searchAll(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "search failed")
		return
	}
	writeJSON(w, http.StatusOK, hits)
}

// buildFTSQuery safely turns arbitrary user input into an FTS5 prefix query
// so special characters (-, :, *, quotes) never cause SQLite syntax errors.
func buildFTSQuery(raw string) string {
	fields := strings.Fields(raw)
	terms := make([]string, 0, len(fields))
	for _, f := range fields {
		cleaned := strings.ReplaceAll(f, `"`, "")
		if cleaned == "" {
			continue
		}
		terms = append(terms, `"`+cleaned+`"*`)
	}
	return strings.Join(terms, " ")
}
