package server

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/carterworks/podmaker/internal/jobs"
	"github.com/carterworks/podmaker/internal/store"
	"github.com/carterworks/podmaker/internal/tts"
)

const testToken = "testtoken"

func newTestServer(t *testing.T) (*Server, *store.Store, store.Feed) {
	t.Helper()
	return newTestServerWith(t)
}

func newTestServerWith(t *testing.T, engines ...tts.Engine) (*Server, *store.Store, store.Feed) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	feed, err := st.EnsureDefaultFeed(store.Feed{
		Token:       testToken,
		Title:       "Test Podcast",
		Description: "Testing things",
		Author:      "Carter",
		Email:       "carter@example.com",
		Language:    "en-us",
		Category:    "Technology",
	})
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	worker := jobs.New(st, logger, nil)
	s, err := New(Config{
		Author:        "Carter",
		Email:         "carter@example.com",
		Language:      "en-us",
		Category:      "Technology",
		PublicBaseURL: "https://pod.example.com",
		Engines:       engines,
	}, st, worker, logger)
	if err != nil {
		t.Fatal(err)
	}
	return s, st, feed
}

func serve(t *testing.T, s *Server, method, target string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	return serveAs(t, s, method, target, body, "application/json")
}

func serveAs(t *testing.T, s *Server, method, target string, body io.Reader, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, body)
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("X-PodMaker", "1")
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	return rr
}

func multipartForm(t *testing.T, fields map[string]string, artwork []byte) (io.Reader, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for key, value := range fields {
		if err := w.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	if artwork != nil {
		part, err := w.CreateFormFile("artwork", "artwork.png")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(artwork); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, w.FormDataContentType()
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: 200, G: 70, B: 30, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func addReadyEpisode(t *testing.T, st *store.Store, feedID, id string) store.Episode {
	t.Helper()
	ep := store.Episode{
		ID:              id,
		FeedID:          feedID,
		SourceURL:       "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		SourceID:        "dQw4w9WgXcQ",
		Title:           "A ready episode",
		Description:     "Listen to this",
		Author:          "Channel",
		DurationSeconds: 61,
		Published:       time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC),
		Status:          store.StatusReady,
		MediaFile:       id + ".mp3",
		ImageFile:       id + ".jpg",
		SizeBytes:       5,
	}
	if err := st.Add(ep); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.MediaDir(), id+".mp3"), []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.ImageDir(), id+".jpg"), []byte("image"), 0o644); err != nil {
		t.Fatal(err)
	}
	return ep
}

func addEpisodeExtras(t *testing.T, st *store.Store, id, transcript, chapters string) {
	t.Helper()
	ep, ok := st.Get(id)
	if !ok {
		t.Fatalf("episode %q not found", id)
	}
	if transcript != "" {
		ep.TranscriptFile = id + ".vtt"
		ep.TranscriptLanguage = "en"
		if err := os.WriteFile(filepath.Join(st.MediaDir(), ep.TranscriptFile), []byte(transcript), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if chapters != "" {
		ep.ChaptersFile = id + ".json"
		if err := os.WriteFile(filepath.Join(st.MediaDir(), ep.ChaptersFile), []byte(chapters), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.Update(id, func(stored *store.Episode) {
		stored.TranscriptFile = ep.TranscriptFile
		stored.TranscriptLanguage = ep.TranscriptLanguage
		stored.ChaptersFile = ep.ChaptersFile
	}); err != nil {
		t.Fatal(err)
	}
}

func TestState(t *testing.T) {
	s, _, feed := newTestServer(t)
	rr := serve(t, s, "GET", "/api/state", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	var state stateResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &state); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if len(state.Feeds) != 1 {
		t.Fatalf("expected 1 feed, got %d", len(state.Feeds))
	}
	if state.Feeds[0].ID != feed.ID || state.Feeds[0].Title != "Test Podcast" {
		t.Fatalf("unexpected feed: %+v", state.Feeds[0])
	}
	if state.Feeds[0].FeedURL != "https://pod.example.com/feed/"+testToken+".xml" {
		t.Fatalf("feed URL = %q", state.Feeds[0].FeedURL)
	}
	if state.Feeds[0].ImageURL != "/images/"+testToken+"/"+defaultArtworkName {
		t.Fatalf("default image URL = %q", state.Feeds[0].ImageURL)
	}
	if state.Feeds[0].ArtworkURL != "" {
		t.Fatalf("default artwork should not look like a custom upload: %q", state.Feeds[0].ArtworkURL)
	}
	if len(state.Episodes) != 0 {
		t.Fatalf("expected no episodes")
	}
}

func TestDefaultArtwork(t *testing.T) {
	s, _, _ := newTestServer(t)

	rr := serve(t, s, "GET", "/images/"+testToken+"/"+defaultArtworkName, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if got := rr.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Fatalf("content type = %q", got)
	}
	if rr.Body.Len() == 0 {
		t.Fatal("default artwork is empty")
	}

	head := serve(t, s, "HEAD", "/images/"+testToken+"/"+defaultArtworkName, nil)
	if head.Code != http.StatusOK || head.Header().Get("Content-Length") == "" {
		t.Fatalf("HEAD artwork status = %d, length = %q", head.Code, head.Header().Get("Content-Length"))
	}
	rangeReq := httptest.NewRequest("GET", "/images/"+testToken+"/"+defaultArtworkName, nil)
	rangeReq.Header.Set("Range", "bytes=0-99")
	rangeReq.Header.Set("X-PodMaker", "1")
	rangeRR := httptest.NewRecorder()
	s.Handler().ServeHTTP(rangeRR, rangeReq)
	if rangeRR.Code != http.StatusPartialContent || rangeRR.Body.Len() != 100 {
		t.Fatalf("range artwork status = %d, bytes = %d", rangeRR.Code, rangeRR.Body.Len())
	}

	feed := serve(t, s, "GET", "/feed/"+testToken+".xml", nil).Body.String()
	wantURL := "https://pod.example.com/images/" + testToken + "/" + defaultArtworkName
	if !strings.Contains(feed, "<itunes:image href=\""+wantURL+"\"></itunes:image>") {
		t.Fatalf("feed does not use the default artwork:\n%s", feed)
	}
	if !strings.Contains(feed, "<url>"+wantURL+"</url>") {
		t.Fatalf("feed is missing the default channel image:\n%s", feed)
	}

	if rr := serve(t, s, "GET", "/images/wrong/"+defaultArtworkName, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("wrong token status = %d", rr.Code)
	}
}

func TestAddEpisode(t *testing.T) {
	s, st, feed := newTestServer(t)

	rr := serve(t, s, "POST", "/api/episodes", strings.NewReader(`{"url":"https://youtu.be/dQw4w9WgXcQ?si=abc","feedId":"`+feed.ID+`"}`))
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
	if episodes[0].FeedID != feed.ID {
		t.Fatalf("feed ID = %q, want %q", episodes[0].FeedID, feed.ID)
	}
	if episodes[0].Status != store.StatusQueued {
		t.Fatalf("status = %q", episodes[0].Status)
	}

	rr = serve(t, s, "POST", "/api/episodes", strings.NewReader(`{"url":"https://www.youtube.com/watch?v=dQw4w9WgXcQ","feedId":"`+feed.ID+`"}`))
	if rr.Code != http.StatusConflict {
		t.Fatalf("duplicate status = %d", rr.Code)
	}

	rr = serve(t, s, "POST", "/api/episodes", strings.NewReader(`{"url":"not a url","feedId":"`+feed.ID+`"}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid status = %d", rr.Code)
	}

	rr = serve(t, s, "POST", "/api/episodes", strings.NewReader(`{"url":"https://youtu.be/abcdefghijk","feedId":"missing"}`))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("missing feed status = %d", rr.Code)
	}

	req := httptest.NewRequest("POST", "/api/episodes", strings.NewReader(`{"url":"https://youtu.be/dQw4w9WgXcQ"}`))
	req.Header.Set("Content-Type", "text/plain")
	plain := httptest.NewRecorder()
	s.Handler().ServeHTTP(plain, req)
	if plain.Code != http.StatusForbidden {
		t.Fatalf("missing header status = %d", plain.Code)
	}
}

func TestAddEpisodeDefaultsToFirstFeed(t *testing.T) {
	s, st, feed := newTestServer(t)
	rr := serve(t, s, "POST", "/api/episodes", strings.NewReader(`{"url":"https://youtu.be/dQw4w9WgXcQ"}`))
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
	episodes := st.List()
	if len(episodes) != 1 || episodes[0].FeedID != feed.ID {
		t.Fatalf("episode not assigned to default feed: %+v", episodes)
	}
}

func TestAddSameVideoToDifferentFeeds(t *testing.T) {
	s, st, feed := newTestServer(t)
	second, err := st.AddFeed(store.Feed{Title: "Second Feed", Description: "Another one"})
	if err != nil {
		t.Fatal(err)
	}

	for _, feedID := range []string{feed.ID, second.ID} {
		rr := serve(t, s, "POST", "/api/episodes", strings.NewReader(`{"url":"https://youtu.be/dQw4w9WgXcQ","feedId":"`+feedID+`"}`))
		if rr.Code != http.StatusAccepted {
			t.Fatalf("feed %s: status = %d, body = %s", feedID, rr.Code, rr.Body)
		}
	}
	if got := len(st.List()); got != 2 {
		t.Fatalf("expected 2 episodes, got %d", got)
	}
}

func TestCreateFeed(t *testing.T) {
	s, st, _ := newTestServer(t)
	body, contentType := multipartForm(t, map[string]string{
		"title":       "Second Feed",
		"description": "A second show",
	}, nil)
	rr := serveAs(t, s, "POST", "/api/feeds", body, contentType)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
	var view feedView
	if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.ID == "" || view.Title != "Second Feed" || view.Description != "A second show" {
		t.Fatalf("unexpected feed: %+v", view)
	}
	if !strings.HasPrefix(view.FeedURL, "https://pod.example.com/feed/") || !strings.HasSuffix(view.FeedURL, ".xml") {
		t.Fatalf("unexpected feed URL: %q", view.FeedURL)
	}
	if strings.Contains(view.FeedURL, testToken) {
		t.Fatalf("new feed reused the default token: %q", view.FeedURL)
	}
	if feeds := st.ListFeeds(); len(feeds) != 2 {
		t.Fatalf("expected 2 feeds, got %d", len(feeds))
	}
}

func TestCreateFeedRequiresTitle(t *testing.T) {
	s, _, _ := newTestServer(t)
	body, contentType := multipartForm(t, map[string]string{"description": "No title"}, nil)
	rr := serveAs(t, s, "POST", "/api/feeds", body, contentType)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
}

func TestFeedArtworkCreateUpdateRemove(t *testing.T) {
	s, _, feed := newTestServer(t)
	imageData := testPNG(t)

	body, contentType := multipartForm(t, map[string]string{
		"title":       "Art Feed",
		"description": "With a cover",
	}, imageData)
	rr := serveAs(t, s, "PUT", "/api/feeds/"+feed.ID, body, contentType)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
	var view feedView
	if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.ArtworkURL == "" || view.ImageURL != view.ArtworkURL {
		t.Fatalf("artwork not set: %+v", view)
	}
	if view.Title != "Art Feed" {
		t.Fatalf("title not updated: %q", view.Title)
	}

	rr = serve(t, s, "GET", view.ArtworkURL, nil)
	if rr.Code != http.StatusOK || !bytes.Equal(rr.Body.Bytes(), imageData) {
		t.Fatalf("artwork not served: status=%d", rr.Code)
	}
	if got := rr.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("artwork content type = %q", got)
	}

	rr = serve(t, s, "GET", "/feed/"+testToken+".xml", nil)
	if !strings.Contains(rr.Body.String(), "https://pod.example.com"+view.ArtworkURL) {
		t.Fatalf("feed missing artwork URL:\n%s", rr.Body)
	}

	body, contentType = multipartForm(t, map[string]string{
		"title":       "Art Feed",
		"description": "Keep the cover",
	}, nil)
	rr = serveAs(t, s, "PUT", "/api/feeds/"+feed.ID, body, contentType)
	if rr.Code != http.StatusOK {
		t.Fatalf("keep artwork status = %d", rr.Code)
	}
	view = feedView{}
	if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.ArtworkURL == "" {
		t.Fatal("artwork was removed when it should have been kept")
	}

	oldArtworkURL := view.ArtworkURL
	body, contentType = multipartForm(t, map[string]string{
		"title":         "Art Feed",
		"description":   "No cover",
		"removeArtwork": "true",
	}, nil)
	rr = serveAs(t, s, "PUT", "/api/feeds/"+feed.ID, body, contentType)
	if rr.Code != http.StatusOK {
		t.Fatalf("remove artwork status = %d, body = %s", rr.Code, rr.Body)
	}
	view = feedView{}
	if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.ArtworkURL != "" {
		t.Fatalf("artwork still set: %+v", view)
	}
	if rr := serve(t, s, "GET", oldArtworkURL, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("old artwork still served: %d", rr.Code)
	}
}

func TestRejectInvalidArtwork(t *testing.T) {
	s, _, feed := newTestServer(t)
	body, contentType := multipartForm(t, map[string]string{"title": "Bad Art"}, []byte("this is not an image"))
	rr := serveAs(t, s, "PUT", "/api/feeds/"+feed.ID, body, contentType)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
}

func TestFeed(t *testing.T) {
	s, st, feed := newTestServer(t)
	addReadyEpisode(t, st, feed.ID, "abc")

	rr := serve(t, s, "GET", "/feed/"+testToken+".xml", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
	if got := rr.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/rss+xml") {
		t.Fatalf("content type = %q", got)
	}
	body := rr.Body.String()
	defaultURL := "https://pod.example.com/images/" + testToken + "/" + defaultArtworkName
	for _, want := range []string{
		"<title>Test Podcast</title>",
		"<title>A ready episode</title>",
		"https://pod.example.com/media/" + testToken + "/abc.mp3",
		defaultURL,
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("feed missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "/abc.jpg") {
		t.Fatalf("feed leaked the 16:9 episode thumbnail into artwork:\n%s", body)
	}

	if rr := serve(t, s, "GET", "/feed/wrong.xml", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("wrong token status = %d", rr.Code)
	}
	if rr := serve(t, s, "GET", "/feed/"+testToken, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("missing xml suffix status = %d", rr.Code)
	}
}

func TestFeedIsScopedToOneFeed(t *testing.T) {
	s, st, first := newTestServer(t)
	second, err := st.AddFeed(store.Feed{Title: "Second Feed", Description: "Other episodes"})
	if err != nil {
		t.Fatal(err)
	}
	addReadyEpisode(t, st, second.ID, "second")
	if err := st.Add(store.Episode{
		ID:              "first",
		FeedID:          first.ID,
		SourceURL:       "https://example.com/first",
		Title:           "First episode",
		Status:          store.StatusReady,
		MediaFile:       "first.mp3",
		SizeBytes:       10,
		Published:       time.Now(),
		DurationSeconds: 10,
	}); err != nil {
		t.Fatal(err)
	}

	body := serve(t, s, "GET", "/feed/"+testToken+".xml", nil).Body.String()
	if strings.Contains(body, "Second Feed") || strings.Contains(body, "second.mp3") {
		t.Fatalf("feed leaked episodes from another feed:\n%s", body)
	}
	if !strings.Contains(body, "First episode") {
		t.Fatalf("feed missing its own episode:\n%s", body)
	}

	body = serve(t, s, "GET", "/feed/"+second.Token+".xml", nil).Body.String()
	if !strings.Contains(body, "<title>Second Feed</title>") || !strings.Contains(body, "second.mp3") {
		t.Fatalf("second feed incorrect:\n%s", body)
	}
}

func TestMedia(t *testing.T) {
	s, st, feed := newTestServer(t)
	addReadyEpisode(t, st, feed.ID, "abc")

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

func TestMediaCannotCrossFeedTokens(t *testing.T) {
	s, st, first := newTestServer(t)
	second, err := st.AddFeed(store.Feed{Title: "Second"})
	if err != nil {
		t.Fatal(err)
	}
	addReadyEpisode(t, st, second.ID, "second")

	if rr := serve(t, s, "GET", "/media/"+first.Token+"/second.mp3", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("cross-feed media status = %d", rr.Code)
	}
	if rr := serve(t, s, "GET", "/media/"+second.Token+"/second.mp3", nil); rr.Code != http.StatusOK {
		t.Fatalf("own media status = %d", rr.Code)
	}
}

func TestTranscriptAndChapters(t *testing.T) {
	s, st, feed := newTestServer(t)
	addReadyEpisode(t, st, feed.ID, "abc")
	transcript := "WEBVTT\n\n00:00:00.000 --> 00:00:02.000\nHello\n"
	chapters := `{"version":"1.2.0","chapters":[{"startTime":0,"title":"Intro"}]}`
	addEpisodeExtras(t, st, "abc", transcript, chapters)

	tests := []struct {
		name        string
		file        string
		body        string
		contentType string
	}{
		{"transcript", "abc.vtt", transcript, "text/vtt"},
		{"chapters", "abc.json", chapters, "application/json+chapters"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rr := serve(t, s, "GET", "/media/"+testToken+"/"+tt.file, nil)
			if rr.Code != http.StatusOK || rr.Body.String() != tt.body {
				t.Fatalf("status = %d, body = %q", rr.Code, rr.Body.String())
			}
			if got := rr.Header().Get("Content-Type"); !strings.HasPrefix(got, tt.contentType) {
				t.Fatalf("content type = %q, want %q", got, tt.contentType)
			}
			if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "*" {
				t.Fatalf("CORS header = %q, want *", got)
			}

			head := serve(t, s, "HEAD", "/media/"+testToken+"/"+tt.file, nil)
			if head.Code != http.StatusOK || head.Header().Get("Content-Length") != strconv.Itoa(len(tt.body)) {
				t.Fatalf("HEAD status = %d, length = %q", head.Code, head.Header().Get("Content-Length"))
			}

			req := httptest.NewRequest("GET", "/media/"+testToken+"/"+tt.file, nil)
			req.Header.Set("Range", "bytes=0-3")
			rangeRR := httptest.NewRecorder()
			s.Handler().ServeHTTP(rangeRR, req)
			if rangeRR.Code != http.StatusPartialContent || rangeRR.Body.String() != tt.body[:4] {
				t.Fatalf("range status = %d, body = %q", rangeRR.Code, rangeRR.Body.String())
			}

			if rr := serve(t, s, "GET", "/media/wrong/"+tt.file, nil); rr.Code != http.StatusNotFound {
				t.Fatalf("wrong token status = %d", rr.Code)
			}
		})
	}
}

func TestTranscriptAndChaptersCannotCrossFeedTokens(t *testing.T) {
	s, st, first := newTestServer(t)
	second, err := st.AddFeed(store.Feed{Title: "Second"})
	if err != nil {
		t.Fatal(err)
	}
	addReadyEpisode(t, st, second.ID, "second")
	addEpisodeExtras(t, st, "second", "WEBVTT\n", `{"version":"1.2.0","chapters":[]}`)

	for _, file := range []string{"second.vtt", "second.json"} {
		if rr := serve(t, s, "GET", "/media/"+first.Token+"/"+file, nil); rr.Code != http.StatusNotFound {
			t.Fatalf("cross-feed %s status = %d", file, rr.Code)
		}
		if rr := serve(t, s, "GET", "/media/"+second.Token+"/"+file, nil); rr.Code != http.StatusOK {
			t.Fatalf("own %s status = %d", file, rr.Code)
		}
	}
}

func TestFeedAdvertisesTranscriptAndChapters(t *testing.T) {
	s, st, feed := newTestServer(t)
	addReadyEpisode(t, st, feed.ID, "abc")
	addEpisodeExtras(t, st, "abc", "WEBVTT\n", `{"version":"1.2.0","chapters":[{"startTime":0,"title":"Intro"},{"startTime":60,"title":"Main topic"},{"startTime":120,"title":"Wrap up"}]}`)

	body := serve(t, s, "GET", "/feed/"+testToken+".xml", nil).Body.String()
	for _, want := range []string{
		`<podcast:transcript url="https://pod.example.com/media/` + testToken + `/abc.vtt?v=`,
		`" type="text/vtt" language="en" rel="captions">`,
		`<podcast:chapters url="https://pod.example.com/media/` + testToken + `/abc.json?v=`,
		`" type="application/json+chapters">`,
		"Chapters:\n00:00:00 Intro\n00:01:00 Main topic\n00:02:00 Wrap up",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("feed missing %q:\n%s", want, body)
		}
	}
}

func TestMediaVersionsTrackExtraFilesOnly(t *testing.T) {
	s, st, feed := newTestServer(t)
	addReadyEpisode(t, st, feed.ID, "abc")
	addEpisodeExtras(t, st, "abc", "WEBVTT\n", `{"version":"1.2.0","chapters":[]}`)

	versions := s.mediaVersions(feed.ID)
	transcriptVersion := versions["abc.vtt"]
	if transcriptVersion == "" || versions["abc.json"] == "" {
		t.Fatalf("extra files are not versioned: %+v", versions)
	}
	if _, ok := versions["abc.mp3"]; ok {
		t.Fatalf("audio should not be versioned: %+v", versions)
	}

	old := time.Unix(1000, 0)
	if err := os.Chtimes(filepath.Join(st.MediaDir(), "abc.vtt"), old, old); err != nil {
		t.Fatal(err)
	}
	if got := s.mediaVersions(feed.ID)["abc.vtt"]; got == transcriptVersion {
		t.Fatalf("transcript version did not change: %q", got)
	}
}

func TestImage(t *testing.T) {
	s, st, feed := newTestServer(t)
	addReadyEpisode(t, st, feed.ID, "abc")

	rr := serve(t, s, "GET", "/images/"+testToken+"/abc.jpg", nil)
	if rr.Code != http.StatusOK || rr.Body.String() != "image" {
		t.Fatalf("image status = %d, body = %q", rr.Code, rr.Body.String())
	}
	if rr := serve(t, s, "GET", "/images/wrong/abc.jpg", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("wrong token status = %d", rr.Code)
	}
}

func TestDeleteRemovesFiles(t *testing.T) {
	s, st, feed := newTestServer(t)
	addReadyEpisode(t, st, feed.ID, "abc")
	addEpisodeExtras(t, st, "abc", "WEBVTT\n", `{"version":"1.2.0","chapters":[]}`)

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
		filepath.Join(st.MediaDir(), "abc.vtt"),
		filepath.Join(st.MediaDir(), "abc.json"),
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
	s, st, feed := newTestServer(t)
	if err := st.Add(store.Episode{ID: "bad", FeedID: feed.ID, SourceURL: "https://example.com/v", Status: store.StatusFailed, Error: "nope"}); err != nil {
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
	s, _, _ := newTestServer(t)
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

func TestHealth(t *testing.T) {
	s, st, feed := newTestServer(t)
	addReadyEpisode(t, st, feed.ID, "older")
	if err := st.Add(store.Episode{
		ID:        "newer",
		FeedID:    feed.ID,
		SourceURL: "https://example.com/newer",
		Title:     "Newer episode",
		Published: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC),
		Status:    store.StatusReady,
		MediaFile: "newer.mp3",
		SizeBytes: 10,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Add(store.Episode{
		ID:        "failed",
		FeedID:    feed.ID,
		SourceURL: "https://example.com/failed",
		Title:     "Failed episode",
		Published: time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC),
		Status:    store.StatusFailed,
	}); err != nil {
		t.Fatal(err)
	}

	rr := serve(t, s, "GET", "/health", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
	if got := rr.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("content type = %q", got)
	}
	var health healthResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	if health.Status != "ok" || health.Version != "dev" {
		t.Fatalf("unexpected health: %+v", health)
	}
	if health.Feeds != 1 || health.Episodes != 3 || health.ReadyEpisodes != 2 {
		t.Fatalf("unexpected counts: %+v", health)
	}
	if health.LatestEpisode != "2026-06-01T12:00:00Z" {
		t.Fatalf("latest episode = %q", health.LatestEpisode)
	}
	if rr := serve(t, s, "GET", "/healthz", nil); rr.Code != http.StatusOK || rr.Body.String() != "ok\n" {
		t.Fatalf("healthz = %d %q", rr.Code, rr.Body.String())
	}
}

func TestHealthWithoutEpisodes(t *testing.T) {
	s, _, _ := newTestServer(t)
	rr := serve(t, s, "GET", "/health", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	var health healthResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	if health.Episodes != 0 || health.ReadyEpisodes != 0 || health.LatestEpisode != "" {
		t.Fatalf("unexpected health: %+v", health)
	}
}

func TestIndexAndHealth(t *testing.T) {
	s, _, _ := newTestServer(t)
	rr := serve(t, s, "GET", "/", nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "PodMaker") {
		t.Fatalf("index status = %d, body = %s", rr.Code, rr.Body)
	}
	if rr := serve(t, s, "GET", "/healthz", nil); rr.Code != http.StatusOK {
		t.Fatalf("health status = %d", rr.Code)
	}
}

func TestAssets(t *testing.T) {
	s, _, _ := newTestServer(t)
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
