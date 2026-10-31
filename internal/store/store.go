// Package store keeps podcast episode metadata in a small, atomically
// rewritten JSON file and owns the data directory layout.
package store

import (
	"crypto/rand"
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

// ErrNotFound is returned when an episode ID does not exist.
var ErrNotFound = errors.New("episode not found")

type Episode struct {
	ID              string    `json:"id"`
	SourceURL       string    `json:"sourceUrl"`
	SourceID        string    `json:"sourceId,omitempty"`
	Title           string    `json:"title"`
	Description     string    `json:"description,omitempty"`
	Author          string    `json:"author,omitempty"`
	DurationSeconds int       `json:"durationSeconds,omitempty"`
	Published       time.Time `json:"published"`
	Status          Status    `json:"status"`
	Error           string    `json:"error,omitempty"`
	MediaFile       string    `json:"mediaFile,omitempty"`
	ImageFile       string    `json:"imageFile,omitempty"`
	SizeBytes       int64     `json:"sizeBytes,omitempty"`
}

type diskState struct {
	Episodes []Episode `json:"episodes"`
}

type Store struct {
	mu       sync.RWMutex
	dir      string
	path     string
	episodes map[string]Episode
}

func Open(dir string) (*Store, error) {
	for _, sub := range []string{"media", "images", "tmp"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return nil, fmt.Errorf("create data dir: %w", err)
		}
	}

	s := &Store{
		dir:      dir,
		path:     filepath.Join(dir, "episodes.json"),
		episodes: make(map[string]Episode),
	}

	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read episodes: %w", err)
	}

	var state diskState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("parse %s: %w", s.path, err)
	}
	for _, ep := range state.Episodes {
		s.episodes[ep.ID] = ep
	}
	return s, nil
}

func (s *Store) Dir() string      { return s.dir }
func (s *Store) MediaDir() string { return filepath.Join(s.dir, "media") }
func (s *Store) ImageDir() string { return filepath.Join(s.dir, "images") }
func (s *Store) TempDir() string  { return filepath.Join(s.dir, "tmp") }

func (s *Store) List() []Episode {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]Episode, 0, len(s.episodes))
	for _, ep := range s.episodes {
		out = append(out, ep)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Published.Equal(out[j].Published) {
			return out[i].ID > out[j].ID
		}
		return out[i].Published.After(out[j].Published)
	})
	return out
}

func (s *Store) Get(id string) (Episode, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ep, ok := s.episodes[id]
	return ep, ok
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

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.episodes[ep.ID]; exists {
		return fmt.Errorf("episode %q already exists", ep.ID)
	}
	next := clone(s.episodes)
	next[ep.ID] = ep
	if err := s.save(next); err != nil {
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

	next := clone(s.episodes)
	next[id] = ep
	if err := s.save(next); err != nil {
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
	next := clone(s.episodes)
	delete(next, id)
	if err := s.save(next); err != nil {
		return Episode{}, err
	}
	s.episodes = next
	return ep, nil
}

// RequeueInterrupted marks jobs left mid-flight by a previous process as
// queued again and returns every episode that now needs processing.
func (s *Store) RequeueInterrupted() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := clone(s.episodes)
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
		if err := s.save(next); err != nil {
			return nil, err
		}
		s.episodes = next
	}
	sort.Strings(ids)
	return ids, nil
}

func (s *Store) save(episodes map[string]Episode) error {
	state := diskState{Episodes: make([]Episode, 0, len(episodes))}
	for _, ep := range episodes {
		state.Episodes = append(state.Episodes, ep)
	}
	sort.Slice(state.Episodes, func(i, j int) bool {
		return state.Episodes[i].ID < state.Episodes[j].ID
	})

	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("encode episodes: %w", err)
	}
	data = append(data, '\n')

	f, err := os.CreateTemp(s.dir, ".episodes-*.json")
	if err != nil {
		return fmt.Errorf("create episodes temp file: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)

	if err := f.Chmod(0o644); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("write episodes: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return fmt.Errorf("replace episodes: %w", err)
	}
	return nil
}

func clone(episodes map[string]Episode) map[string]Episode {
	out := make(map[string]Episode, len(episodes))
	for id, ep := range episodes {
		out[id] = ep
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
