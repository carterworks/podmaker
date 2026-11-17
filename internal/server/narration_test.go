package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/carterworks/podmaker/internal/store"
	"github.com/carterworks/podmaker/internal/tts"
)

type fakeSpeech struct {
	server   *httptest.Server
	speeches atomic.Int32
}

func newFakeSpeech(t *testing.T) *fakeSpeech {
	f := &fakeSpeech{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/audio/speech":
			f.speeches.Add(1)
			w.Write(make([]byte, 480))
		case "/audio/voices":
			w.Write([]byte(`{"voices":["af_heart","am_adam"]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

func newNarrationServer(t *testing.T) (*Server, *store.Store, store.Feed, *fakeSpeech) {
	t.Helper()
	speech := newFakeSpeech(t)
	engine := tts.Local(speech.server.URL, "kokoro")
	s, st, feed := newTestServerWith(t, engine)
	return s, st, feed, speech
}

func decode[T any](t *testing.T, rr *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rr.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", rr.Body, err)
	}
	return v
}

func TestAddArticleURLUsesFeedNarrationWithOverride(t *testing.T) {
	s, st, feed, _ := newNarrationServer(t)

	rr := serve(t, s, "POST", "/api/episodes", strings.NewReader(`{"kind":"article","url":"https://example.com/post?utm_source=x&id=7#top","feedId":"`+feed.ID+`","narration":{"voice":"am_adam","speed":1.5}}`))
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
	ep := st.List()[0]
	if ep.Kind != store.KindArticle || ep.SourceURL != "https://example.com/post?id=7" {
		t.Fatalf("episode = %+v", ep)
	}
	n := ep.Narration
	if n == nil || n.Engine != "local" || n.Model != "kokoro" || n.Voice != "am_adam" || n.Speed != 1.5 || n.Intro == "" || n.Outro == "" {
		t.Fatalf("narration = %+v", n)
	}

	rr = serve(t, s, "POST", "/api/episodes", strings.NewReader(`{"kind":"article","url":"https://example.com/post?id=7","feedId":"`+feed.ID+`"}`))
	if rr.Code != http.StatusConflict {
		t.Fatalf("duplicate article status = %d", rr.Code)
	}
}

func TestAddPastedText(t *testing.T) {
	s, st, feed, _ := newNarrationServer(t)
	body, _ := json.Marshal(map[string]any{"text": "# Notes\n\nSomething worth hearing.", "title": "  My notes  ", "feedId": feed.ID})
	rr := serve(t, s, "POST", "/api/episodes", strings.NewReader(string(body)))
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
	view := decode[episodeView](t, rr)
	if view.Kind != store.KindArticle || view.Title != "My notes" || view.SourceURL != "" {
		t.Fatalf("view = %+v", view)
	}
	text, err := os.ReadFile(filepath.Join(st.ArticleDir(), view.ID+".txt"))
	if err != nil || !strings.Contains(string(text), "Something worth hearing.") {
		t.Fatalf("text file: %v %q", err, text)
	}

	rr = serve(t, s, "DELETE", "/api/episodes/"+view.ID, nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d", rr.Code)
	}
	if _, err := os.Stat(filepath.Join(st.ArticleDir(), view.ID+".txt")); !os.IsNotExist(err) {
		t.Fatalf("text file survived delete: %v", err)
	}
}

func TestAddArticleRejectsBadInput(t *testing.T) {
	s, _, feed, _ := newNarrationServer(t)
	for name, body := range map[string]string{
		"empty text":    `{"text":"   ","feedId":"` + feed.ID + `"}`,
		"unknown kind":  `{"kind":"podcast","url":"https://example.com","feedId":"` + feed.ID + `"}`,
		"bad engine":    `{"kind":"article","url":"https://example.com","feedId":"` + feed.ID + `","narration":{"engine":"nope"}}`,
		"speed too low": `{"kind":"article","url":"https://example.com","feedId":"` + feed.ID + `","narration":{"speed":0.1}}`,
		"not a url":     `{"kind":"article","url":"example","feedId":"` + feed.ID + `"}`,
	} {
		if rr := serve(t, s, "POST", "/api/episodes", strings.NewReader(body)); rr.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, body = %s", name, rr.Code, rr.Body)
		}
	}
}

func TestAddArticleWithoutEngineExplainsSetup(t *testing.T) {
	s, _, feed := newTestServer(t)
	rr := serve(t, s, "POST", "/api/episodes", strings.NewReader(`{"kind":"article","url":"https://example.com/a","feedId":"`+feed.ID+`"}`))
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "TTS_LOCAL_URL") || strings.Contains(rr.Body.String(), "OPENROUTER") {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
}

func TestVideoIsStillTheDefaultKind(t *testing.T) {
	s, st, feed, _ := newNarrationServer(t)
	rr := serve(t, s, "POST", "/api/episodes", strings.NewReader(`{"url":"https://vimeo.com/123","feedId":"`+feed.ID+`"}`))
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
	if ep := st.List()[0]; ep.Kind != store.KindVideo || ep.Narration != nil {
		t.Fatalf("episode = %+v", ep)
	}
}

func TestFeedNarrationSettings(t *testing.T) {
	s, st, feed, _ := newNarrationServer(t)
	body, contentType := multipartForm(t, map[string]string{
		"title":          "Reading",
		"narrationVoice": "am_adam",
		"narrationSpeed": "1.2",
		"narrationIntro": "Now reading {title}.",
		"narrationOutro": "",
	}, nil)
	rr := serveAs(t, s, "PUT", "/api/feeds/"+feed.ID, body, contentType)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
	saved, _ := st.GetFeed(feed.ID)
	n := saved.Narration
	if n == nil || n.Engine != "local" || n.Voice != "am_adam" || n.Speed != 1.2 || n.Intro != "Now reading {title}." || n.Outro != "" {
		t.Fatalf("narration = %+v", n)
	}
	if view := decode[feedView](t, rr); view.Narration.Voice != "am_adam" {
		t.Fatalf("view narration = %+v", view.Narration)
	}

	body, contentType = multipartForm(t, map[string]string{"title": "Reading"}, nil)
	if rr := serveAs(t, s, "PUT", "/api/feeds/"+feed.ID, body, contentType); rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if saved, _ := st.GetFeed(feed.ID); saved.Narration == nil || saved.Narration.Voice != "am_adam" {
		t.Fatalf("a form without narration fields cleared them: %+v", saved.Narration)
	}

	body, contentType = multipartForm(t, map[string]string{"title": "Reading", "narrationSpeed": "9"}, nil)
	if rr := serveAs(t, s, "PUT", "/api/feeds/"+feed.ID, body, contentType); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad speed status = %d", rr.Code)
	}
}

func TestStateListsEnginesNarrationAndProgress(t *testing.T) {
	s, st, feed, _ := newNarrationServer(t)
	if err := st.Add(store.Episode{ID: "a", FeedID: feed.ID, Kind: store.KindArticle, Status: store.StatusQueued, Title: "Queued article"}); err != nil {
		t.Fatal(err)
	}
	state := decode[stateResponse](t, serve(t, s, "GET", "/api/state", nil))
	if len(state.Engines) != 1 || state.Engines[0].ID != "local" || state.Engines[0].DefaultVoice != "af_heart" {
		t.Fatalf("engines = %+v", state.Engines)
	}
	if state.Feeds[0].Narration.Engine != "local" || state.Feeds[0].Narration.Intro == "" {
		t.Fatalf("feed narration = %+v", state.Feeds[0].Narration)
	}
	if state.Episodes[0].Kind != store.KindArticle {
		t.Fatalf("episode = %+v", state.Episodes[0])
	}
}

func TestEngineModels(t *testing.T) {
	s, _, _, _ := newNarrationServer(t)
	rr := serve(t, s, "GET", "/api/engines/local/models", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body)
	}
	models := decode[[]tts.Model](t, rr)
	if len(models) != 1 || len(models[0].Voices) != 2 {
		t.Fatalf("models = %+v", models)
	}
	if rr := serve(t, s, "GET", "/api/engines/missing/models", nil); rr.Code != http.StatusNotFound {
		t.Fatalf("missing engine status = %d", rr.Code)
	}
}

func TestVoicePreviewReturnsCachedWAV(t *testing.T) {
	s, _, _, speech := newNarrationServer(t)
	body := `{"engine":"local","model":"kokoro","voice":"af_heart","speed":1}`
	for range 2 {
		rr := serve(t, s, "POST", "/api/narration/preview", strings.NewReader(body))
		if rr.Code != http.StatusOK || rr.Header().Get("Content-Type") != "audio/wav" || !strings.HasPrefix(rr.Body.String(), "RIFF") {
			t.Fatalf("status = %d, type = %q, body = %.40q", rr.Code, rr.Header().Get("Content-Type"), rr.Body)
		}
	}
	if n := speech.speeches.Load(); n != 1 {
		t.Fatalf("preview synthesized %d times, want 1", n)
	}
	if rr := serve(t, s, "POST", "/api/narration/preview", strings.NewReader(`{"engine":"nope","voice":"x"}`)); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad engine status = %d", rr.Code)
	}
}

func TestRetryKeepsArticleNarration(t *testing.T) {
	s, st, feed, _ := newNarrationServer(t)
	narration := &store.Narration{Engine: "local", Model: "kokoro", Voice: "am_adam", Speed: 1}
	if err := st.Add(store.Episode{ID: "f", FeedID: feed.ID, Kind: store.KindArticle, Status: store.StatusFailed, Narration: narration}); err != nil {
		t.Fatal(err)
	}
	if rr := serve(t, s, "POST", "/api/episodes/f/retry", nil); rr.Code != http.StatusAccepted {
		t.Fatalf("status = %d", rr.Code)
	}
	if ep, _ := st.Get("f"); ep.Status != store.StatusQueued || ep.Narration.Voice != "am_adam" {
		t.Fatalf("episode = %+v", ep)
	}
}
