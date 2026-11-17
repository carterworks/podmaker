// Package server exposes the control panel, private feeds, and audio files.
package server

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/carterworks/podmaker/internal/feed"
	"github.com/carterworks/podmaker/internal/jobs"
	"github.com/carterworks/podmaker/internal/narrate"
	"github.com/carterworks/podmaker/internal/store"
	"github.com/carterworks/podmaker/internal/tts"
)

//go:embed web
var webAssets embed.FS

const (
	maxFeedFormSize = 8 << 20
	maxArtworkSize  = 5 << 20

	defaultArtworkPath = "artwork/default-cover.jpg"
	defaultArtworkName = "podmaker-default-v1.jpg"
)

var defaultArtworkModTime = time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)

type Config struct {
	Author        string
	Email         string
	Language      string
	Category      string
	PublicBaseURL string
	Version       string
	Commit        string
	BuildDate     string
	Engines       []tts.Engine
}

type Server struct {
	cfg            Config
	store          *store.Store
	worker         *jobs.Worker
	logger         *slog.Logger
	web            fs.FS
	defaultArtwork []byte
	mux            *http.ServeMux
	engines        map[string]tts.Engine
	catalog        catalog
	previews       previewCache
}

type feedView struct {
	ID           string          `json:"id"`
	Title        string          `json:"title"`
	Description  string          `json:"description"`
	FeedURL      string          `json:"feedUrl"`
	ImageURL     string          `json:"imageUrl,omitempty"`
	ArtworkURL   string          `json:"artworkUrl,omitempty"`
	EpisodeCount int             `json:"episodeCount"`
	Narration    store.Narration `json:"narration"`
}

type episodeView struct {
	ID              string           `json:"id"`
	FeedID          string           `json:"feedId"`
	Kind            store.Kind       `json:"kind"`
	Progress        *jobs.Progress   `json:"progress,omitempty"`
	Narration       *store.Narration `json:"narration,omitempty"`
	TranscriptURL   string           `json:"transcriptUrl,omitempty"`
	ChaptersURL     string           `json:"chaptersUrl,omitempty"`
	SourceURL       string           `json:"sourceUrl"`
	Title           string           `json:"title"`
	Author          string           `json:"author,omitempty"`
	DurationSeconds int              `json:"durationSeconds"`
	Published       time.Time        `json:"published"`
	Status          store.Status     `json:"status"`
	Error           string           `json:"error,omitempty"`
	SizeBytes       int64            `json:"sizeBytes"`
	MediaURL        string           `json:"mediaUrl,omitempty"`
	ImageURL        string           `json:"imageUrl,omitempty"`
}

type stateResponse struct {
	Feeds    []feedView    `json:"feeds"`
	Episodes []episodeView `json:"episodes"`
	Engines  []engineView  `json:"engines"`
}

type healthResponse struct {
	Status        string `json:"status"`
	Version       string `json:"version"`
	Commit        string `json:"commit,omitempty"`
	BuildDate     string `json:"buildDate,omitempty"`
	Feeds         int    `json:"feeds"`
	Episodes      int    `json:"episodes"`
	ReadyEpisodes int    `json:"readyEpisodes"`
	LatestEpisode string `json:"latestEpisode,omitempty"`
}

type artworkUpload struct {
	data []byte
	ext  string
}

type feedForm struct {
	title         string
	description   string
	artwork       *artworkUpload
	removeArtwork bool
	// narration holds only the narration fields the form sent, so older
	// clients that omit them leave a feed's settings alone.
	narration map[string]string
}

func New(cfg Config, st *store.Store, worker *jobs.Worker, logger *slog.Logger) (*Server, error) {
	if cfg.Version == "" {
		cfg.Version = "dev"
	}
	sub, err := fs.Sub(webAssets, "web")
	if err != nil {
		return nil, fmt.Errorf("load web assets: %w", err)
	}
	defaultArtwork, err := fs.ReadFile(sub, defaultArtworkPath)
	if err != nil {
		return nil, fmt.Errorf("load default artwork: %w", err)
	}
	s := &Server{
		cfg:            cfg,
		store:          st,
		worker:         worker,
		logger:         logger,
		web:            sub,
		defaultArtwork: defaultArtwork,
		mux:            http.NewServeMux(),
		engines:        make(map[string]tts.Engine, len(cfg.Engines)),
	}
	for _, e := range cfg.Engines {
		s.engines[e.Info().ID] = e
	}

	s.mux.HandleFunc("GET /{$}", s.handleIndex)
	s.mux.HandleFunc("GET /assets/{name}", s.handleAsset)
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, "ok")
	})
	s.mux.HandleFunc("GET /health", s.handleHealth)
	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("POST /api/feeds", s.handleCreateFeed)
	s.mux.HandleFunc("PUT /api/feeds/{id}", s.handleUpdateFeed)
	s.mux.HandleFunc("POST /api/episodes", s.handleAddEpisode)
	s.mux.HandleFunc("DELETE /api/episodes/{id}", s.handleDeleteEpisode)
	s.mux.HandleFunc("POST /api/episodes/{id}/retry", s.handleRetryEpisode)
	s.mux.HandleFunc("GET /api/engines/{id}/models", s.handleEngineModels)
	s.mux.HandleFunc("POST /api/narration/preview", s.handlePreview)
	s.mux.HandleFunc("GET /feed/{name}", s.handleFeed)
	s.mux.HandleFunc("GET /media/{token}/{name}", s.handleMedia)
	s.mux.HandleFunc("GET /images/{token}/{name}", s.handleImage)

	return s, nil
}

func (s *Server) Handler() http.Handler {
	return recoverer(s.logger, securityHeaders(mutationGuard(s.mux)))
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(s.web, "index.html")
	if err != nil {
		s.internalError(w, "read index", err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Write(data)
}

func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	data, err := fs.ReadFile(s.web, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	contentType := mime.TypeByExtension(filepath.Ext(name))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Write(data)
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	feeds := s.store.ListFeeds()
	feedViews := make([]feedView, 0, len(feeds))
	feedsByID := make(map[string]store.Feed, len(feeds))
	for _, f := range feeds {
		feedsByID[f.ID] = f
		feedViews = append(feedViews, s.feedView(r, f))
	}

	episodes := s.store.List()
	episodeViews := make([]episodeView, 0, len(episodes))
	for _, ep := range episodes {
		token := ""
		if f, ok := feedsByID[ep.FeedID]; ok {
			token = f.Token
		}
		episodeViews = append(episodeViews, s.episodeView(ep, token))
	}

	s.writeJSON(w, http.StatusOK, stateResponse{
		Feeds:    feedViews,
		Episodes: episodeViews,
		Engines:  s.engineViews(),
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	episodes := s.store.List()
	ready := 0
	var latest time.Time
	for _, ep := range episodes {
		if ep.Status != store.StatusReady {
			continue
		}
		ready++
		if ep.Published.After(latest) {
			latest = ep.Published
		}
	}

	health := healthResponse{
		Status:        "ok",
		Version:       s.cfg.Version,
		Commit:        s.cfg.Commit,
		BuildDate:     s.cfg.BuildDate,
		Feeds:         len(s.store.ListFeeds()),
		Episodes:      len(episodes),
		ReadyEpisodes: ready,
	}
	if !latest.IsZero() {
		health.LatestEpisode = latest.UTC().Format(time.RFC3339)
	}
	s.writeJSON(w, http.StatusOK, health)
}

func (s *Server) handleCreateFeed(w http.ResponseWriter, r *http.Request) {
	form, ok := s.readFeedForm(w, r)
	if !ok {
		return
	}
	narration, err := s.applyNarrationForm(s.defaultNarration(), form.narration)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	feed, err := s.store.AddFeed(store.Feed{
		Title:       form.title,
		Description: form.description,
		Author:      s.cfg.Author,
		Email:       s.cfg.Email,
		Language:    s.cfg.Language,
		Category:    s.cfg.Category,
		Narration:   narration,
	})
	if err != nil {
		s.internalError(w, "create feed", err)
		return
	}

	if form.artwork != nil {
		imageFile, err := s.saveFeedArtwork(feed.ID, form.artwork)
		if err != nil {
			s.internalError(w, "save feed artwork", err)
			return
		}
		feed, err = s.store.UpdateFeed(feed.ID, func(f *store.Feed) {
			f.ImageFile = imageFile
		})
		if err != nil {
			s.removeImageFile(imageFile)
			s.internalError(w, "attach feed artwork", err)
			return
		}
	}

	s.logger.Info("feed created", "id", feed.ID, "title", feed.Title)
	s.writeJSON(w, http.StatusCreated, s.feedView(r, feed))
}

func (s *Server) handleUpdateFeed(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	existing, ok := s.store.GetFeed(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	form, ok := s.readFeedForm(w, r)
	if !ok {
		return
	}
	narration, err := s.applyNarrationForm(s.feedNarration(existing), form.narration)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if narration == nil {
		narration = existing.Narration
	}

	newImage := existing.ImageFile
	newFile := ""
	if form.artwork != nil {
		imageFile, err := s.saveFeedArtwork(existing.ID, form.artwork)
		if err != nil {
			s.internalError(w, "save feed artwork", err)
			return
		}
		newFile = imageFile
		newImage = imageFile
	} else if form.removeArtwork {
		newImage = ""
	}

	updated, err := s.store.UpdateFeed(id, func(f *store.Feed) {
		f.Title = form.title
		f.Description = form.description
		f.ImageFile = newImage
		f.Narration = narration
	})
	if err != nil {
		if newFile != "" {
			s.removeImageFile(newFile)
		}
		s.internalError(w, "update feed", err)
		return
	}

	if existing.ImageFile != "" && existing.ImageFile != updated.ImageFile {
		s.removeImageFile(existing.ImageFile)
	}

	s.logger.Info("feed updated", "id", updated.ID, "title", updated.Title)
	s.writeJSON(w, http.StatusOK, s.feedView(r, updated))
}

func (s *Server) readFeedForm(w http.ResponseWriter, r *http.Request) (feedForm, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFeedFormSize)
	if err := r.ParseMultipartForm(maxFeedFormSize); err != nil {
		http.Error(w, "invalid feed form", http.StatusBadRequest)
		return feedForm{}, false
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}

	form := feedForm{
		title:         strings.TrimSpace(r.FormValue("title")),
		description:   strings.TrimSpace(r.FormValue("description")),
		removeArtwork: r.FormValue("removeArtwork") == "true",
		narration:     map[string]string{},
	}
	for _, field := range narrationFields {
		if values, ok := r.MultipartForm.Value[field]; ok && len(values) > 0 {
			form.narration[field] = values[0]
		}
	}
	if form.title == "" {
		http.Error(w, "title is required", http.StatusBadRequest)
		return feedForm{}, false
	}
	if utf8.RuneCountInString(form.title) > 200 {
		http.Error(w, "title is too long", http.StatusBadRequest)
		return feedForm{}, false
	}
	if utf8.RuneCountInString(form.description) > 4000 {
		http.Error(w, "description is too long", http.StatusBadRequest)
		return feedForm{}, false
	}

	artwork, err := readArtwork(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return feedForm{}, false
	}
	form.artwork = artwork
	return form, true
}

func readArtwork(r *http.Request) (*artworkUpload, error) {
	file, header, err := r.FormFile("artwork")
	if errors.Is(err, http.ErrMissingFile) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("could not read artwork")
	}
	defer file.Close()

	if header.Size > maxArtworkSize {
		return nil, errors.New("artwork must be 5 MB or smaller")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxArtworkSize+1))
	if err != nil {
		return nil, errors.New("could not read artwork")
	}
	if len(data) > maxArtworkSize {
		return nil, errors.New("artwork must be 5 MB or smaller")
	}

	ext := ""
	switch http.DetectContentType(data) {
	case "image/jpeg":
		ext = ".jpg"
	case "image/png":
		ext = ".png"
	default:
		return nil, errors.New("artwork must be a JPEG or PNG image")
	}
	if _, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil {
		return nil, errors.New("artwork must be a valid JPEG or PNG image")
	}
	return &artworkUpload{data: data, ext: ext}, nil
}

func (s *Server) saveFeedArtwork(feedID string, upload *artworkUpload) (string, error) {
	suffix, err := store.NewID()
	if err != nil {
		return "", err
	}
	name := "feed-" + feedID + "-" + suffix + upload.ext
	if err := os.WriteFile(filepath.Join(s.store.ImageDir(), name), upload.data, 0o644); err != nil {
		return "", fmt.Errorf("write artwork: %w", err)
	}
	return name, nil
}

func (s *Server) removeImageFile(name string) {
	if name == "" || filepath.Base(name) != name {
		return
	}
	os.Remove(filepath.Join(s.store.ImageDir(), name))
}

// chooseFeed uses the requested feed, or the oldest feed when the request
// comes from a client written before feeds existed.
func (s *Server) chooseFeed(feedID string) (store.Feed, bool) {
	feedID = strings.TrimSpace(feedID)
	if feedID != "" {
		return s.store.GetFeed(feedID)
	}
	feeds := s.store.ListFeeds()
	if len(feeds) == 0 {
		return store.Feed{}, false
	}
	return feeds[0], true
}

func (s *Server) handleDeleteEpisode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.worker.Cancel(id)
	ep, err := s.store.Delete(id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.internalError(w, "delete episode", err)
		return
	}
	if ep.MediaFile != "" {
		os.Remove(filepath.Join(s.store.MediaDir(), ep.MediaFile))
	}
	if ep.TranscriptFile != "" {
		os.Remove(filepath.Join(s.store.MediaDir(), ep.TranscriptFile))
	}
	if ep.ChaptersFile != "" {
		os.Remove(filepath.Join(s.store.MediaDir(), ep.ChaptersFile))
	}
	if ep.ImageFile != "" {
		os.Remove(filepath.Join(s.store.ImageDir(), ep.ImageFile))
	}
	if ep.Kind == store.KindArticle {
		os.Remove(filepath.Join(s.store.ArticleDir(), ep.ID+".txt"))
		os.RemoveAll(narrate.WorkDir(s.store, ep.ID))
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRetryEpisode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ep, ok := s.store.Get(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if ep.Status != store.StatusFailed {
		http.Error(w, "only failed episodes can be retried", http.StatusConflict)
		return
	}
	feed, ok := s.store.GetFeed(ep.FeedID)
	if !ok {
		s.internalError(w, "find episode feed", store.ErrFeedNotFound)
		return
	}
	ep, err := s.store.Update(id, func(ep *store.Episode) {
		ep.Status = store.StatusQueued
		ep.Error = ""
	})
	if err != nil {
		s.internalError(w, "retry episode", err)
		return
	}
	s.worker.Wake()
	s.writeJSON(w, http.StatusAccepted, s.episodeView(ep, feed.Token))
}

func (s *Server) handleFeed(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !strings.HasSuffix(name, ".xml") {
		http.NotFound(w, r)
		return
	}
	f, ok := s.store.GetFeedByToken(strings.TrimSuffix(name, ".xml"))
	if !ok {
		http.NotFound(w, r)
		return
	}

	base := s.baseURL(r)
	opts := feed.Options{
		Title:       f.Title,
		Description: f.Description,
		Author:      f.Author,
		Email:       f.Email,
		Language:    f.Language,
		Category:    f.Category,
		SiteURL:     base,
		FeedURL:     s.feedURL(r, f),
		Token:       f.Token,
		CoverURL:    s.coverURL(r, f),
		Chapters:    s.feedChapters(f.ID),
		Versions:    s.mediaVersions(f.ID),
	}
	data, err := feed.Build(s.store.ListByFeed(f.ID), opts)
	if err != nil {
		s.internalError(w, "build feed", err)
		return
	}
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(data)
}

// feedChapters reads chapter files so the feed can also list them in show
// notes. Apple Podcasts reads that copy even for private feeds.
func (s *Server) feedChapters(feedID string) map[string][]feed.Chapter {
	out := make(map[string][]feed.Chapter)
	for _, ep := range s.store.ListByFeed(feedID) {
		if ep.ChaptersFile == "" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.store.MediaDir(), ep.ChaptersFile))
		if err != nil {
			s.logger.Warn("read chapters for feed", "id", ep.ID, "error", err)
			continue
		}
		var doc struct {
			Chapters []struct {
				StartTime float64 `json:"startTime"`
				Title     string  `json:"title"`
			} `json:"chapters"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			s.logger.Warn("parse chapters for feed", "id", ep.ID, "error", err)
			continue
		}
		chapters := make([]feed.Chapter, 0, len(doc.Chapters))
		for _, c := range doc.Chapters {
			if c.Title == "" || c.StartTime < 0 {
				continue
			}
			chapters = append(chapters, feed.Chapter{StartTime: c.StartTime, Title: c.Title})
		}
		if len(chapters) > 0 {
			out[ep.ID] = chapters
		}
	}
	return out
}

// mediaVersions changes transcript and chapter URLs when their files change.
// Apple can otherwise keep using a cached copy of an older transcript.
func (s *Server) mediaVersions(feedID string) map[string]string {
	out := make(map[string]string)
	for _, ep := range s.store.ListByFeed(feedID) {
		for _, name := range []string{ep.TranscriptFile, ep.ChaptersFile} {
			if name == "" {
				continue
			}
			info, err := os.Stat(filepath.Join(s.store.MediaDir(), name))
			if err != nil {
				continue
			}
			out[name] = strconv.FormatInt(info.ModTime().UnixNano(), 10)
		}
	}
	return out
}

func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	feed, ok := s.store.GetFeedByToken(r.PathValue("token"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	name := r.PathValue("name")
	if filepath.Base(name) != name {
		http.NotFound(w, r)
		return
	}

	ext := strings.ToLower(filepath.Ext(name))
	ep, ok := s.store.Get(strings.TrimSuffix(name, filepath.Ext(name)))
	if !ok || ep.FeedID != feed.ID || ep.Status != store.StatusReady {
		http.NotFound(w, r)
		return
	}

	contentType := ""
	switch ext {
	case ".mp3":
		if ep.MediaFile != name {
			http.NotFound(w, r)
			return
		}
		contentType = "audio/mpeg"
	case ".vtt":
		if ep.TranscriptFile != name {
			http.NotFound(w, r)
			return
		}
		contentType = "text/vtt; charset=utf-8"
	case ".json":
		if ep.ChaptersFile != name {
			http.NotFound(w, r)
			return
		}
		contentType = "application/json+chapters"
	default:
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	// Podcasting 2.0 players may fetch transcripts and chapters from a web
	// context, so keep media CORS-open like the feed's public assets.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	http.ServeFile(w, r, filepath.Join(s.store.MediaDir(), name))
}

func (s *Server) handleImage(w http.ResponseWriter, r *http.Request) {
	feed, ok := s.store.GetFeedByToken(r.PathValue("token"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	name := r.PathValue("name")
	if filepath.Base(name) != name {
		http.NotFound(w, r)
		return
	}

	if name == defaultArtworkName {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		http.ServeContent(w, r, name, defaultArtworkModTime, bytes.NewReader(s.defaultArtwork))
		return
	}

	ep, isEpisode := s.store.Get(strings.TrimSuffix(name, filepath.Ext(name)))
	allowed := (feed.ImageFile != "" && feed.ImageFile == name) ||
		(isEpisode && ep.FeedID == feed.ID && ep.ImageFile == name)
	if !allowed {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeFile(w, r, filepath.Join(s.store.ImageDir(), name))
}

func (s *Server) feedView(r *http.Request, feed store.Feed) feedView {
	view := feedView{
		ID:           feed.ID,
		Title:        feed.Title,
		Description:  feed.Description,
		FeedURL:      s.feedURL(r, feed),
		ImageURL:     s.imageURL(feed, s.feedImageFile(feed)),
		EpisodeCount: len(s.store.ListByFeed(feed.ID)),
		Narration:    s.feedNarration(feed),
	}
	if feed.ImageFile != "" {
		view.ArtworkURL = view.ImageURL
	}
	return view
}

// feedImageFile picks the feed's own artwork or the bundled square default.
// It never uses a YouTube thumbnail: those are 16:9 and too small for Apple
// Podcasts channel artwork.
func (s *Server) feedImageFile(feed store.Feed) string {
	if feed.ImageFile != "" {
		return feed.ImageFile
	}
	return defaultArtworkName
}

func (s *Server) episodeView(ep store.Episode, token string) episodeView {
	view := episodeView{
		ID:              ep.ID,
		FeedID:          ep.FeedID,
		Kind:            ep.Kind,
		Narration:       ep.Narration,
		SourceURL:       ep.SourceURL,
		Title:           ep.Title,
		Author:          ep.Author,
		DurationSeconds: ep.DurationSeconds,
		Published:       ep.Published,
		Status:          ep.Status,
		Error:           ep.Error,
		SizeBytes:       ep.SizeBytes,
	}
	if p, ok := s.worker.Progress(ep.ID); ok {
		view.Progress = &p
	}
	if token == "" {
		return view
	}
	escapedToken := url.PathEscape(token)
	if ep.Status == store.StatusReady && ep.MediaFile != "" {
		view.MediaURL = "/media/" + escapedToken + "/" + url.PathEscape(ep.MediaFile)
		if ep.TranscriptFile != "" {
			view.TranscriptURL = "/media/" + escapedToken + "/" + url.PathEscape(ep.TranscriptFile)
		}
		if ep.ChaptersFile != "" {
			view.ChaptersURL = "/media/" + escapedToken + "/" + url.PathEscape(ep.ChaptersFile)
		}
	}
	if ep.ImageFile != "" {
		view.ImageURL = "/images/" + escapedToken + "/" + url.PathEscape(ep.ImageFile)
	}
	return view
}

func (s *Server) imageURL(feed store.Feed, name string) string {
	return "/images/" + url.PathEscape(feed.Token) + "/" + url.PathEscape(name)
}

func (s *Server) feedURL(r *http.Request, feed store.Feed) string {
	return s.baseURL(r) + "/feed/" + url.PathEscape(feed.Token) + ".xml"
}

func (s *Server) coverURL(r *http.Request, feed store.Feed) string {
	return s.baseURL(r) + s.imageURL(feed, s.feedImageFile(feed))
}

func (s *Server) baseURL(r *http.Request) string {
	if s.cfg.PublicBaseURL != "" {
		return strings.TrimRight(s.cfg.PublicBaseURL, "/")
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if forwarded := r.Header.Get("X-Forwarded-Proto"); forwarded != "" {
		proto := strings.TrimSpace(strings.Split(forwarded, ",")[0])
		if proto == "http" || proto == "https" {
			scheme = proto
		}
	}
	return scheme + "://" + r.Host
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		s.logger.Error("write JSON response", "error", err)
	}
}

func (s *Server) internalError(w http.ResponseWriter, action string, err error) {
	s.logger.Error(action, "error", err)
	http.Error(w, "internal server error", http.StatusInternalServerError)
}

func mutationGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead &&
			strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("X-PodMaker") != "1" {
			http.Error(w, "missing X-PodMaker header", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; style-src 'self'; script-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func recoverer(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				logger.Error("panic serving request", "method", r.Method, "path", r.URL.Path, "panic", v)
				http.Error(w, "internal server error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}
