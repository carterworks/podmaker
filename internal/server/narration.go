package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/carterworks/podmaker/internal/article"
	"github.com/carterworks/podmaker/internal/download"
	"github.com/carterworks/podmaker/internal/narrate"
	"github.com/carterworks/podmaker/internal/store"
	"github.com/carterworks/podmaker/internal/tts"
)

const (
	maxEpisodeBody   = 2 << 20
	maxArticleRunes  = 500_000
	maxTemplateRunes = 1000
	minSpeed         = 0.5
	maxSpeed         = 2.0
	catalogTTL       = time.Hour
	previewText      = "Hi there. This is how your articles will sound, read at this speed."
)

var errNoEngine = errors.New("article narration is off; set TTS_LOCAL_URL to a speech server such as Kokoro-FastAPI")

var narrationFields = []string{
	"narrationEngine", "narrationModel", "narrationVoice",
	"narrationSpeed", "narrationIntro", "narrationOutro",
}

type engineView struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	DefaultModel string `json:"defaultModel"`
	DefaultVoice string `json:"defaultVoice"`
	Concurrency  int    `json:"concurrency"`
}

type narrationOverride struct {
	Engine string  `json:"engine"`
	Model  string  `json:"model"`
	Voice  string  `json:"voice"`
	Speed  float64 `json:"speed"`
}

func (s *Server) handleAddEpisode(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "content type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxEpisodeBody)
	var req struct {
		Kind      store.Kind         `json:"kind"`
		URL       string             `json:"url"`
		Text      *string            `json:"text"`
		Title     string             `json:"title"`
		FeedID    string             `json:"feedId"`
		Narration *narrationOverride `json:"narration"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}

	feed, ok := s.chooseFeed(req.FeedID)
	if !ok {
		http.Error(w, "feed not found", http.StatusBadRequest)
		return
	}
	kind := req.Kind
	switch {
	case req.Text != nil:
		kind = store.KindArticle
	case kind == "":
		// Clients written before articles existed only send video links.
		kind = store.KindVideo
	case kind != store.KindVideo && kind != store.KindArticle:
		http.Error(w, "kind must be video or article", http.StatusBadRequest)
		return
	}

	id, err := store.NewID()
	if err != nil {
		s.internalError(w, "generate episode ID", err)
		return
	}
	ep := store.Episode{
		ID:        id,
		FeedID:    feed.ID,
		Kind:      kind,
		Published: time.Now().UTC(),
		Status:    store.StatusQueued,
	}

	if kind == store.KindVideo {
		ep.SourceURL, err = download.CanonicalURL(req.URL)
	} else {
		ep.Narration, err = s.resolveNarration(feed, req.Narration)
		if err == nil && req.Text != nil {
			ep.Title, err = pastedTitle(req.Title, *req.Text)
		} else if err == nil {
			ep.SourceURL, err = canonicalArticleURL(req.URL)
		}
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if ep.SourceURL != "" {
		for _, existing := range s.store.ListByFeed(feed.ID) {
			if existing.SourceURL == ep.SourceURL && existing.Status != store.StatusFailed {
				http.Error(w, "that link is already in this feed", http.StatusConflict)
				return
			}
		}
	}
	if req.Text != nil {
		path := filepath.Join(s.store.ArticleDir(), id+".txt")
		if err := os.WriteFile(path, []byte(*req.Text), 0o644); err != nil {
			s.internalError(w, "save pasted text", err)
			return
		}
	}
	if err := s.store.Add(ep); err != nil {
		os.Remove(filepath.Join(s.store.ArticleDir(), id+".txt"))
		s.internalError(w, "save episode", err)
		return
	}
	s.worker.Wake()
	s.logger.Info("episode queued", "id", id, "feed_id", feed.ID, "kind", kind)
	s.writeJSON(w, http.StatusAccepted, s.episodeView(ep, feed.Token))
}

// pastedTitle names pasted text up front so the library shows it while the
// article waits its turn.
func pastedTitle(title, text string) (string, error) {
	title = strings.TrimSpace(title)
	if utf8.RuneCountInString(title) > 200 {
		return "", errors.New("title is too long")
	}
	if utf8.RuneCountInString(text) > maxArticleRunes {
		return "", errors.New("text is too long; paste at most 500,000 characters")
	}
	a := article.FromText(title, text)
	if len(a.Blocks) == 0 {
		return "", errors.New("there is no text to read aloud")
	}
	return a.Title, nil
}

var trackingParams = []string{"fbclid", "gclid", "dclid", "msclkid", "mc_cid", "mc_eid", "igshid", "ref_src"}

// canonicalArticleURL validates a page link and drops fragments and
// tracking parameters, so one article is not added twice under two links.
func canonicalArticleURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("enter an http:// or https:// link")
	}
	if u.User != nil {
		return "", errors.New("URLs with credentials are not supported")
	}
	u.Fragment = ""
	query := u.Query()
	for key := range query {
		lower := strings.ToLower(key)
		if strings.HasPrefix(lower, "utm_") {
			query.Del(key)
		}
	}
	for _, key := range trackingParams {
		query.Del(key)
	}
	u.RawQuery = query.Encode()
	return u.String(), nil
}

func (s *Server) engineViews() []engineView {
	views := make([]engineView, 0, len(s.cfg.Engines))
	for _, e := range s.cfg.Engines {
		info := e.Info()
		views = append(views, engineView{ID: info.ID, Name: info.Name, DefaultModel: info.DefaultModel, DefaultVoice: info.DefaultVoice, Concurrency: info.Concurrency})
	}
	return views
}

// defaultNarration is what a feed uses until its narration is edited: the
// first configured engine with its default model and voice.
func (s *Server) defaultNarration() store.Narration {
	n := store.Narration{Speed: 1, Intro: narrate.DefaultIntro, Outro: narrate.DefaultOutro}
	if len(s.cfg.Engines) > 0 {
		e := s.cfg.Engines[0].Info()
		n.Engine, n.Model, n.Voice = e.ID, e.DefaultModel, e.DefaultVoice
	}
	return n
}

// feedNarration resolves a feed's settings. When the engine it names is no
// longer configured, the feed keeps its speed and templates but switches to
// the default engine instead of failing every article.
func (s *Server) feedNarration(f store.Feed) store.Narration {
	def := s.defaultNarration()
	if f.Narration == nil {
		return def
	}
	n := *f.Narration
	if _, ok := s.engines[n.Engine]; !ok {
		n.Engine, n.Model, n.Voice = def.Engine, def.Model, def.Voice
	}
	return n
}

func (s *Server) resolveNarration(feed store.Feed, override *narrationOverride) (*store.Narration, error) {
	n := s.feedNarration(feed)
	if override != nil {
		if override.Engine != "" && override.Engine != n.Engine {
			e, ok := s.engines[override.Engine]
			if !ok {
				return nil, fmt.Errorf("speech engine %q is not configured", override.Engine)
			}
			info := e.Info()
			n.Engine, n.Model, n.Voice = info.ID, info.DefaultModel, info.DefaultVoice
		}
		if override.Model != "" {
			n.Model = override.Model
		}
		if override.Voice != "" {
			n.Voice = override.Voice
		}
		if override.Speed != 0 {
			n.Speed = override.Speed
		}
	}
	if err := s.validateNarration(n); err != nil {
		return nil, err
	}
	return &n, nil
}

// applyNarrationForm overlays the narration fields a feed form sent. It
// returns nil when the form sent none.
func (s *Server) applyNarrationForm(base store.Narration, fields map[string]string) (*store.Narration, error) {
	if len(fields) == 0 {
		return nil, nil
	}
	n := base
	if engine, ok := fields["narrationEngine"]; ok && engine != n.Engine {
		e, known := s.engines[engine]
		if !known {
			return nil, fmt.Errorf("speech engine %q is not configured", engine)
		}
		info := e.Info()
		n.Engine, n.Model, n.Voice = info.ID, info.DefaultModel, info.DefaultVoice
	}
	if v, ok := fields["narrationModel"]; ok && strings.TrimSpace(v) != "" {
		n.Model = strings.TrimSpace(v)
	}
	if v, ok := fields["narrationVoice"]; ok && strings.TrimSpace(v) != "" {
		n.Voice = strings.TrimSpace(v)
	}
	if v, ok := fields["narrationSpeed"]; ok {
		speed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return nil, errors.New("speed must be a number")
		}
		n.Speed = speed
	}
	if v, ok := fields["narrationIntro"]; ok {
		n.Intro = strings.TrimSpace(v)
	}
	if v, ok := fields["narrationOutro"]; ok {
		n.Outro = strings.TrimSpace(v)
	}
	if err := s.validateNarration(n); err != nil {
		return nil, err
	}
	return &n, nil
}

func (s *Server) validateNarration(n store.Narration) error {
	if len(s.engines) == 0 {
		return errNoEngine
	}
	if _, ok := s.engines[n.Engine]; !ok {
		return fmt.Errorf("speech engine %q is not configured", n.Engine)
	}
	if n.Speed < minSpeed || n.Speed > maxSpeed {
		return fmt.Errorf("speed must be between %.1f× and %.1f×", minSpeed, maxSpeed)
	}
	for name, value := range map[string]string{"model": n.Model, "voice": n.Voice} {
		if strings.TrimSpace(value) == "" || utf8.RuneCountInString(value) > 200 {
			return fmt.Errorf("choose a %s", name)
		}
	}
	if utf8.RuneCountInString(n.Intro) > maxTemplateRunes || utf8.RuneCountInString(n.Outro) > maxTemplateRunes {
		return errors.New("intro and outro must be 1,000 characters or fewer")
	}
	return nil
}

// catalog caches engine model lists; OpenRouter's changes rarely and voice
// pickers ask for it every time a dialog opens.
type catalog struct {
	mu      sync.Mutex
	entries map[string]catalogEntry
}

type catalogEntry struct {
	models  []tts.Model
	fetched time.Time
}

func (s *Server) handleEngineModels(w http.ResponseWriter, r *http.Request) {
	engine, ok := s.engines[r.PathValue("id")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	id := engine.Info().ID
	s.catalog.mu.Lock()
	entry, cached := s.catalog.entries[id]
	s.catalog.mu.Unlock()
	if !cached || time.Since(entry.fetched) > catalogTTL {
		models, err := engine.Models(r.Context())
		if err != nil {
			s.logger.Warn("list speech models", "engine", id, "error", err)
			http.Error(w, "couldn't list voices: "+err.Error(), http.StatusBadGateway)
			return
		}
		entry = catalogEntry{models: models, fetched: time.Now()}
		s.catalog.mu.Lock()
		if s.catalog.entries == nil {
			s.catalog.entries = make(map[string]catalogEntry)
		}
		s.catalog.entries[id] = entry
		s.catalog.mu.Unlock()
	}
	s.writeJSON(w, http.StatusOK, entry.models)
}

// previewCache keeps recent voice samples so flicking between voices in the
// settings dialog does not pay for the same sample twice.
type previewCache struct {
	mu      sync.Mutex
	samples map[string][]byte
}

const maxPreviews = 64

func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var req narrationOverride
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	engine, ok := s.engines[req.Engine]
	if !ok {
		http.Error(w, "unknown speech engine", http.StatusBadRequest)
		return
	}
	info := engine.Info()
	if req.Model == "" {
		req.Model = info.DefaultModel
	}
	if req.Speed == 0 {
		req.Speed = 1
	}
	if req.Voice == "" || req.Speed < minSpeed || req.Speed > maxSpeed {
		http.Error(w, "choose a voice and a speed between 0.5× and 2×", http.StatusBadRequest)
		return
	}

	key := strings.Join([]string{info.ID, req.Model, req.Voice, strconv.FormatFloat(req.Speed, 'f', -1, 64)}, "\x00")
	s.previews.mu.Lock()
	wav, cached := s.previews.samples[key]
	s.previews.mu.Unlock()
	if !cached {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		pcm, err := engine.Synthesize(ctx, tts.Request{Model: req.Model, Voice: req.Voice, Input: previewText, Speed: req.Speed})
		if err != nil {
			s.logger.Warn("voice preview", "engine", info.ID, "error", err)
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		wav = tts.WAV(pcm)
		s.previews.mu.Lock()
		if s.previews.samples == nil || len(s.previews.samples) >= maxPreviews {
			s.previews.samples = make(map[string][]byte)
		}
		s.previews.samples[key] = wav
		s.previews.mu.Unlock()
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Write(wav)
}
