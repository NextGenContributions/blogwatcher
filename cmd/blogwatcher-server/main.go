package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/NextGenContributions/blogwatcher/internal/api"
	"github.com/NextGenContributions/blogwatcher/internal/storage"
	"github.com/NextGenContributions/blogwatcher/internal/version"
)

const (
	defaultListenAddr = ":8080"
	shutdownTimeout   = 15 * time.Second
)

type config struct {
	listen       string
	dbPath       string
	unsafeClient bool
	workers      int
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func loadConfig() (config, error) {
	cfg := config{
		listen:       envOr("BLOGWATCHER_LISTEN", defaultListenAddr),
		dbPath:       os.Getenv("BLOGWATCHER_DB"),
		unsafeClient: false,
		workers:      api.DefaultWorkers,
	}
	if raw := os.Getenv("BLOGWATCHER_UNSAFE_CLIENT"); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return cfg, fmt.Errorf("invalid BLOGWATCHER_UNSAFE_CLIENT: %w", err)
		}
		cfg.unsafeClient = parsed
	}
	if raw := os.Getenv("BLOGWATCHER_WORKERS"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			return cfg, fmt.Errorf("invalid BLOGWATCHER_WORKERS: %q (expected a positive integer)", raw)
		}
		cfg.workers = parsed
	}

	flag.StringVar(&cfg.listen, "listen", cfg.listen, "Address to listen on (env: BLOGWATCHER_LISTEN)")
	flag.StringVar(&cfg.dbPath, "db", cfg.dbPath, "Path to the SQLite database file (env: BLOGWATCHER_DB, default: ~/.blogwatcher-cli/blogwatcher-cli.db)")
	flag.BoolVar(&cfg.unsafeClient, "unsafe-client", cfg.unsafeClient, "Disable SSRF protection (allow requests to private/loopback IPs) (env: BLOGWATCHER_UNSAFE_CLIENT)")
	flag.IntVar(&cfg.workers, "workers", cfg.workers, "Default concurrent scan workers (env: BLOGWATCHER_WORKERS)")
	flag.Parse()

	if cfg.workers < 1 {
		return cfg, fmt.Errorf("workers must be a positive integer, got %d", cfg.workers)
	}
	return cfg, nil
}

func main() {
	if err := run(); err != nil {
		slog.Error("server exited with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := storage.OpenDatabase(ctx, cfg.dbPath)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() {
		if cerr := db.Close(); cerr != nil {
			logger.Error("close database", "error", cerr)
		}
	}()

	apiServer := api.New(db, api.Config{
		UnsafeClient:   cfg.unsafeClient,
		DefaultWorkers: cfg.workers,
		Logger:         logger,
	})

	srv := &http.Server{
		Addr:              cfg.listen,
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("starting blogwatcher api",
			"listen", cfg.listen,
			"db", db.Path(),
			"version", version.Version,
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			return fmt.Errorf("serve: %w", err)
		}
		return nil
	case <-ctx.Done():
		logger.Info("shutting down")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-errCh; err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	logger.Info("stopped")
	return nil
}
