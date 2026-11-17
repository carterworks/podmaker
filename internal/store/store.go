// Package store keeps podcast feeds and episode metadata in small,
// atomically rewritten JSON files and owns the data directory layout.
package store

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

type Status string

const (
	StatusQueued  Status = "queued"
	StatusWorking Status = "working"
	StatusReady   Status = "ready"
	StatusFailed  Status = "failed"
)

// Kind says which pipeline produces an episode's audio.
type Kind string

const (
	KindVideo   Kind = "video"
	KindArticle Kind = "article"
)

// ErrNotFound is returned when an episode ID does not exist.
var ErrNotFound = errors.New("episode not found")

// ErrFeedNotFound is returned when a feed ID does not exist.
var ErrFeedNotFound = errors.New("feed not found")

type Episode struct {
	ID                 string    `json:"id"`
	FeedID             string    `json:"feedId"`
	Kind               Kind      `json:"kind"`
	SourceURL          string    `json:"sourceUrl"`
	SourceID           string    `json:"sourceId,omitempty"`
	Title              string    `json:"title"`
	Description        string    `json:"description,omitempty"`
	Author             string    `json:"author,omitempty"`
	DurationSeconds    int       `json:"durationSeconds,omitempty"`
	Published          time.Time `json:"published"`
	Status             Status    `json:"status"`
	Error              string    `json:"error,omitempty"`
	MediaFile          string    `json:"mediaFile,omitempty"`
	ImageFile          string    `json:"imageFile,omitempty"`
	TranscriptFile     string    `json:"transcriptFile,omitempty"`
	TranscriptLanguage string    `json:"transcriptLanguage,omitempty"`
	ChaptersFile       string    `json:"chaptersFile,omitempty"`
	SizeBytes          int64     `json:"sizeBytes,omitempty"`
	// Narration is resolved when an article is queued so a retry sounds the
	// same even if the feed's defaults change in between.
	Narration *Narration `json:"narration,omitempty"`
}

// Narration selects the speech engine, voice and spoken framing for articles.
type Narration struct {
	Engine string  `json:"engine"`
	Model  string  `json:"model"`
	Voice  string  `json:"voice"`
	Speed  float64 `json:"speed"`
	Intro  string  `json:"intro"`
	Outro  string  `json:"outro"`
}

type Feed struct {
	ID          string    `json:"id"`
	Token       string    `json:"token"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Author      string    `json:"author,omitempty"`
	Email       string    `json:"email,omitempty"`
	Language    string    `json:"language,omitempty"`
	Category    string    `json:"category,omitempty"`
	ImageFile   string    `json:"imageFile,omitempty"`
	Created     time.Time `json:"created"`
	// Narration holds this feed's article defaults; nil means the server's.
	Narration *Narration `json:"narration,omitempty"`
}

type episodesDiskState struct {
	Episodes []Episode `json:"episodes"`
}

type feedsDiskState struct {
	Feeds []Feed `json:"feeds"`
}

type Store struct {
	mu           sync.RWMutex
	dir          string
	episodesPath string
	feedsPath    string
	episodes     map[string]Episode
	feeds        map[string]Feed
}

func Open(dir string) (*Store, error) {
	for _, sub := range []string{"media", "images", "articles", "tmp"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return nil, fmt.Errorf("create data dir: %w", err)
		}
	}

	s := &Store{
		dir:          dir,
		episodesPath: filepath.Join(dir, "episodes.json"),
		feedsPath:    filepath.Join(dir, "feeds.json"),
		episodes:     make(map[string]Episode),
		feeds:        make(map[string]Feed),
	}

	if err := s.loadEpisodes(); err != nil {
		return nil, err
	}
	if err := s.loadFeeds(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) loadEpisodes() error {
	data, err := os.ReadFile(s.episodesPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read episodes: %w", err)
	}
	var state episodesDiskState
	if err := json.Unmarshal(data, &state); err != nil {
		return fmt.Errorf("parse %s: %w", s.episodesPath, err)
	}
	for _, ep := range state.Episodes {
		if ep.Kind == "" {
			ep.Kind = KindVideo
		}
		s.episodes[ep.ID] = ep
	}
	return nil
}

func (s *Store) loadFeeds() error {
	data, err := os.ReadFile(s.feedsPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read feeds: %w", err)
	}
	if err := os.Chmod(s.feedsPath, 0o600); err != nil {
		return fmt.Errorf("secure feeds file: %w", err)
	}
	var state feedsDiskState
	if err := json.Unmarshal(data, &state); err != nil {
		return fmt.Errorf("parse %s: %w", s.feedsPath, err)
	}
	for _, feed := range state.Feeds {
		s.feeds[feed.ID] = feed
	}
	return nil
}

func (s *Store) Dir() string      { return s.dir }
func (s *Store) MediaDir() string { return filepath.Join(s.dir, "media") }
func (s *Store) ImageDir() string { return filepath.Join(s.dir, "images") }
func (s *Store) TempDir() string  { return filepath.Join(s.dir, "tmp") }

// ArticleDir holds pasted article text until its episode is deleted.
func (s *Store) ArticleDir() string { return filepath.Join(s.dir, "articles") }

func (s *Store) List() []Episode {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]Episode, 0, len(s.episodes))
	for _, ep := range s.episodes {
		out = append(out, ep)
	}
	sortEpisodes(out)
	return out
}

func (s *Store) ListByFeed(feedID string) []Episode {
	all := s.List()
	out := make([]Episode, 0, len(all))
	for _, ep := range all {
		if ep.FeedID == feedID {
			out = append(out, ep)
		}
	}
	return out
}

func (s *Store) Get(id string) (Episode, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ep, ok := s.episodes[id]
	return ep, ok
}

// NextQueued returns the queued episode that has waited longest.
func (s *Store) NextQueued() (Episode, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var next Episode
	found := false
	for _, ep := range s.episodes {
		if ep.Status != StatusQueued {
			continue
		}
		if !found || ep.Published.Before(next.Published) ||
			(ep.Published.Equal(next.Published) && ep.ID < next.ID) {
			next, found = ep, true
		}
	}
	return next, found
}

func (s *Store) Add(ep Episode) error {
	if ep.ID == "" {
		return errors.New("episode ID is required")
	}
	if ep.Published.IsZero() {
		ep.Published = time.Now().UTC()
	}
	if ep.Status == "" {
		ep.Status = StatusQueued
	}
	if ep.Kind == "" {
		ep.Kind = KindVideo
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.episodes[ep.ID]; exists {
		return fmt.Errorf("episode %q already exists", ep.ID)
	}
	next := cloneEpisodes(s.episodes)
	next[ep.ID] = ep
	if err := s.saveEpisodes(next); err != nil {
		return err
	}
	s.episodes = next
	return nil
}

func (s *Store) Update(id string, mutate func(*Episode)) (Episode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ep, ok := s.episodes[id]
	if !ok {
		return Episode{}, ErrNotFound
	}
	mutate(&ep)

	next := cloneEpisodes(s.episodes)
	next[id] = ep
	if err := s.saveEpisodes(next); err != nil {
		return Episode{}, err
	}
	s.episodes = next
	return ep, nil
}

func (s *Store) Delete(id string) (Episode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ep, ok := s.episodes[id]
	if !ok {
		return Episode{}, ErrNotFound
	}
	next := cloneEpisodes(s.episodes)
	delete(next, id)
	if err := s.saveEpisodes(next); err != nil {
		return Episode{}, err
	}
	s.episodes = next
	return ep, nil
}

func (s *Store) ListFeeds() []Feed {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]Feed, 0, len(s.feeds))
	for _, feed := range s.feeds {
		out = append(out, feed)
	}
	sortFeeds(out)
	return out
}

func (s *Store) GetFeed(id string) (Feed, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	feed, ok := s.feeds[id]
	return feed, ok
}

func (s *Store) GetFeedByToken(token string) (Feed, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, feed := range s.feeds {
		if feed.Token == token {
			return feed, true
		}
	}
	return Feed{}, false
}

// AddFeed creates a feed, generating an ID, URL token, and creation time when
// they are not supplied.
func (s *Store) AddFeed(feed Feed) (Feed, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	initialized, err := s.initFeed(feed)
	if err != nil {
		return Feed{}, err
	}
	if _, exists := s.feeds[initialized.ID]; exists {
		return Feed{}, fmt.Errorf("feed %q already exists", initialized.ID)
	}
	next := cloneFeeds(s.feeds)
	next[initialized.ID] = initialized
	if err := s.saveFeeds(next); err != nil {
		return Feed{}, err
	}
	s.feeds = next
	return initialized, nil
}

func (s *Store) UpdateFeed(id string, mutate func(*Feed)) (Feed, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	feed, ok := s.feeds[id]
	if !ok {
		return Feed{}, ErrFeedNotFound
	}
	mutate(&feed)

	next := cloneFeeds(s.feeds)
	next[id] = feed
	if err := s.saveFeeds(next); err != nil {
		return Feed{}, err
	}
	s.feeds = next
	return feed, nil
}

// EnsureDefaultFeed creates the first feed when none exist and moves episodes
// from the single-feed format onto it.
func (s *Store) EnsureDefaultFeed(seed Feed) (Feed, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.feeds) == 0 {
		feed, err := s.initFeed(seed)
		if err != nil {
			return Feed{}, err
		}
		nextFeeds := cloneFeeds(s.feeds)
		nextFeeds[feed.ID] = feed
		if err := s.saveFeeds(nextFeeds); err != nil {
			return Feed{}, err
		}
		s.feeds = nextFeeds
	}

	def, ok := s.defaultFeedLocked()
	if !ok {
		return Feed{}, errors.New("no default feed")
	}

	nextEpisodes := cloneEpisodes(s.episodes)
	changed := false
	for id, ep := range nextEpisodes {
		if ep.FeedID == "" {
			ep.FeedID = def.ID
			nextEpisodes[id] = ep
			changed = true
		}
	}
	if changed {
		if err := s.saveEpisodes(nextEpisodes); err != nil {
			return Feed{}, err
		}
		s.episodes = nextEpisodes
	}
	return def, nil
}

func (s *Store) initFeed(feed Feed) (Feed, error) {
	if feed.ID == "" {
		id, err := NewID()
		if err != nil {
			return Feed{}, fmt.Errorf("generate feed ID: %w", err)
		}
		feed.ID = id
	}
	if feed.Token == "" {
		for attempt := 0; ; attempt++ {
			token, err := newToken()
			if err != nil {
				return Feed{}, err
			}
			if _, exists := s.feedByTokenLocked(token); !exists {
				feed.Token = token
				break
			}
			if attempt == 4 {
				return Feed{}, errors.New("could not generate a unique feed token")
			}
		}
	} else if _, exists := s.feedByTokenLocked(feed.Token); exists {
		return Feed{}, errors.New("feed token already exists")
	}
	if feed.Created.IsZero() {
		feed.Created = time.Now().UTC()
	}
	return feed, nil
}

func (s *Store) feedByTokenLocked(token string) (Feed, bool) {
	for _, feed := range s.feeds {
		if feed.Token == token {
			return feed, true
		}
	}
	return Feed{}, false
}

func (s *Store) defaultFeedLocked() (Feed, bool) {
	feeds := make([]Feed, 0, len(s.feeds))
	for _, feed := range s.feeds {
		feeds = append(feeds, feed)
	}
	sortFeeds(feeds)
	if len(feeds) == 0 {
		return Feed{}, false
	}
	return feeds[0], true
}

// RequeueInterrupted marks jobs left mid-flight by a previous process as
// queued again and returns every episode that now needs processing.
func (s *Store) RequeueInterrupted() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := cloneEpisodes(s.episodes)
	var ids []string
	changed := false
	for id, ep := range next {
		if ep.Status == StatusWorking {
			ep.Status = StatusQueued
			ep.Error = ""
			next[id] = ep
			changed = true
		}
		if ep.Status == StatusQueued {
			ids = append(ids, id)
		}
	}
	if changed {
		if err := s.saveEpisodes(next); err != nil {
			return nil, err
		}
		s.episodes = next
	}
	sort.Strings(ids)
	return ids, nil
}

func (s *Store) saveEpisodes(episodes map[string]Episode) error {
	state := episodesDiskState{Episodes: make([]Episode, 0, len(episodes))}
	for _, ep := range episodes {
		state.Episodes = append(state.Episodes, ep)
	}
	sort.Slice(state.Episodes, func(i, j int) bool {
		return state.Episodes[i].ID < state.Episodes[j].ID
	})
	return s.writeJSON(s.episodesPath, ".episodes-*.json", 0o644, state)
}

func (s *Store) saveFeeds(feeds map[string]Feed) error {
	state := feedsDiskState{Feeds: make([]Feed, 0, len(feeds))}
	for _, feed := range feeds {
		state.Feeds = append(state.Feeds, feed)
	}
	sort.Slice(state.Feeds, func(i, j int) bool {
		return state.Feeds[i].ID < state.Feeds[j].ID
	})
	return s.writeJSON(s.feedsPath, ".feeds-*.json", 0o600, state)
}

func (s *Store) writeJSON(path, pattern string, mode os.FileMode, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encode data: %w", err)
	}
	data = append(data, '\n')

	f, err := os.CreateTemp(s.dir, pattern)
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)

	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("replace file: %w", err)
	}
	return nil
}

func sortEpisodes(episodes []Episode) {
	sort.Slice(episodes, func(i, j int) bool {
		if episodes[i].Published.Equal(episodes[j].Published) {
			return episodes[i].ID > episodes[j].ID
		}
		return episodes[i].Published.After(episodes[j].Published)
	})
}

func sortFeeds(feeds []Feed) {
	sort.Slice(feeds, func(i, j int) bool {
		if feeds[i].Created.Equal(feeds[j].Created) {
			return feeds[i].ID < feeds[j].ID
		}
		return feeds[i].Created.Before(feeds[j].Created)
	})
}

func cloneEpisodes(episodes map[string]Episode) map[string]Episode {
	out := make(map[string]Episode, len(episodes))
	for id, ep := range episodes {
		out[id] = ep
	}
	return out
}

func cloneFeeds(feeds map[string]Feed) map[string]Feed {
	out := make(map[string]Feed, len(feeds))
	for id, feed := range feeds {
		out[id] = feed
	}
	return out
}

// NewID returns a short random identifier suitable for URLs and file names.
func NewID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func newToken() (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate feed token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}
