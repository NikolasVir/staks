package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultMaxUploadMB  = 25
	mcpMaxTextBytes     = 1 << 20   // 1 MiB raw text for MCP get_attachment
	mcpMaxBinaryBytes   = 512 << 10 // 512 KiB raw binary (base64) for MCP get_attachment
)

// AttachmentStore abstracts raw file persistence so STAKS ships with local disk
// storage by default while keeping the door open for pluggable backends (e.g. S3).
type AttachmentStore interface {
	Put(ctx context.Context, key string, data []byte) error
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

type localAttachmentStore struct {
	root string
}

func newLocalAttachmentStore(root string) (*localAttachmentStore, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve uploads dir: %w", err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("create uploads dir: %w", err)
	}
	return &localAttachmentStore{root: abs}, nil
}

func (l *localAttachmentStore) resolvePath(key string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(key))
	if clean == "." || clean == ".." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: invalid storage key", errBadRequest)
	}
	full := filepath.Join(l.root, clean)
	rel, err := filepath.Rel(l.root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: invalid storage key", errBadRequest)
	}
	return full, nil
}

func (l *localAttachmentStore) Put(_ context.Context, key string, data []byte) error {
	full, err := l.resolvePath(key)
	if err != nil {
		return err
	}
	dir := filepath.Dir(full)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpName, full); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (l *localAttachmentStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	full, err := l.resolvePath(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(full)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errNotFound
	}
	return f, err
}

func (l *localAttachmentStore) Delete(_ context.Context, key string) error {
	full, err := l.resolvePath(key)
	if err != nil {
		return err
	}
	err = os.Remove(full)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *Server) uploadLimitBytes() int64 {
	if s.maxUploadBytes > 0 {
		return s.maxUploadBytes
	}
	return defaultMaxUploadMB << 20
}

func (s *Server) listAttachments(ctx context.Context, query string) ([]Attachment, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, filename, mime_type, size_bytes, sha256, description, uploaded_by, created_at, updated_at
		 FROM attachments
		 ORDER BY updated_at DESC, id DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]Attachment, 0)
	for rows.Next() {
		var a Attachment
		if err := rows.Scan(
			&a.ID, &a.Filename, &a.MimeType, &a.SizeBytes, &a.SHA256,
			&a.Description, &a.UploadedBy, &a.CreatedAt, &a.UpdatedAt,
		); err != nil {
			return nil, err
		}
		decorateAttachment(&a)
		if q != "" {
			hay := strings.ToLower(a.ID + " " + a.Filename + " " + a.Description + " " + a.MimeType + " " + a.UploadedBy)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Server) getAttachmentWithKey(ctx context.Context, id string) (Attachment, string, error) {
	var a Attachment
	var key string
	err := s.db.QueryRowContext(
		ctx,
		`SELECT id, filename, storage_key, mime_type, size_bytes, sha256, description, uploaded_by, created_at, updated_at
		 FROM attachments
		 WHERE id = ?`,
		id,
	).Scan(
		&a.ID, &a.Filename, &key, &a.MimeType, &a.SizeBytes, &a.SHA256,
		&a.Description, &a.UploadedBy, &a.CreatedAt, &a.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Attachment{}, "", errNotFound
	}
	if err != nil {
		return Attachment{}, "", err
	}
	decorateAttachment(&a)
	return a, key, nil
}

func (s *Server) getAttachment(ctx context.Context, id string) (Attachment, error) {
	a, _, err := s.getAttachmentWithKey(ctx, id)
	return a, err
}

func (s *Server) createAttachment(ctx context.Context, rawFilename, rawMime, description string, data []byte, actor string) (Attachment, error) {
	if s.attachments == nil {
		return Attachment{}, errors.New("attachment storage is not configured")
	}
	limit := s.uploadLimitBytes()
	if int64(len(data)) > limit {
		return Attachment{}, fmt.Errorf("%w: file exceeds max upload size (%d MB)", errBadRequest, limit>>20)
	}
	filename := sanitizeDisplayFilename(rawFilename)
	if filename == "" {
		return Attachment{}, fmt.Errorf("%w: filename is required", errBadRequest)
	}
	mimeType := detectAttachmentMIME(filename, rawMime, data)
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Attachment{}, err
	}
	defer tx.Rollback()

	id, err := nextAttachmentIDTx(ctx, tx)
	if err != nil {
		return Attachment{}, err
	}

	now := nowISO()
	key := buildStorageKey(id, filename, time.Now().UTC())
	if err := s.attachments.Put(ctx, key, data); err != nil {
		return Attachment{}, fmt.Errorf("store attachment file: %w", err)
	}

	a := Attachment{
		ID:          id,
		Filename:    filename,
		MimeType:    mimeType,
		SizeBytes:   int64(len(data)),
		SHA256:      hash,
		Description: strings.TrimSpace(description),
		UploadedBy:  actor,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO attachments (id, filename, storage_key, mime_type, size_bytes, sha256, description, uploaded_by, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.Filename, key, a.MimeType, a.SizeBytes, a.SHA256, a.Description, a.UploadedBy, a.CreatedAt, a.UpdatedAt,
	)
	if err != nil {
		_ = s.attachments.Delete(ctx, key)
		return Attachment{}, err
	}
	if err := tx.Commit(); err != nil {
		_ = s.attachments.Delete(ctx, key)
		return Attachment{}, err
	}

	decorateAttachment(&a)
	return a, nil
}

func (s *Server) updateAttachmentMeta(ctx context.Context, id string, req patchAttachmentReq, actor string) (Attachment, error) {
	a, _, err := s.getAttachmentWithKey(ctx, id)
	if err != nil {
		return Attachment{}, err
	}
	if req.Filename != nil {
		cleaned := sanitizeDisplayFilename(*req.Filename)
		if cleaned == "" {
			return Attachment{}, fmt.Errorf("%w: filename cannot be empty", errBadRequest)
		}
		a.Filename = cleaned
		// Refresh MIME type from new extension if current type was generic.
		if a.MimeType == "application/octet-stream" {
			if byExt := mimeByExtension(cleaned); byExt != "" {
				a.MimeType = byExt
			}
		}
	}
	if req.Description != nil {
		a.Description = strings.TrimSpace(*req.Description)
	}
	a.UploadedBy = actor
	a.UpdatedAt = nowISO()

	_, err = s.db.ExecContext(
		ctx,
		`UPDATE attachments
		 SET filename = ?, mime_type = ?, description = ?, uploaded_by = ?, updated_at = ?
		 WHERE id = ?`,
		a.Filename, a.MimeType, a.Description, a.UploadedBy, a.UpdatedAt, a.ID,
	)
	if err != nil {
		return Attachment{}, err
	}
	decorateAttachment(&a)
	return a, nil
}

func (s *Server) replaceAttachmentFile(ctx context.Context, id, rawFilename, rawMime string, description *string, data []byte, actor string) (Attachment, error) {
	if s.attachments == nil {
		return Attachment{}, errors.New("attachment storage is not configured")
	}
	limit := s.uploadLimitBytes()
	if int64(len(data)) > limit {
		return Attachment{}, fmt.Errorf("%w: file exceeds max upload size (%d MB)", errBadRequest, limit>>20)
	}

	a, key, err := s.getAttachmentWithKey(ctx, id)
	if err != nil {
		return Attachment{}, err
	}

	if strings.TrimSpace(rawFilename) != "" {
		if cleaned := sanitizeDisplayFilename(rawFilename); cleaned != "" {
			a.Filename = cleaned
		}
	}
	if description != nil {
		a.Description = strings.TrimSpace(*description)
	}

	mimeType := detectAttachmentMIME(a.Filename, rawMime, data)
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])

	if err := s.attachments.Put(ctx, key, data); err != nil {
		return Attachment{}, fmt.Errorf("replace attachment file: %w", err)
	}

	a.MimeType = mimeType
	a.SizeBytes = int64(len(data))
	a.SHA256 = hash
	a.UploadedBy = actor
	a.UpdatedAt = nowISO()

	_, err = s.db.ExecContext(
		ctx,
		`UPDATE attachments
		 SET filename = ?, mime_type = ?, size_bytes = ?, sha256 = ?, description = ?, uploaded_by = ?, updated_at = ?
		 WHERE id = ?`,
		a.Filename, a.MimeType, a.SizeBytes, a.SHA256, a.Description, a.UploadedBy, a.UpdatedAt, a.ID,
	)
	if err != nil {
		return Attachment{}, err
	}
	decorateAttachment(&a)
	return a, nil
}

func (s *Server) deleteAttachment(ctx context.Context, id string) error {
	_, key, err := s.getAttachmentWithKey(ctx, id)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM attachments WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return errNotFound
	}
	if s.attachments != nil {
		if err := s.attachments.Delete(ctx, key); err != nil {
			s.logger.Warn("failed to delete attachment file from storage", "id", id, "key", key, "err", err)
		}
	}
	return nil
}

func (s *Server) readAttachmentBytes(ctx context.Context, id string) (Attachment, []byte, error) {
	if s.attachments == nil {
		return Attachment{}, nil, errors.New("attachment storage is not configured")
	}
	a, key, err := s.getAttachmentWithKey(ctx, id)
	if err != nil {
		return Attachment{}, nil, err
	}
	rc, err := s.attachments.Open(ctx, key)
	if err != nil {
		return Attachment{}, nil, err
	}
	defer rc.Close()

	data, err := io.ReadAll(io.LimitReader(rc, s.uploadLimitBytes()+1))
	if err != nil {
		return Attachment{}, nil, err
	}
	return a, data, nil
}

func (s *Server) handleListAttachments(w http.ResponseWriter, r *http.Request) {
	items, err := s.listAttachments(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load attachments")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleGetAttachment(w http.ResponseWriter, r *http.Request) {
	item, err := s.getAttachment(r.Context(), r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load attachment")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleGetAttachmentFile(w http.ResponseWriter, r *http.Request) {
	if s.attachments == nil {
		writeError(w, http.StatusServiceUnavailable, "attachment storage unavailable")
		return
	}
	a, key, err := s.getAttachmentWithKey(r.Context(), r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load attachment")
		return
	}

	etag := `"` + a.SHA256 + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	rc, err := s.attachments.Open(r.Context(), key)
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "attachment file missing from storage")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read attachment file")
		return
	}
	defer rc.Close()

	forceDownload := isTruthy(r.URL.Query().Get("download"))
	disposition := "attachment"
	if !forceDownload && isInlineSafeMIME(a.MimeType) {
		disposition = "inline"
	}
	w.Header().Set("Content-Type", a.MimeType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": a.Filename}))
	w.Header().Set("Content-Length", strconv.FormatInt(a.SizeBytes, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

func (s *Server) handleCreateAttachment(w http.ResponseWriter, r *http.Request) {
	filename, mimeType, description, data, err := s.parseUploadRequest(r)
	if errors.Is(err, errBadRequest) {
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadRequest.Error()+": "))
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	item, err := s.createAttachment(r.Context(), filename, mimeType, description, data, s.actorFromRequest(r))
	if errors.Is(err, errBadRequest) {
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadRequest.Error()+": "))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save attachment")
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) handlePatchAttachment(w http.ResponseWriter, r *http.Request) {
	var req patchAttachmentReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	item, err := s.updateAttachmentMeta(r.Context(), r.PathValue("id"), req, s.actorFromRequest(r))
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}
	if errors.Is(err, errBadRequest) {
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadRequest.Error()+": "))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update attachment")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleReplaceAttachmentFile(w http.ResponseWriter, r *http.Request) {
	filename, mimeType, description, hasDesc, data, err := s.parseReplaceRequest(r)
	if errors.Is(err, errBadRequest) {
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadRequest.Error()+": "))
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var descPtr *string
	if hasDesc {
		descPtr = &description
	}
	item, err := s.replaceAttachmentFile(r.Context(), r.PathValue("id"), filename, mimeType, descPtr, data, s.actorFromRequest(r))
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}
	if errors.Is(err, errBadRequest) {
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadRequest.Error()+": "))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to replace attachment file")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleDeleteAttachment(w http.ResponseWriter, r *http.Request) {
	err := s.deleteAttachment(r.Context(), r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete attachment")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) parseUploadRequest(r *http.Request) (filename, mimeType, description string, data []byte, err error) {
	filename, mimeType, description, _, data, err = s.parseReplaceRequest(r)
	return
}

func (s *Server) parseReplaceRequest(r *http.Request) (filename, mimeType, description string, hasDesc bool, data []byte, err error) {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	limit := s.uploadLimitBytes()

	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(nil, r.Body, limit+(2<<20))
		if err = r.ParseMultipartForm(8 << 20); err != nil {
			return "", "", "", false, nil, fmt.Errorf("%w: invalid multipart upload (%v)", errBadRequest, err)
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		f, hdr, ferr := r.FormFile("file")
		if ferr != nil {
			return "", "", "", false, nil, fmt.Errorf("%w: form field 'file' is required", errBadRequest)
		}
		defer f.Close()

		data, err = io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil {
			return "", "", "", false, nil, fmt.Errorf("%w: failed reading file", errBadRequest)
		}
		if int64(len(data)) > limit {
			return "", "", "", false, nil, fmt.Errorf("%w: file exceeds max upload size (%d MB)", errBadRequest, limit>>20)
		}
		filename = strings.TrimSpace(r.FormValue("filename"))
		if filename == "" && hdr != nil {
			filename = hdr.Filename
		}
		if hdr != nil {
			mimeType = hdr.Header.Get("Content-Type")
		}
		if vals, ok := r.MultipartForm.Value["description"]; ok {
			hasDesc = true
			if len(vals) > 0 {
				description = vals[0]
			}
		}
		return filename, mimeType, description, hasDesc, data, nil
	}

	var req uploadAttachmentJSONReq
	maxJSON := limit*4/3 + (1 << 20)
	if maxJSON < 4<<20 {
		maxJSON = 4 << 20
	}
	if err = decodeJSONLimit(r, &req, maxJSON); err != nil {
		return "", "", "", false, nil, err
	}
	data, err = decodeAttachmentContent(req.Content, req.Encoding)
	if err != nil {
		return "", "", "", false, nil, err
	}
	if req.Description != nil {
		hasDesc = true
		description = *req.Description
	}
	return req.Filename, req.MimeType, description, hasDesc, data, nil
}

func decodeAttachmentContent(content, encoding string) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "utf8", "utf-8", "text":
		return []byte(content), nil
	case "base64":
		b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(content))
		if err != nil {
			return nil, fmt.Errorf("%w: invalid base64 content", errBadRequest)
		}
		return b, nil
	default:
		return nil, fmt.Errorf("%w: unsupported encoding %q (use utf8 or base64)", errBadRequest, encoding)
	}
}

func nextAttachmentIDTx(ctx context.Context, tx *sql.Tx) (string, error) {
	var raw string
	var n int
	err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'attachment_seq'`).Scan(&raw)
	if err == nil {
		n, _ = strconv.Atoi(raw)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	n++
	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO meta (key, value) VALUES ('attachment_seq', ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		strconv.Itoa(n),
	)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("ATT-%d", n), nil
}

func sanitizeDisplayFilename(raw string) string {
	name := strings.TrimSpace(raw)
	// Strip any path components from Windows or POSIX paths.
	name = strings.ReplaceAll(name, "\\", "/")
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		name = name[idx+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "." || name == ".." {
		return ""
	}
	if len(name) > 200 {
		ext := filepath.Ext(name)
		base := strings.TrimSuffix(name, ext)
		if len(ext) > 20 {
			ext = ext[:20]
		}
		if len(base) > 200-len(ext) {
			base = base[:200-len(ext)]
		}
		name = base + ext
	}
	return name
}

func buildStorageKey(id, filename string, now time.Time) string {
	ext := strings.ToLower(filepath.Ext(filename))
	if len(ext) > 16 {
		ext = ""
	}
	cleanExt := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' {
			return r
		}
		return -1
	}, ext)
	base := slugify(strings.TrimSuffix(filename, filepath.Ext(filename)))
	if len(base) > 48 {
		base = base[:48]
	}
	return fmt.Sprintf("%04d/%02d/%s-%s%s", now.Year(), int(now.Month()), id, base, cleanExt)
}

func mimeByExtension(filename string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".csv":
		return "text/csv"
	case ".tsv":
		return "text/tab-separated-values"
	case ".md", ".markdown":
		return "text/markdown"
	case ".txt", ".log", ".ini", ".conf", ".cfg", ".env", ".sh", ".bash", ".zsh", ".fish", ".sql", ".go", ".py", ".ts", ".js", ".mjs", ".cjs", ".css", ".scss", ".dockerfile":
		return "text/plain"
	case ".json":
		return "application/json"
	case ".yaml", ".yml":
		return "application/yaml"
	case ".toml":
		return "application/toml"
	case ".xml":
		return "application/xml"
	case ".html", ".htm":
		return "text/html"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".avif":
		return "image/avif"
	case ".pdf":
		return "application/pdf"
	case ".zip":
		return "application/zip"
	}
	if detected := mime.TypeByExtension(ext); detected != "" {
		if base, _, err := mime.ParseMediaType(detected); err == nil {
			return base
		}
	}
	return ""
}

func detectAttachmentMIME(filename, explicit string, data []byte) string {
	if base, _, err := mime.ParseMediaType(strings.TrimSpace(explicit)); err == nil && base != "" && base != "application/octet-stream" {
		return strings.ToLower(base)
	}
	if byExt := mimeByExtension(filename); byExt != "" {
		return byExt
	}
	if len(data) > 0 {
		sniffed := http.DetectContentType(data)
		if base, _, err := mime.ParseMediaType(sniffed); err == nil && base != "" {
			return strings.ToLower(base)
		}
	}
	return "application/octet-stream"
}

func isDisplayableImageMIME(mimeType string) bool {
	switch strings.ToLower(mimeType) {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "image/avif":
		return true
	default:
		return false
	}
}

func isInlineSafeMIME(mimeType string) bool {
	if isDisplayableImageMIME(mimeType) {
		return true
	}
	switch strings.ToLower(mimeType) {
	case "application/pdf",
		"text/plain",
		"text/csv",
		"text/tab-separated-values",
		"text/markdown",
		"application/json",
		"application/yaml",
		"application/toml":
		return true
	default:
		return false
	}
}

func isTextAttachment(mimeType string, data []byte) bool {
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return false
	}
	mt := strings.ToLower(mimeType)
	if strings.HasPrefix(mt, "text/") {
		return true
	}
	switch mt {
	case "application/json", "application/yaml", "application/toml", "application/xml", "application/javascript", "image/svg+xml":
		return true
	default:
		return false
	}
}

func decorateAttachment(a *Attachment) {
	a.URL = "/api/attachments/" + a.ID + "/file"
	label := strings.NewReplacer("[", "(", "]", ")").Replace(a.Filename)
	if isDisplayableImageMIME(a.MimeType) {
		alt := label
		if strings.TrimSpace(a.Description) != "" {
			alt = strings.NewReplacer("[", "(", "]", ")").Replace(strings.TrimSpace(a.Description))
		}
		a.Markdown = fmt.Sprintf("![%s](%s)", alt, a.URL)
	} else {
		a.Markdown = fmt.Sprintf("[%s](%s)", label, a.URL)
	}
}
