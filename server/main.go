package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

var (
	appVersion = "dev"
	appCommit  = "none"
)

func main() {
	addr := flag.String("addr", envOr("STAKS_ADDR", ":8083"), "HTTP listen address")
	dbPath := flag.String("db", envOr("STAKS_DB", "./data/staks.db"), "SQLite database path")
	uploadsDir := flag.String("uploads-dir", envOr("STAKS_UPLOADS_DIR", ""), "Directory for file attachments (defaults to <db-dir>/uploads)")
	maxUploadMB := flag.Int64("max-upload-mb", envInt64Or("STAKS_MAX_UPLOAD_MB", defaultMaxUploadMB), "Maximum upload size in MB")
	publicURL := flag.String("public-url", envOr("STAKS_PUBLIC_URL", ""), "Optional public base URL for generated upload links (auto-detected from request headers if empty)")
	webDir := flag.String("web-dir", envOr("STAKS_WEB_DIR", ""), "Path to built Angular static files")
	defaultUser := flag.String("default-user", envOr("STAKS_DEFAULT_USER", "admin"), "Default owner username")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	db, err := openDB(*dbPath)
	if err != nil {
		logger.Error("database init failed", "err", err)
		os.Exit(1)
	}
	defer db.Close()

	resolvedUploads := *uploadsDir
	if resolvedUploads == "" {
		resolvedUploads = filepath.Join(filepath.Dir(*dbPath), "uploads")
	}
	attachmentStore, err := newLocalAttachmentStore(resolvedUploads)
	if err != nil {
		logger.Error("uploads dir init failed", "dir", resolvedUploads, "err", err)
		os.Exit(1)
	}
	maxBytes := *maxUploadMB << 20
	if maxBytes <= 0 {
		maxBytes = defaultMaxUploadMB << 20
	}

	srv := &Server{
		db:             db,
		defaultUser:    *defaultUser,
		webDir:         *webDir,
		publicURL:      *publicURL,
		attachments:    attachmentStore,
		uploadTokens:   newUploadTokenStore(uploadTokenTTL),
		maxUploadBytes: maxBytes,
		logger:         logger,
	}

	if err := srv.bootstrapOwnerPassword(context.Background(), os.Getenv("STAKS_PASSWORD")); err != nil {
		logger.Error("password bootstrap failed", "err", err)
		os.Exit(1)
	}

	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           srv.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		logger.Info("staks listening", "addr", *addr, "db", *dbPath, "uploadsDir", resolvedUploads, "webDir", *webDir, "version", appVersion, "commit", appCommit)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server error", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("shutdown error", "err", err)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt64Or(key string, fallback int64) int64 {
	if raw := os.Getenv(key); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}
