package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	uploadTokenTTL         = 120 * time.Second
	maxPendingUploadTokens = 256
)

type pendingUpload struct {
	Filename    string
	MimeType    string
	Description *string
	ReplaceID   string
	Actor       string
	ExpiresAt   time.Time
}

type uploadTokenStore struct {
	mu     sync.Mutex
	tokens map[string]pendingUpload
	ttl    time.Duration
	now    func() time.Time
}

func newUploadTokenStore(ttl time.Duration) *uploadTokenStore {
	if ttl <= 0 {
		ttl = uploadTokenTTL
	}
	return &uploadTokenStore{
		tokens: make(map[string]pendingUpload),
		ttl:    ttl,
		now:    func() time.Time { return time.Now().UTC() },
	}
}

func (u *uploadTokenStore) Mint(spec pendingUpload) (string, time.Time, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	now := u.now()
	for h, entry := range u.tokens {
		if !now.Before(entry.ExpiresAt) {
			delete(u.tokens, h)
		}
	}
	if len(u.tokens) >= maxPendingUploadTokens {
		return "", time.Time{}, errors.New("too many pending upload tokens; retry shortly")
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, fmt.Errorf("generate upload token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	expiresAt := now.Add(u.ttl)
	spec.ExpiresAt = expiresAt
	u.tokens[hashUploadToken(token)] = spec
	return token, expiresAt, nil
}

func (u *uploadTokenStore) Consume(rawToken string) (pendingUpload, bool) {
	token := strings.TrimSpace(rawToken)
	if token == "" {
		return pendingUpload{}, false
	}
	hash := hashUploadToken(token)

	u.mu.Lock()
	entry, ok := u.tokens[hash]
	if ok {
		delete(u.tokens, hash)
	}
	now := u.now()
	u.mu.Unlock()

	if !ok || now.After(entry.ExpiresAt) {
		return pendingUpload{}, false
	}
	return entry, true
}

func hashUploadToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (s *Server) publicBaseURL(r *http.Request) string {
	if u := strings.TrimRight(strings.TrimSpace(s.publicURL), "/"); u != "" {
		return u
	}
	host := firstHeaderValue(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if host == "" {
		return ""
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if proto := strings.ToLower(firstHeaderValue(r.Header.Get("X-Forwarded-Proto"))); proto == "http" || proto == "https" {
		scheme = proto
	}
	return scheme + "://" + host
}

func firstHeaderValue(raw string) string {
	if idx := strings.IndexByte(raw, ','); idx >= 0 {
		raw = raw[:idx]
	}
	return strings.TrimSpace(raw)
}

func (s *Server) createUploadURL(ctx context.Context, req createUploadURLReq, actor, baseURL string) (UploadURLResponse, error) {
	if s.uploadTokens == nil {
		return UploadURLResponse{}, errors.New("upload tokens are not configured")
	}
	filename := sanitizeDisplayFilename(req.Filename)
	if filename == "" {
		return UploadURLResponse{}, fmt.Errorf("%w: filename is required", errBadRequest)
	}
	replaceID := strings.TrimSpace(req.ReplaceID)
	if replaceID != "" {
		if _, err := s.getAttachment(ctx, replaceID); err != nil {
			return UploadURLResponse{}, err
		}
	}

	token, expiresAt, err := s.uploadTokens.Mint(pendingUpload{
		Filename:    filename,
		MimeType:    strings.TrimSpace(req.MimeType),
		Description: req.Description,
		ReplaceID:   replaceID,
		Actor:       actor,
	})
	if err != nil {
		return UploadURLResponse{}, err
	}

	uploadPath := "/api/attachments/upload/" + token
	uploadURL := uploadPath
	if base := strings.TrimRight(strings.TrimSpace(baseURL), "/"); base != "" {
		uploadURL = base + uploadPath
	}
	return UploadURLResponse{
		UploadURL:  uploadURL,
		UploadPath: uploadPath,
		Method:     "POST",
		ExpiresAt:  expiresAt.Format(time.RFC3339),
		MaxBytes:   s.uploadLimitBytes(),
		Filename:   filename,
		ReplaceID:  replaceID,
	}, nil
}

func (s *Server) handleCreateUploadURL(w http.ResponseWriter, r *http.Request) {
	var req createUploadURLReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.createUploadURL(r.Context(), req, s.actorFromRequest(r), s.publicBaseURL(r))
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "attachment to replace not found")
		return
	}
	if errors.Is(err, errBadRequest) {
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadRequest.Error()+": "))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create upload URL")
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleTokenUpload(w http.ResponseWriter, r *http.Request) {
	if s.uploadTokens == nil {
		writeError(w, http.StatusServiceUnavailable, "upload tokens unavailable")
		return
	}
	pending, ok := s.uploadTokens.Consume(r.PathValue("token"))
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid or expired upload token")
		return
	}

	limit := s.uploadLimitBytes()
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	mimeType := pending.MimeType
	var data []byte
	var err error

	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, limit+(2<<20))
		if err = r.ParseMultipartForm(8 << 20); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("file exceeds max upload size (%d MB)", limit>>20))
				return
			}
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid multipart upload: %v", err))
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		f, hdr, ferr := r.FormFile("file")
		if ferr != nil {
			writeError(w, http.StatusBadRequest, "form field 'file' is required")
			return
		}
		defer f.Close()

		data, err = io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, "failed reading uploaded file")
			return
		}
		if int64(len(data)) > limit {
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("file exceeds max upload size (%d MB)", limit>>20))
			return
		}
		if mimeType == "" && hdr != nil {
			mimeType = hdr.Header.Get("Content-Type")
		}
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, limit+1)
		data, err = io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("file exceeds max upload size (%d MB)", limit>>20))
				return
			}
			writeError(w, http.StatusBadRequest, "failed reading upload body")
			return
		}
		if int64(len(data)) > limit {
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("file exceeds max upload size (%d MB)", limit>>20))
			return
		}
		if mimeType == "" && ct != "" && !strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
			mimeType = r.Header.Get("Content-Type")
		}
	}

	if pending.ReplaceID != "" {
		item, err := s.replaceAttachmentFile(r.Context(), pending.ReplaceID, pending.Filename, mimeType, pending.Description, data, pending.Actor)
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
		return
	}

	desc := ""
	if pending.Description != nil {
		desc = *pending.Description
	}
	item, err := s.createAttachment(r.Context(), pending.Filename, mimeType, desc, data, pending.Actor)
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
