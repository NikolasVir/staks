package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"
)

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	wikis, err := s.listWikiPages(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load wiki pages for export")
		return
	}
	tickets, err := s.listTickets(ctx, "", false, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load tickets for export")
		return
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	for _, p := range wikis {
		segs := make([]string, 0, len(p.CategoryPath)+2)
		segs = append(segs, "wiki")
		for _, c := range p.CategoryPath {
			segs = append(segs, slugify(c))
		}
		segs = append(segs, p.ID+".md")

		f, err := zw.Create(path.Join(segs...))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to build archive")
			return
		}
		var body strings.Builder
		fmt.Fprintf(&body, "---\nid: %s\ntitle: %q\ncategory: %q\nupdatedAt: %s\nupdatedBy: %s\n---\n\n# %s\n\n%s\n",
			p.ID, p.Title, strings.Join(p.CategoryPath, " / "), p.UpdatedAt, p.UpdatedBy, p.Title, p.Content)
		_, _ = f.Write([]byte(body.String()))
	}

	for _, t := range tickets {
		name := path.Join("tickets", t.Status, fmt.Sprintf("%s-%s.md", t.ID, slugify(t.Title)))
		f, err := zw.Create(name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to build archive")
			return
		}
		var body strings.Builder
		fmt.Fprintf(&body, "---\nid: %s\ntitle: %q\nstatus: %s\nneedsHuman: %t\nauthor: %s\nupdatedAt: %s\n---\n\n# %s — %s\n\n%s\n",
			t.ID, t.Title, t.Status, t.NeedsHuman, t.Author, t.UpdatedAt, t.ID, t.Title, t.Description)
		if len(t.Comments) > 0 {
			body.WriteString("\n## Activity\n")
			for _, c := range t.Comments {
				fmt.Fprintf(&body, "\n### %s (%s)\n\n%s\n", c.Author, c.CreatedAt, c.Body)
			}
		}
		_, _ = f.Write([]byte(body.String()))
	}

	if s.attachments != nil {
		attRows, err := s.db.QueryContext(ctx, `SELECT id, filename, storage_key FROM attachments ORDER BY id ASC`)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load attachments for export")
			return
		}
		defer attRows.Close()
		for attRows.Next() {
			var id, filename, key string
			if err := attRows.Scan(&id, &filename, &key); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to scan attachments for export")
				return
			}
			rc, err := s.attachments.Open(ctx, key)
			if err != nil {
				s.logger.Warn("skipping missing attachment in export", "id", id, "key", key, "err", err)
				continue
			}
			f, err := zw.Create(path.Join("attachments", fmt.Sprintf("%s-%s", id, filename)))
			if err != nil {
				_ = rc.Close()
				writeError(w, http.StatusInternalServerError, "failed to build archive")
				return
			}
			_, copyErr := io.Copy(f, rc)
			_ = rc.Close()
			if copyErr != nil {
				writeError(w, http.StatusInternalServerError, "failed to write attachment to archive")
				return
			}
		}
		if err := attRows.Err(); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to iterate attachments for export")
			return
		}
	}

	if err := zw.Close(); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to finalize archive")
		return
	}

	filename := fmt.Sprintf("staks-export-%s.zip", time.Now().UTC().Format("2006-01-02"))
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}
