package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/carterworks/podmaker/internal/buildinfo"
	"github.com/carterworks/podmaker/internal/config"
	"github.com/carterworks/podmaker/internal/download"
	"github.com/carterworks/podmaker/internal/server"
	"github.com/carterworks/podmaker/internal/store"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(logger); err != nil {
		logger.Error("podmaker stopped", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defaultFeed, err := st.EnsureDefaultFeed(store.Feed{
		Token:       cfg.Token,
		Title:       cfg.Title,
		Description: cfg.Description,
		Author:      cfg.Author,
		Email:       cfg.Email,
		Language:    cfg.Language,
		Category:    cfg.Category,
	})
	if err != nil {
		return fmt.Errorf("ensure default feed: %w", err)
	}
	if normalized, err := download.NormalizeStoredTranscripts(st, logger); err != nil {
		logger.Warn("normalize stored transcripts", "error", err)
	} else if normalized > 0 {
		logger.Info("normalized stored transcripts", "count", normalized)
	}

	worker := download.New(st, cfg.YTDLP, logger)
	if path, err := exec.LookPath(cfg.YTDLP); err != nil {
		logger.Warn("yt-dlp not found; episode downloads will fail", "path", cfg.YTDLP)
	} else {
		logger.Info("using yt-dlp", "path", path)
	}

	srv, err := server.New(server.Config{
		Author:        cfg.Author,
		Email:         cfg.Email,
		Language:      cfg.Language,
		Category:      cfg.Category,
		PublicBaseURL: cfg.PublicBaseURL,
		Version:       buildinfo.VersionString(),
		Commit:        buildinfo.Commit,
		BuildDate:     buildinfo.BuildDate,
	}, st, worker, logger)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	worker.Start(ctx)

	queued, err := st.RequeueInterrupted()
	if err != nil {
		return fmt.Errorf("requeue interrupted downloads: %w", err)
	}
	for _, id := range queued {
		worker.Enqueue(id)
	}
	if len(queued) > 0 {
		logger.Info("requeued unfinished episodes", "count", len(queued))
	}

	httpServer := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			logger.Error("shut down web server", "error", err)
		}
	}()

	feedPath := "/feed/" + defaultFeed.Token + ".xml"
	if cfg.PublicBaseURL != "" {
		feedPath = cfg.PublicBaseURL + feedPath
	}
	logger.Info("listening", "addr", httpServer.Addr, "feed", feedPath, "default_feed", defaultFeed.Title, "data_dir", cfg.DataDir)

	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve HTTP: %w", err)
	}
	return nil
}
