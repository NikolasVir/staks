package main

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	sessionCookieName = "staks_session"
	sessionTTL        = 30 * 24 * time.Hour
	pbkdf2Iterations  = 210_000
	minPasswordLen    = 8
	defaultServerName = "STAKS"
	maxServerNameLen  = 64
)

type authContextKey struct{}

type authIdentity struct {
	Actor   string
	IsOwner bool // true for cookie session, false for agent API keys
}

func (s *Server) bootstrapOwnerPassword(ctx context.Context, password string) error {
	if strings.TrimSpace(password) == "" {
		return nil
	}
	configured, err := s.isOwnerConfigured(ctx)
	if err != nil || configured {
		return err
	}
	return s.setOwnerCredentials(ctx, s.defaultUser, password)
}

func (s *Server) isOwnerConfigured(ctx context.Context) (bool, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'owner_password_hash'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return v != "", err
}

func (s *Server) ownerUsername(ctx context.Context) string {
	var v string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'owner_user'`).Scan(&v); err == nil && v != "" {
		return v
	}
	return s.defaultUser
}

func (s *Server) serverName(ctx context.Context) string {
	var v string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'server_name'`).Scan(&v); err == nil {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return defaultServerName
}

func (s *Server) setServerName(ctx context.Context, raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if len([]rune(name)) > maxServerNameLen {
		return "", fmt.Errorf("%w: serverName cannot exceed %d characters", errBadRequest, maxServerNameLen)
	}
	if name == "" {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM meta WHERE key = 'server_name'`); err != nil {
			return "", err
		}
		return defaultServerName, nil
	}
	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO meta (key, value) VALUES ('server_name', ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		name,
	)
	if err != nil {
		return "", err
	}
	return name, nil
}

func (s *Server) setOwnerCredentials(ctx context.Context, username, password string) error {
	user := strings.TrimSpace(username)
	if user == "" {
		user = s.defaultUser
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for k, v := range map[string]string{
		"owner_user":          user,
		"owner_password_hash": hash,
	} {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO meta (key, value) VALUES (?, ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
			k,
			v,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk, err := pbkdf2.Key(sha256.New, password, salt, pbkdf2Iterations, 32)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("pbkdf2$%d$%s$%s", pbkdf2Iterations, hex.EncodeToString(salt), hex.EncodeToString(dk)), nil
}

func verifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2" {
		return false
	}
	iters, err := strconv.Atoi(parts[1])
	if err != nil || iters < 10_000 {
		return false
	}
	salt, err := hex.DecodeString(parts[2])
	if err != nil {
		return false
	}
	want, err := hex.DecodeString(parts[3])
	if err != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iters, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func randomToken(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *Server) createSession(ctx context.Context, w http.ResponseWriter, r *http.Request, username string) error {
	raw, err := randomToken(32)
	if err != nil {
		return err
	}
	expires := time.Now().UTC().Add(sessionTTL)
	_, err = s.db.ExecContext(
		ctx,
		`INSERT INTO sessions (token_hash, username, expires_at) VALUES (?, ?, ?)`,
		sha256Hex(raw),
		username,
		expires.Format(time.RFC3339),
	)
	if err != nil {
		return err
	}
	// Clean expired sessions opportunistically.
	_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, nowISO())

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    raw,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
		Expires:  expires,
		MaxAge:   int(sessionTTL.Seconds()),
	})
	return nil
}

func (s *Server) authenticateRequest(r *http.Request) (authIdentity, bool) {
	ctx := r.Context()

	// 1. Bearer API key (for AI agents & CLI scripts)
	if hdr := r.Header.Get("Authorization"); strings.HasPrefix(hdr, "Bearer ") {
		raw := strings.TrimSpace(strings.TrimPrefix(hdr, "Bearer "))
		if raw != "" {
			var id int64
			var name string
			err := s.db.QueryRowContext(
				ctx,
				`SELECT id, name FROM api_keys WHERE key_hash = ?`,
				sha256Hex(raw),
			).Scan(&id, &name)
			if err == nil {
				_, _ = s.db.ExecContext(ctx, `UPDATE api_keys SET last_used_at = ? WHERE id = ?`, nowISO(), id)
				return authIdentity{Actor: name, IsOwner: false}, true
			}
		}
		return authIdentity{}, false
	}

	// 2. Owner session cookie (for browser UI)
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return authIdentity{}, false
	}
	var username, expiresRaw string
	err = s.db.QueryRowContext(
		ctx,
		`SELECT username, expires_at FROM sessions WHERE token_hash = ?`,
		sha256Hex(cookie.Value),
	).Scan(&username, &expiresRaw)
	if err != nil {
		return authIdentity{}, false
	}
	exp, err := time.Parse(time.RFC3339, expiresRaw)
	if err != nil || time.Now().UTC().After(exp) {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, sha256Hex(cookie.Value))
		return authIdentity{}, false
	}
	return authIdentity{Actor: username, IsOwner: true}, true
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := s.authenticateRequest(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		ctx := context.WithValue(r.Context(), authContextKey{}, id)
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) requireOwner(next http.HandlerFunc) http.HandlerFunc {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		id, _ := r.Context().Value(authContextKey{}).(authIdentity)
		if !id.IsOwner {
			writeError(w, http.StatusForbidden, "owner session required")
			return
		}
		next(w, r)
	})
}

func (s *Server) actorFromRequest(r *http.Request) string {
	if id, ok := r.Context().Value(authContextKey{}).(authIdentity); ok && id.Actor != "" {
		return id.Actor
	}
	return s.defaultUser
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	configured, err := s.isOwnerConfigured(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check auth status")
		return
	}
	id, ok := s.authenticateRequest(r)
	writeJSON(w, http.StatusOK, AuthStatus{
		SetupRequired: !configured,
		Authenticated: ok,
		User:          id.Actor,
		ServerName:    s.serverName(r.Context()),
	})
}

func (s *Server) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	configured, err := s.isOwnerConfigured(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check setup state")
		return
	}
	if configured {
		writeError(w, http.StatusConflict, "owner account is already configured")
		return
	}
	var req setupReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(req.Password) < minPasswordLen {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("password must be at least %d characters", minPasswordLen))
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		username = s.defaultUser
	}
	if err := s.setOwnerCredentials(r.Context(), username, req.Password); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save credentials")
		return
	}
	if err := s.createSession(r.Context(), w, r, username); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start session")
		return
	}
	writeJSON(w, http.StatusCreated, AuthStatus{
		SetupRequired: false,
		Authenticated: true,
		User:          username,
		ServerName:    s.serverName(r.Context()),
	})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	var req loginReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var storedHash string
	err := s.db.QueryRowContext(r.Context(), `SELECT value FROM meta WHERE key = 'owner_password_hash'`).Scan(&storedHash)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusPreconditionRequired, "setup required before login")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read credentials")
		return
	}
	if !verifyPassword(storedHash, req.Password) {
		writeError(w, http.StatusUnauthorized, "invalid password")
		return
	}
	username := s.ownerUsername(r.Context())
	if err := s.createSession(r.Context(), w, r, username); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start session")
		return
	}
	writeJSON(w, http.StatusOK, AuthStatus{
		SetupRequired: false,
		Authenticated: true,
		User:          username,
		ServerName:    s.serverName(r.Context()),
	})
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, ServerSettings{
		ServerName: s.serverName(r.Context()),
	})
}

func (s *Server) handlePatchSettings(w http.ResponseWriter, r *http.Request) {
	var req patchSettingsReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	name := s.serverName(r.Context())
	if req.ServerName != nil {
		updated, err := s.setServerName(r.Context(), *req.ServerName)
		if errors.Is(err, errBadRequest) {
			writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errBadRequest.Error()+": "))
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save settings")
			return
		}
		name = updated
	}
	writeJSON(w, http.StatusOK, ServerSettings{ServerName: name})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil && cookie.Value != "" {
		_, _ = s.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE token_hash = ?`, sha256Hex(cookie.Value))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListKeys(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(
		r.Context(),
		`SELECT id, name, key_prefix, created_at, last_used_at
		 FROM api_keys
		 ORDER BY id DESC`,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list api keys")
		return
	}
	defer rows.Close()

	keys := make([]APIKey, 0)
	for rows.Next() {
		var k APIKey
		var lastUsed sql.NullString
		if err := rows.Scan(&k.ID, &k.Name, &k.Prefix, &k.CreatedAt, &lastUsed); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to scan api key")
			return
		}
		if lastUsed.Valid {
			v := lastUsed.String
			k.LastUsedAt = &v
		}
		keys = append(keys, k)
	}
	writeJSON(w, http.StatusOK, keys)
}

func (s *Server) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	var req createKeyReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "key name (actor) is required")
		return
	}

	rawSecret, err := randomToken(32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate key")
		return
	}
	fullKey := "staks_" + rawSecret
	prefix := fullKey[:14]
	createdAt := nowISO()

	res, err := s.db.ExecContext(
		r.Context(),
		`INSERT INTO api_keys (name, key_prefix, key_hash, created_at) VALUES (?, ?, ?, ?)`,
		name,
		prefix,
		sha256Hex(fullKey),
		createdAt,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store api key")
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, http.StatusCreated, APIKeyCreated{
		APIKey: APIKey{
			ID:        id,
			Name:      name,
			Prefix:    prefix,
			CreatedAt: createdAt,
		},
		Key: fullKey,
	})
}

func (s *Server) handleDeleteKey(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid key id")
		return
	}
	res, err := s.db.ExecContext(r.Context(), `DELETE FROM api_keys WHERE id = ?`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete api key")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "api key not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
