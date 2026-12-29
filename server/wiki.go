package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

var (
	errNotFound   = errors.New("not found")
	errBadRequest = errors.New("bad request")
)

func (s *Server) listWikiPages(ctx context.Context) ([]WikiPage, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, category_path, title, content, updated_at, updated_by
		 FROM wiki_pages
		 ORDER BY category_path ASC, title ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	pages := make([]WikiPage, 0)
	for rows.Next() {
		p, err := scanWikiPage(rows)
		if err != nil {
			return nil, err
		}
		pages = append(pages, p)
	}
	return pages, rows.Err()
}

func (s *Server) listWikiSummaries(ctx context.Context) ([]WikiSummary, error) {
	pages, err := s.listWikiPages(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]WikiSummary, len(pages))
	for i, p := range pages {
		out[i] = WikiSummary{
			ID:           p.ID,
			CategoryPath: p.CategoryPath,
			Title:        p.Title,
			UpdatedAt:    p.UpdatedAt,
			UpdatedBy:    p.UpdatedBy,
		}
	}
	return out, nil
}

func (s *Server) getWikiPage(ctx context.Context, slug string) (WikiPage, error) {
	row := s.db.QueryRowContext(
		ctx,
		`SELECT id, category_path, title, content, updated_at, updated_by
		 FROM wiki_pages WHERE id = ?`,
		slug,
	)
	page, err := scanWikiPage(row)
	if errors.Is(err, sql.ErrNoRows) {
		return WikiPage{}, errNotFound
	}
	return page, err
}

func (s *Server) createWikiPage(ctx context.Context, req upsertWikiReq, actor string) (WikiPage, error) {
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return WikiPage{}, fmt.Errorf("%w: title is required", errBadRequest)
	}
	catPath := normalizeCategoryPath(req.CategoryPath)
	catJSON, err := json.Marshal(catPath)
	if err != nil {
		return WikiPage{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WikiPage{}, err
	}
	defer tx.Rollback()

	baseSlug := slugify(title)
	if strings.TrimSpace(req.ID) != "" {
		baseSlug = slugify(req.ID)
	}
	slug, err := uniqueWikiSlugTx(ctx, tx, baseSlug)
	if err != nil {
		return WikiPage{}, err
	}

	page := WikiPage{
		ID:           slug,
		CategoryPath: catPath,
		Title:        title,
		Content:      req.Content,
		UpdatedAt:    nowISO(),
		UpdatedBy:    actor,
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO wiki_pages (id, category_path, title, content, updated_at, updated_by)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		page.ID,
		string(catJSON),
		page.Title,
		page.Content,
		page.UpdatedAt,
		page.UpdatedBy,
	)
	if err != nil {
		return WikiPage{}, err
	}
	if err := indexWikiTx(ctx, tx, page); err != nil {
		return WikiPage{}, err
	}
	if err := tx.Commit(); err != nil {
		return WikiPage{}, err
	}
	return page, nil
}

func (s *Server) updateWikiPage(ctx context.Context, slug string, req upsertWikiReq, actor string) (WikiPage, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WikiPage{}, err
	}
	defer tx.Rollback()

	existing, err := scanWikiPage(tx.QueryRowContext(
		ctx,
		`SELECT id, category_path, title, content, updated_at, updated_by
		 FROM wiki_pages WHERE id = ?`,
		slug,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return WikiPage{}, errNotFound
	}
	if err != nil {
		return WikiPage{}, err
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = existing.Title
	}
	catPath := existing.CategoryPath
	if len(req.CategoryPath) > 0 {
		catPath = normalizeCategoryPath(req.CategoryPath)
	}
	catJSON, err := json.Marshal(catPath)
	if err != nil {
		return WikiPage{}, err
	}

	updated := WikiPage{
		ID:           slug,
		CategoryPath: catPath,
		Title:        title,
		Content:      req.Content,
		UpdatedAt:    nowISO(),
		UpdatedBy:    actor,
	}

	_, err = tx.ExecContext(
		ctx,
		`UPDATE wiki_pages
		 SET category_path = ?, title = ?, content = ?, updated_at = ?, updated_by = ?
		 WHERE id = ?`,
		string(catJSON),
		updated.Title,
		updated.Content,
		updated.UpdatedAt,
		updated.UpdatedBy,
		slug,
	)
	if err != nil {
		return WikiPage{}, err
	}
	if err := indexWikiTx(ctx, tx, updated); err != nil {
		return WikiPage{}, err
	}
	if err := tx.Commit(); err != nil {
		return WikiPage{}, err
	}
	return updated, nil
}

func (s *Server) deleteWikiPage(ctx context.Context, slug string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `DELETE FROM wiki_pages WHERE id = ?`, slug)
	if err != nil {
		return err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return errNotFound
	}
	if err := deleteWikiIndexTx(ctx, tx, slug); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) handleListWiki(w http.ResponseWriter, r *http.Request) {
	if isTruthy(r.URL.Query().Get("summary")) {
		summaries, err := s.listWikiSummaries(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load wiki summaries")
			return
		}
		writeJSON(w, http.StatusOK, summaries)
		return
	}
	pages, err := s.listWikiPages(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load wiki pages")
		return
	}
	writeJSON(w, http.StatusOK, pages)
}

func (s *Server) handleGetWiki(w http.ResponseWriter, r *http.Request) {
	page, err := s.getWikiPage(r.Context(), r.PathValue("slug"))
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "wiki page not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load wiki page")
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) handleCreateWiki(w http.ResponseWriter, r *http.Request) {
	var req upsertWikiReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, err := s.createWikiPage(r.Context(), req, s.actorFromRequest(r))
	if errors.Is(err, errBadRequest) {
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadRequest.Error()+": "))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create wiki page")
		return
	}
	writeJSON(w, http.StatusCreated, page)
}

func (s *Server) handleUpdateWiki(w http.ResponseWriter, r *http.Request) {
	var req upsertWikiReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, err := s.updateWikiPage(r.Context(), r.PathValue("slug"), req, s.actorFromRequest(r))
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "wiki page not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update wiki page")
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) handleDeleteWiki(w http.ResponseWriter, r *http.Request) {
	err := s.deleteWikiPage(r.Context(), r.PathValue("slug"))
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "wiki page not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete wiki page")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func isTruthy(v string) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	return v == "1" || v == "true" || v == "yes"
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanWikiPage(sc rowScanner) (WikiPage, error) {
	var p WikiPage
	var catRaw string
	if err := sc.Scan(&p.ID, &catRaw, &p.Title, &p.Content, &p.UpdatedAt, &p.UpdatedBy); err != nil {
		return WikiPage{}, err
	}
	if err := json.Unmarshal([]byte(catRaw), &p.CategoryPath); err != nil || len(p.CategoryPath) == 0 {
		p.CategoryPath = []string{"General"}
	}
	return p, nil
}

func uniqueWikiSlugTx(ctx context.Context, tx *sql.Tx, base string) (string, error) {
	candidate := base
	for i := 2; ; i++ {
		var exists int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM wiki_pages WHERE id = ?`, candidate).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
		candidate = fmt.Sprintf("%s-%d", base, i)
	}
}
