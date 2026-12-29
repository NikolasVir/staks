package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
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

	srv := &Server{
		db:          db,
		defaultUser: *defaultUser,
		webDir:      *webDir,
		logger:      logger,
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
		logger.Info("staks listening", "addr", *addr, "db", *dbPath, "webDir", *webDir, "version", appVersion, "commit", appCommit)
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
