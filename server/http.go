package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"
)

type Server struct {
	db             *sql.DB
	defaultUser    string
	webDir         string
	publicURL      string
	attachments    AttachmentStore
	uploadTokens   *uploadTokenStore
	maxUploadBytes int64
	logger         *slog.Logger
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()

	// Public endpoints
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	mux.HandleFunc("POST /api/auth/setup", s.handleAuthSetup)
	mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleAuthLogout)

	// Owner-only settings, key management & backup export
	mux.HandleFunc("GET /api/settings", s.requireAuth(s.handleGetSettings))
	mux.HandleFunc("PATCH /api/settings", s.requireOwner(s.handlePatchSettings))
	mux.HandleFunc("GET /api/keys", s.requireOwner(s.handleListKeys))
	mux.HandleFunc("POST /api/keys", s.requireOwner(s.handleCreateKey))
	mux.HandleFunc("DELETE /api/keys/{id}", s.requireOwner(s.handleDeleteKey))
	mux.HandleFunc("GET /api/export", s.requireAuth(s.handleExport))

	// Authenticated REST API (owner session OR agent Bearer key)
	mux.HandleFunc("GET /api/wiki", s.requireAuth(s.handleListWiki))
	mux.HandleFunc("POST /api/wiki", s.requireAuth(s.handleCreateWiki))
	mux.HandleFunc("GET /api/wiki/{slug}", s.requireAuth(s.handleGetWiki))
	mux.HandleFunc("PUT /api/wiki/{slug}", s.requireAuth(s.handleUpdateWiki))
	mux.HandleFunc("DELETE /api/wiki/{slug}", s.requireAuth(s.handleDeleteWiki))

	mux.HandleFunc("GET /api/tickets", s.requireAuth(s.handleListTickets))
	mux.HandleFunc("POST /api/tickets", s.requireAuth(s.handleCreateTicket))
	mux.HandleFunc("GET /api/tickets/{id}", s.requireAuth(s.handleGetTicket))
	mux.HandleFunc("PATCH /api/tickets/{id}", s.requireAuth(s.handlePatchTicket))
	mux.HandleFunc("DELETE /api/tickets/{id}", s.requireAuth(s.handleDeleteTicket))
	mux.HandleFunc("POST /api/tickets/{id}/comments", s.requireAuth(s.handleAddComment))

	mux.HandleFunc("GET /api/search", s.requireAuth(s.handleSearch))

	mux.HandleFunc("GET /api/attachments", s.requireAuth(s.handleListAttachments))
	mux.HandleFunc("POST /api/attachments", s.requireAuth(s.handleCreateAttachment))
	mux.HandleFunc("POST /api/attachments/upload-urls", s.requireAuth(s.handleCreateUploadURL))
	mux.HandleFunc("POST /api/attachments/upload/{token}", s.handleTokenUpload)
	mux.HandleFunc("GET /api/attachments/{id}", s.requireAuth(s.handleGetAttachment))
	mux.HandleFunc("GET /api/attachments/{id}/file", s.requireAuth(s.handleGetAttachmentFile))
	mux.HandleFunc("PATCH /api/attachments/{id}", s.requireAuth(s.handlePatchAttachment))
	mux.HandleFunc("PUT /api/attachments/{id}/file", s.requireAuth(s.handleReplaceAttachmentFile))
	mux.HandleFunc("DELETE /api/attachments/{id}", s.requireAuth(s.handleDeleteAttachment))

	// Stateless Streamable HTTP MCP endpoint
	mux.HandleFunc("POST /mcp", s.requireAuth(s.handleMCP))

	// Return JSON 404 for unknown API paths instead of falling through to SPA index.html.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "endpoint not found")
	})

	if s.webDir != "" {
		mux.Handle("/", newSPAHandler(s.webDir))
	}

	return s.loggingMiddleware(mux)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.db.PingContext(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "ok",
		"version": appVersion,
		"commit":  appCommit,
	})
}

func nowISO() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func decodeJSON(r *http.Request, dst any) error {
	return decodeJSONLimit(r, dst, 4<<20)
}

func decodeJSONLimit(r *http.Request, dst any, maxBytes int64) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("request body is required")
		}
		return err
	}
	return nil
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		s.logger.Info("http",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"ms", time.Since(start).Milliseconds(),
		)
	})
}
