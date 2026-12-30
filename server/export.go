package main

import (
	"archive/zip"
	"bytes"
	"fmt"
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
