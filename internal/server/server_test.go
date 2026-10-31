package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/carterworks/podmaker/internal/download"
	"github.com/carterworks/podmaker/internal/store"
)

const testToken = "testtoken"

func newTestServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	worker := download.New(st, "/nonexistent/yt-dlp", logger)
	s, err := New(Config{
		Title:         "Test Podcast",
		Description:   "Testing things",
		Author:        "Carter",
		Email:         "carter@example.com",
		Language:      "en-us",
		Category:      "Technology",
		Token:         testToken,
		PublicBaseURL: "https://pod.example.com",
	}, st, worker, logger)
	if err != nil {
		t.Fatal(err)
	}
	return s, st
}

func serve(t *testing.T, s *Server, method, target string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, body)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	return rr
}

func addReadyEpisode(t *testing.T, st *store.Store) store.Episode {
	t.Helper()
	ep := store.Episode{
		ID:              "abc",
		SourceURL:       "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		SourceID:        "dQw4w9WgXcQ",
		Title:           "A ready episode",
		Description:     "Listen to this",
		Author:          "Channel",
		DurationSeconds: 61,
		Published:       time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC),
		Status:          store.StatusReady,
		MediaFile:       "abc.mp3",
		ImageFile:       "abc.jpg",
		SizeBytes:       5,
	}
	if err := st.Add(ep); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.MediaDir(), "abc.mp3"), []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.ImageDir(), "abc.jpg"), []byte("image"), 0o644); err != nil {
		t.Fatal(err)
	}
	return ep
}

func TestState(t *testing.T) {
	s, _ := newTestServer(t)
	rr := serve(t, s, "GET", "/api/state", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	var state stateResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &state); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if state.Title != "Test Podcast" {
		t.Fatalf("title = %q", state.Title)
	}
	if state.FeedURL != "https://pod.example.com/feed/"+testToken+".xml" {
		t.Fatalf("feed URL = %q", state.FeedURL)
	}
	if len(state.Episodes) != 0 {
		t.Fatalf("expected no episodes")
	}
}

func TestAddEpisode(t *testing.T) {
	s, st := newTestServer(t)

	rr := serve(t, s, "POST", "/api/episodes", strings.NewReader(`{"url":"https://youtu.be/dQw4w9WgXcQ?si=abc"}`))
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
	episodes := st.List()
	if len(episodes) != 1 {
		t.Fatalf("expected 1 episode, got %d", len(episodes))
	}
	if episodes[0].SourceURL != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Fatalf("not canonical: %q", episodes[0].SourceURL)
	}
	if episodes[0].Status != store.StatusQueued {
		t.Fatalf("status = %q", episodes[0].Status)
	}

	rr = serve(t, s, "POST", "/api/episodes", strings.NewReader(`{"url":"https://www.youtube.com/watch?v=dQw4w9WgXcQ"}`))
	if rr.Code != http.StatusConflict {
		t.Fatalf("duplicate status = %d", rr.Code)
	}

	rr = serve(t, s, "POST", "/api/episodes", strings.NewReader(`{"url":"not a url"}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid status = %d", rr.Code)
	}

	req := httptest.NewRequest("POST", "/api/episodes", strings.NewReader(`{"url":"https://youtu.be/dQw4w9WgXcQ"}`))
	req.Header.Set("Content-Type", "text/plain")
	plain := httptest.NewRecorder()
	s.Handler().ServeHTTP(plain, req)
	if plain.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("plain-text POST status = %d", plain.Code)
	}
}

func TestFeed(t *testing.T) {
	s, st := newTestServer(t)
	addReadyEpisode(t, st)

	rr := serve(t, s, "GET", "/feed/"+testToken+".xml", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
	if got := rr.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/rss+xml") {
		t.Fatalf("content type = %q", got)
	}
	body := rr.Body.String()
	for _, want := range []string{
		"<title>Test Podcast</title>",
		"<title>A ready episode</title>",
		"https://pod.example.com/media/" + testToken + "/abc.mp3",
		"https://pod.example.com/images/" + testToken + "/abc.jpg",
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("feed missing %q:\n%s", want, body)
		}
	}

	if rr := serve(t, s, "GET", "/feed/wrong.xml", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("wrong token status = %d", rr.Code)
	}
}

func TestMedia(t *testing.T) {
	s, st := newTestServer(t)
	addReadyEpisode(t, st)

	rr := serve(t, s, "GET", "/media/"+testToken+"/abc.mp3", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if rr.Body.String() != "audio" {
		t.Fatalf("body = %q", rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "audio/mpeg" {
		t.Fatalf("content type = %q", got)
	}
	if rr := serve(t, s, "GET", "/media/wrongtoken/abc.mp3", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("wrong token status = %d", rr.Code)
	}
	if rr := serve(t, s, "GET", "/media/"+testToken+"/nope.mp3", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("missing episode status = %d", rr.Code)
	}
}

func TestDeleteRemovesFiles(t *testing.T) {
	s, st := newTestServer(t)
	addReadyEpisode(t, st)

	rr := serve(t, s, "DELETE", "/api/episodes/abc", nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d", rr.Code)
	}
	if _, ok := st.Get("abc"); ok {
		t.Fatal("episode still in store")
	}
	for _, path := range []string{
		filepath.Join(st.MediaDir(), "abc.mp3"),
		filepath.Join(st.ImageDir(), "abc.jpg"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed, err = %v", path, err)
		}
	}
	if rr := serve(t, s, "DELETE", "/api/episodes/abc", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("second delete status = %d", rr.Code)
	}
}

func TestRetry(t *testing.T) {
	s, st := newTestServer(t)
	if err := st.Add(store.Episode{ID: "bad", SourceURL: "https://example.com/v", Status: store.StatusFailed, Error: "nope"}); err != nil {
		t.Fatal(err)
	}
	rr := serve(t, s, "POST", "/api/episodes/bad/retry", nil)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
	ep, _ := st.Get("bad")
	if ep.Status != store.StatusQueued || ep.Error != "" {
		t.Fatalf("unexpected episode: %+v", ep)
	}
	if rr := serve(t, s, "POST", "/api/episodes/bad/retry", nil); rr.Code != http.StatusConflict {
		t.Fatalf("queued retry status = %d", rr.Code)
	}
}

func TestBaseURL(t *testing.T) {
	s, _ := newTestServer(t)
	if got := s.baseURL(httptest.NewRequest("GET", "http://internal:8080/x", nil)); got != "https://pod.example.com" {
		t.Fatalf("configured base = %q", got)
	}

	s.cfg.PublicBaseURL = ""
	req := httptest.NewRequest("GET", "http://internal:8080/x", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	if got := s.baseURL(req); got != "https://internal:8080" {
		t.Fatalf("forwarded base = %q", got)
	}
}

func TestIndexAndHealth(t *testing.T) {
	s, _ := newTestServer(t)
	rr := serve(t, s, "GET", "/", nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "PodMaker") {
		t.Fatalf("index status = %d, body = %s", rr.Code, rr.Body)
	}
	if rr := serve(t, s, "GET", "/healthz", nil); rr.Code != http.StatusOK {
		t.Fatalf("health status = %d", rr.Code)
	}
}

func TestAssets(t *testing.T) {
	s, _ := newTestServer(t)
	for path, snippet := range map[string]string{
		"/assets/styles.css":  "--accent",
		"/assets/app.js":      "statusLabels",
		"/assets/favicon.svg": "<svg",
	} {
		rr := serve(t, s, "GET", path, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s status = %d", path, rr.Code)
		}
		if !strings.Contains(rr.Body.String(), snippet) {
			t.Fatalf("%s missing %q", path, snippet)
		}
		if rr.Header().Get("Content-Type") == "" {
			t.Fatalf("%s has no content type", path)
		}
	}
	if rr := serve(t, s, "GET", "/assets/missing.js", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("missing asset status = %d", rr.Code)
	}
}
