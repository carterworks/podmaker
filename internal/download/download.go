// Package download turns a video URL into an MP3 episode using yt-dlp and
// ffmpeg, with one job processed at a time to keep CPU use predictable.
package download

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/carterworks/podmaker/internal/store"
)

const defaultJobTimeout = 2 * time.Hour

type Metadata struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Uploader    string  `json:"uploader"`
	Channel     string  `json:"channel"`
	Duration    float64 `json:"duration"`
	WebpageURL  string  `json:"webpage_url"`
	Thumbnail   string  `json:"thumbnail"`
}

type Worker struct {
	store   *store.Store
	ytdlp   string
	logger  *slog.Logger
	timeout time.Duration
	queue   chan string

	mu      sync.Mutex
	cancels map[string]context.CancelFunc
}

func New(st *store.Store, ytdlp string, logger *slog.Logger) *Worker {
	return &Worker{
		store:   st,
		ytdlp:   ytdlp,
		logger:  logger,
		timeout: defaultJobTimeout,
		queue:   make(chan string, 256),
		cancels: make(map[string]context.CancelFunc),
	}
}

func (w *Worker) Start(ctx context.Context) {
	go w.loop(ctx)
}

func (w *Worker) loop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-w.queue:
			w.Process(ctx, id)
		}
	}
}

func (w *Worker) Enqueue(id string) {
	w.queue <- id
}

// Cancel stops an in-flight job, for example when its episode is deleted.
func (w *Worker) Cancel(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if cancel, ok := w.cancels[id]; ok {
		cancel()
	}
}

// Process runs one episode to completion. It is synchronous and safe to call
// directly in tests; Start drains the queue with a single worker.
func (w *Worker) Process(ctx context.Context, id string) {
	ep, ok := w.store.Get(id)
	if !ok || ep.Status == store.StatusReady {
		return
	}
	if _, err := w.store.Update(id, func(ep *store.Episode) {
		ep.Status = store.StatusWorking
		ep.Error = ""
	}); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			w.logger.Error("mark episode working", "id", id, "error", err)
		}
		return
	}

	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	w.mu.Lock()
	w.cancels[id] = cancel
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.cancels, id)
		w.mu.Unlock()
	}()

	err := w.run(ctx, id)
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, store.ErrNotFound) {
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("download timed out")
	}

	w.logger.Error("episode download failed", "id", id, "error", err)
	if _, updateErr := w.store.Update(id, func(ep *store.Episode) {
		ep.Status = store.StatusFailed
		ep.Error = truncate(err.Error(), 800)
	}); updateErr != nil && !errors.Is(updateErr, store.ErrNotFound) {
		w.logger.Error("mark episode failed", "id", id, "error", updateErr)
	}
}

func (w *Worker) run(ctx context.Context, id string) error {
	ep, ok := w.store.Get(id)
	if !ok {
		return store.ErrNotFound
	}

	meta, err := w.fetchMetadata(ctx, ep.SourceURL)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = "Untitled episode"
	}
	author := strings.TrimSpace(meta.Uploader)
	if author == "" {
		author = strings.TrimSpace(meta.Channel)
	}
	if _, err := w.store.Update(id, func(ep *store.Episode) {
		ep.SourceID = meta.ID
		ep.Title = title
		ep.Description = meta.Description
		ep.Author = author
		ep.DurationSeconds = int(math.Round(meta.Duration))
	}); err != nil {
		return err
	}

	tmpDir, err := os.MkdirTemp(w.store.TempDir(), id+"-")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	if err := w.fetchAudio(ctx, ep.SourceURL, id, tmpDir); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	mediaSrc := filepath.Join(tmpDir, id+".mp3")
	info, err := os.Stat(mediaSrc)
	if err != nil || info.Size() == 0 {
		return errors.New("yt-dlp produced no audio file")
	}

	mediaDest := filepath.Join(w.store.MediaDir(), id+".mp3")
	if err := os.Rename(mediaSrc, mediaDest); err != nil {
		return fmt.Errorf("store audio: %w", err)
	}

	imageFile := ""
	imageDest := ""
	if _, err := os.Stat(filepath.Join(tmpDir, id+".jpg")); err == nil {
		imageDest = filepath.Join(w.store.ImageDir(), id+".jpg")
		if err := os.Rename(filepath.Join(tmpDir, id+".jpg"), imageDest); err != nil {
			os.Remove(mediaDest)
			return fmt.Errorf("store artwork: %w", err)
		}
		imageFile = id + ".jpg"
	}

	if _, err := w.store.Update(id, func(ep *store.Episode) {
		ep.Status = store.StatusReady
		ep.Error = ""
		ep.MediaFile = id + ".mp3"
		ep.ImageFile = imageFile
		ep.SizeBytes = info.Size()
	}); err != nil {
		os.Remove(mediaDest)
		if imageDest != "" {
			os.Remove(imageDest)
		}
		return err
	}

	w.logger.Info("episode ready", "id", id, "title", title, "bytes", info.Size())
	return nil
}

func (w *Worker) fetchMetadata(ctx context.Context, sourceURL string) (Metadata, error) {
	cmd := exec.CommandContext(ctx, w.ytdlp,
		"--ignore-config",
		"--no-playlist",
		"--no-warnings",
		"--skip-download",
		"--dump-single-json",
		"--",
		sourceURL,
	)
	var stderr tailBuffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return Metadata{}, fmt.Errorf("fetch metadata: %w%s", err, suffix(stderr.String()))
	}
	return parseMetadata(out)
}

func (w *Worker) fetchAudio(ctx context.Context, sourceURL, id, tmpDir string) error {
	cmd := exec.CommandContext(ctx, w.ytdlp,
		"--ignore-config",
		"--no-playlist",
		"--no-warnings",
		"--no-progress",
		"--extract-audio",
		"--audio-format", "mp3",
		"--audio-quality", "5",
		"--embed-metadata",
		"--embed-thumbnail",
		"--convert-thumbnails", "jpg",
		"--write-thumbnail",
		"--no-mtime",
		"--output", filepath.Join(tmpDir, id+".%(ext)s"),
		"--",
		sourceURL,
	)
	var output tailBuffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("download audio: %w%s", err, suffix(output.String()))
	}
	return nil
}

func parseMetadata(data []byte) (Metadata, error) {
	var meta Metadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return Metadata{}, fmt.Errorf("parse yt-dlp metadata: %w", err)
	}
	return meta, nil
}

// CanonicalURL validates user input and normalizes YouTube links so the same
// video is deduplicated regardless of share URL flavor or tracking params.
func CanonicalURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("URL is not valid")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("URL must start with http:// or https://")
	}
	if u.Host == "" {
		return "", errors.New("URL is missing a host")
	}
	if u.User != nil {
		return "", errors.New("URLs with credentials are not supported")
	}
	u.Fragment = ""
	host := strings.ToLower(u.Hostname())

	switch host {
	case "youtu.be", "www.youtu.be":
		id := strings.Trim(u.Path, "/")
		if isYouTubeID(id) {
			return youtubeWatchURL(id), nil
		}
		return "", errors.New("not a single YouTube video URL")
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		if id := u.Query().Get("v"); isYouTubeID(id) {
			return youtubeWatchURL(id), nil
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) == 2 && (parts[0] == "shorts" || parts[0] == "live" || parts[0] == "embed") && isYouTubeID(parts[1]) {
			return youtubeWatchURL(parts[1]), nil
		}
		return "", errors.New("not a single YouTube video URL")
	}
	return u.String(), nil
}

func youtubeWatchURL(id string) string {
	return "https://www.youtube.com/watch?v=" + id
}

func isYouTubeID(s string) bool {
	if len(s) != 11 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

func suffix(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = truncate(s, 600)
	return ": " + s
}

func truncate(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > 16*1024 {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-16*1024:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
