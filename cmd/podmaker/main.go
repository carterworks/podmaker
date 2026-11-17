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
	"github.com/carterworks/podmaker/internal/jobs"
	"github.com/carterworks/podmaker/internal/narrate"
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

	worker := jobs.New(st, logger, map[store.Kind]jobs.Processor{
		store.KindVideo:   download.New(st, cfg.YTDLP, logger).Processor(),
		store.KindArticle: narrate.New(st, cfg.Engines, cfg.Defuddle, cfg.FFmpeg, logger).Processor(),
	})
	for _, tool := range []struct{ name, path string }{
		{"yt-dlp", cfg.YTDLP}, {"defuddle", cfg.Defuddle}, {"ffmpeg", cfg.FFmpeg},
	} {
		if path, err := exec.LookPath(tool.path); err != nil {
			logger.Warn(tool.name+" not found; episodes that need it will fail", "path", tool.path)
		} else {
			logger.Info("using "+tool.name, "path", path)
		}
	}
	if len(cfg.Engines) == 0 {
		logger.Info("article narration is off; set OPENROUTER_API_KEY or TTS_LOCAL_URL to turn it on")
	}
	for _, e := range cfg.Engines {
		info := e.Info()
		logger.Info("speech engine", "id", info.ID, "model", info.DefaultModel, "voice", info.DefaultVoice)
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
		Engines:       cfg.Engines,
	}, st, worker, logger)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	queued, err := st.RequeueInterrupted()
	if err != nil {
		return fmt.Errorf("requeue interrupted downloads: %w", err)
	}
	if len(queued) > 0 {
		logger.Info("requeued unfinished episodes", "count", len(queued))
	}
	worker.Start(ctx)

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

	logger.Info("listening", "addr", httpServer.Addr, "default_feed", defaultFeed.Title, "data_dir", cfg.DataDir)

	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve HTTP: %w", err)
	}
	return nil
}
