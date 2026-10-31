// Package server exposes the control panel, private feed, and audio files.
package server

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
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

	"github.com/carterworks/podmaker/internal/download"
	"github.com/carterworks/podmaker/internal/feed"
	"github.com/carterworks/podmaker/internal/store"
)

//go:embed web
var webAssets embed.FS

type Config struct {
	Title         string
	Description   string
	Author        string
	Email         string
	Language      string
	Category      string
	Token         string
	PublicBaseURL string
}

type Server struct {
	cfg    Config
	store  *store.Store
	worker *download.Worker
	logger *slog.Logger
	web    fs.FS
	mux    *http.ServeMux
}

type episodeView struct {
	ID              string       `json:"id"`
	SourceURL       string       `json:"sourceUrl"`
	Title           string       `json:"title"`
	Author          string       `json:"author,omitempty"`
	DurationSeconds int          `json:"durationSeconds"`
	Published       time.Time    `json:"published"`
	Status          store.Status `json:"status"`
	Error           string       `json:"error,omitempty"`
	SizeBytes       int64        `json:"sizeBytes"`
	MediaURL        string       `json:"mediaUrl,omitempty"`
	ImageURL        string       `json:"imageUrl,omitempty"`
}

type stateResponse struct {
	Title       string        `json:"title"`
	Description string        `json:"description"`
	Author      string        `json:"author"`
	FeedURL     string        `json:"feedUrl"`
	Episodes    []episodeView `json:"episodes"`
}

func New(cfg Config, st *store.Store, worker *download.Worker, logger *slog.Logger) (*Server, error) {
	sub, err := fs.Sub(webAssets, "web")
	if err != nil {
		return nil, fmt.Errorf("load web assets: %w", err)
	}
	s := &Server{
		cfg:    cfg,
		store:  st,
		worker: worker,
		logger: logger,
		web:    sub,
		mux:    http.NewServeMux(),
	}

	s.mux.HandleFunc("GET /{$}", s.handleIndex)
	s.mux.HandleFunc("GET /assets/{name}", s.handleAsset)
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, "ok")
	})
	s.mux.HandleFunc("GET /api/state", s.handleState)
	s.mux.HandleFunc("POST /api/episodes", s.handleAddEpisode)
	s.mux.HandleFunc("DELETE /api/episodes/{id}", s.handleDeleteEpisode)
	s.mux.HandleFunc("POST /api/episodes/{id}/retry", s.handleRetryEpisode)
	s.mux.HandleFunc("GET /feed/{name}", s.handleFeed)
	s.mux.HandleFunc("GET /media/{token}/{name}", s.handleMedia)
	s.mux.HandleFunc("GET /images/{token}/{name}", s.handleImage)

	return s, nil
}

func (s *Server) Handler() http.Handler {
	return recoverer(s.logger, securityHeaders(s.mux))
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
	s.writeState(w, r)
}

func (s *Server) handleAddEpisode(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "content type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var req struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	canonical, err := download.CanonicalURL(req.URL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	for _, ep := range s.store.List() {
		if ep.SourceURL == canonical && ep.Status != store.StatusFailed {
			http.Error(w, "that video is already in your feed", http.StatusConflict)
			return
		}
	}

	id, err := store.NewID()
	if err != nil {
		s.internalError(w, "generate episode ID", err)
		return
	}
	ep := store.Episode{
		ID:        id,
		SourceURL: canonical,
		Published: time.Now().UTC(),
		Status:    store.StatusQueued,
	}
	if err := s.store.Add(ep); err != nil {
		s.internalError(w, "save episode", err)
		return
	}
	s.worker.Enqueue(id)
	s.logger.Info("episode queued", "id", id, "url", canonical)
	s.writeJSON(w, http.StatusAccepted, s.view(r, ep))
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
	if ep.ImageFile != "" {
		os.Remove(filepath.Join(s.store.ImageDir(), ep.ImageFile))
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
	ep, err := s.store.Update(id, func(ep *store.Episode) {
		ep.Status = store.StatusQueued
		ep.Error = ""
	})
	if err != nil {
		s.internalError(w, "retry episode", err)
		return
	}
	s.worker.Enqueue(id)
	s.writeJSON(w, http.StatusAccepted, s.view(r, ep))
}

func (s *Server) handleFeed(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("name") != s.cfg.Token+".xml" {
		http.NotFound(w, r)
		return
	}
	base := s.baseURL(r)
	opts := feed.Options{
		Title:       s.cfg.Title,
		Description: s.cfg.Description,
		Author:      s.cfg.Author,
		Email:       s.cfg.Email,
		Language:    s.cfg.Language,
		Category:    s.cfg.Category,
		SiteURL:     base,
		FeedURL:     base + "/feed/" + url.PathEscape(s.cfg.Token) + ".xml",
		Token:       s.cfg.Token,
		CoverURL:    s.coverURL(r),
	}
	data, err := feed.Build(s.store.List(), opts)
	if err != nil {
		s.internalError(w, "build feed", err)
		return
	}
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(data)
}

func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("token") != s.cfg.Token {
		http.NotFound(w, r)
		return
	}
	name := r.PathValue("name")
	if filepath.Base(name) != name || !strings.HasSuffix(strings.ToLower(name), ".mp3") {
		http.NotFound(w, r)
		return
	}
	ep, ok := s.store.Get(strings.TrimSuffix(name, filepath.Ext(name)))
	if !ok || ep.Status != store.StatusReady || ep.MediaFile != name {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeFile(w, r, filepath.Join(s.store.MediaDir(), name))
}

func (s *Server) handleImage(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("token") != s.cfg.Token {
		http.NotFound(w, r)
		return
	}
	name := r.PathValue("name")
	if filepath.Base(name) != name {
		http.NotFound(w, r)
		return
	}
	ep, ok := s.store.Get(strings.TrimSuffix(name, filepath.Ext(name)))
	if !ok || ep.ImageFile != name {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeFile(w, r, filepath.Join(s.store.ImageDir(), name))
}

func (s *Server) writeState(w http.ResponseWriter, r *http.Request) {
	episodes := s.store.List()
	views := make([]episodeView, 0, len(episodes))
	for _, ep := range episodes {
		views = append(views, s.view(r, ep))
	}
	s.writeJSON(w, http.StatusOK, stateResponse{
		Title:       s.cfg.Title,
		Description: s.cfg.Description,
		Author:      s.cfg.Author,
		FeedURL:     s.feedURL(r),
		Episodes:    views,
	})
}

func (s *Server) view(r *http.Request, ep store.Episode) episodeView {
	v := episodeView{
		ID:              ep.ID,
		SourceURL:       ep.SourceURL,
		Title:           ep.Title,
		Author:          ep.Author,
		DurationSeconds: ep.DurationSeconds,
		Published:       ep.Published,
		Status:          ep.Status,
		Error:           ep.Error,
		SizeBytes:       ep.SizeBytes,
	}
	token := url.PathEscape(s.cfg.Token)
	if ep.Status == store.StatusReady && ep.MediaFile != "" {
		v.MediaURL = "/media/" + token + "/" + url.PathEscape(ep.MediaFile)
	}
	if ep.ImageFile != "" {
		v.ImageURL = "/images/" + token + "/" + url.PathEscape(ep.ImageFile)
	}
	return v
}

func (s *Server) feedURL(r *http.Request) string {
	return s.baseURL(r) + "/feed/" + url.PathEscape(s.cfg.Token) + ".xml"
}

func (s *Server) coverURL(r *http.Request) string {
	for _, ep := range s.store.List() {
		if ep.Status == store.StatusReady && ep.ImageFile != "" {
			return s.baseURL(r) + "/images/" + url.PathEscape(s.cfg.Token) + "/" + url.PathEscape(ep.ImageFile)
		}
	}
	return ""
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

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data:; media-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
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
