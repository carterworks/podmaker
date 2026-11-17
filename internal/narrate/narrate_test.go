package narrate

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/carterworks/podmaker/internal/jobs"
	"github.com/carterworks/podmaker/internal/store"
	"github.com/carterworks/podmaker/internal/tts"
)

// fakeEngine answers every speech request with half a second of tone and
// records the inputs it was asked to speak.
type fakeEngine struct {
	mu      sync.Mutex
	inputs  []string
	calls   atomic.Int32
	failOn  int32
	server  *httptest.Server
	request map[string]any
}

func newFakeEngine(t *testing.T) *fakeEngine {
	f := &fakeEngine{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := f.calls.Add(1)
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.inputs = append(f.inputs, req["input"].(string))
		f.request = req
		f.mu.Unlock()
		if f.failOn != 0 && n == f.failOn {
			http.Error(w, "voice not found", http.StatusBadRequest)
			return
		}
		pcm := make([]byte, tts.BytesPerSecond/2)
		for i := 0; i < len(pcm); i += 2 {
			pcm[i] = byte(i)
		}
		w.Write(pcm)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeEngine) engine() tts.OpenAI {
	return tts.OpenAI{ID: "fake", Name: "Fake", BaseURL: f.server.URL, Concurrency: 2}
}

func writeFakeDefuddle(t *testing.T, content string) string {
	t.Helper()
	doc, _ := json.Marshal(map[string]string{
		"title": "How to Do Great Work", "author": "Paul Graham", "site": "paulgraham.com",
		"description": "A guide to great work.", "content": content,
	})
	path := filepath.Join(t.TempDir(), "defuddle")
	script := "#!/bin/sh\ncat <<'JSON'\n" + string(doc) + "\nJSON\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func requireFFmpeg(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	return path
}

func setup(t *testing.T, ep store.Episode) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	feed, err := st.AddFeed(store.Feed{Title: "Reading List"})
	if err != nil {
		t.Fatal(err)
	}
	ep.FeedID = feed.ID
	ep.Kind = store.KindArticle
	ep.Status = store.StatusQueued
	if err := st.Add(ep); err != nil {
		t.Fatal(err)
	}
	return st
}

func narration() *store.Narration {
	return &store.Narration{Engine: "fake", Model: "kokoro", Voice: "af_heart", Speed: 1.25,
		Intro: "{title}[, by {author}], read for {feed}.", Outro: "The end."}
}

func run(t *testing.T, st *store.Store, n *Narrator, id string) []jobs.Progress {
	t.Helper()
	var mu sync.Mutex
	var seen []jobs.Progress
	w := jobs.New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), map[store.Kind]jobs.Processor{
		store.KindArticle: {Run: func(ctx context.Context, ep store.Episode, report jobs.Report) error {
			return n.Processor().Run(ctx, ep, func(p jobs.Progress) {
				mu.Lock()
				seen = append(seen, p)
				mu.Unlock()
				report(p)
			})
		}},
	})
	w.Process(context.Background(), id)
	return seen
}

func TestNarrateArticleFromURL(t *testing.T) {
	ffmpeg := requireFFmpeg(t)
	engine := newFakeEngine(t)
	st := setup(t, store.Episode{ID: "art", SourceURL: "https://paulgraham.com/greatwork.html", Narration: narration()})
	defuddle := writeFakeDefuddle(t, `<h1>How to Do Great Work</h1><p>First idea. Second idea.</p><h2>Curiosity</h2><p>Be curious.</p>`)
	n := New(st, []tts.Engine{engine.engine()}, defuddle, ffmpeg, slog.New(slog.NewTextHandler(io.Discard, nil)))

	progress := run(t, st, n, "art")

	ep, _ := st.Get("art")
	if ep.Status != store.StatusReady {
		t.Fatalf("status = %q, error = %q", ep.Status, ep.Error)
	}
	if ep.Title != "How to Do Great Work" || ep.Author != "Paul Graham" || !strings.Contains(ep.Description, "A guide to great work.") {
		t.Fatalf("metadata = %+v", ep)
	}
	wantInputs := []string{"How to Do Great Work, by Paul Graham, read for Reading List.", "First idea. Second idea.", "Curiosity", "Be curious.", "The end."}
	engine.mu.Lock()
	inputs := append([]string(nil), engine.inputs...)
	speed := engine.request["speed"]
	engine.mu.Unlock()
	if !slices.Equal(slices.Sorted(slices.Values(inputs)), slices.Sorted(slices.Values(wantInputs))) {
		t.Fatalf("inputs = %q", inputs)
	}
	if speed != 1.25 {
		t.Fatalf("speed = %v", speed)
	}

	last := progress[len(progress)-1]
	if last.Done != 5 || last.Total != 5 {
		t.Fatalf("progress = %+v", progress)
	}

	// Five half-second clips plus pauses scaled by the 1.25x speed.
	if ep.DurationSeconds < 3 || ep.DurationSeconds > 6 {
		t.Fatalf("duration = %d", ep.DurationSeconds)
	}
	info, err := os.Stat(filepath.Join(st.MediaDir(), "art.mp3"))
	if err != nil || info.Size() != ep.SizeBytes || ep.MediaFile != "art.mp3" {
		t.Fatalf("mp3: %v size=%d ep=%+v", err, info.Size(), ep)
	}

	if ffprobe, err := exec.LookPath("ffprobe"); err == nil {
		out, err := exec.Command(ffprobe, "-v", "error", "-show_entries", "format=duration:stream=bit_rate", "-of", "json", filepath.Join(st.MediaDir(), "art.mp3")).Output()
		var probe struct {
			Format struct {
				Duration string `json:"duration"`
			} `json:"format"`
			Streams []struct {
				BitRate string `json:"bit_rate"`
			} `json:"streams"`
		}
		if err != nil || json.Unmarshal(out, &probe) != nil {
			t.Fatalf("ffprobe: %v %s", err, out)
		}
		seconds, _ := strconv.ParseFloat(probe.Format.Duration, 64)
		if math.Abs(seconds-float64(ep.DurationSeconds)) > 1 || len(probe.Streams) != 1 || probe.Streams[0].BitRate != "64000" {
			t.Fatalf("probed %+v, recorded %ds", probe, ep.DurationSeconds)
		}
	}

	vtt, err := os.ReadFile(filepath.Join(st.MediaDir(), ep.TranscriptFile))
	if err != nil || !strings.HasPrefix(string(vtt), "WEBVTT\n\n00:00:00.000 --> ") || !strings.Contains(string(vtt), "\nSecond idea.\n") {
		t.Fatalf("transcript (%v):\n%s", err, vtt)
	}
	var chapters struct {
		Chapters []struct {
			StartTime float64 `json:"startTime"`
			Title     string  `json:"title"`
		} `json:"chapters"`
	}
	data, err := os.ReadFile(filepath.Join(st.MediaDir(), ep.ChaptersFile))
	if err != nil || json.Unmarshal(data, &chapters) != nil {
		t.Fatalf("chapters: %v %s", err, data)
	}
	if len(chapters.Chapters) != 2 || chapters.Chapters[0].Title != "How to Do Great Work" ||
		chapters.Chapters[1].Title != "Curiosity" || chapters.Chapters[1].StartTime < 1 {
		t.Fatalf("chapters = %+v", chapters)
	}
	if _, err := os.Stat(filepath.Join(st.TempDir(), "art-narration")); !os.IsNotExist(err) {
		t.Fatalf("work dir was not cleaned up: %v", err)
	}
}

func TestNarratePastedTextAndResumeAfterFailure(t *testing.T) {
	ffmpeg := requireFFmpeg(t)
	engine := newFakeEngine(t)
	engine.failOn = 3
	st := setup(t, store.Episode{ID: "txt", Title: "My Notes", Narration: narration()})
	if err := os.WriteFile(filepath.Join(st.ArticleDir(), "txt.txt"), []byte("One.\n\nTwo.\n\nThree.\n\nFour."), 0o644); err != nil {
		t.Fatal(err)
	}
	e := engine.engine()
	e.Concurrency = 1
	n := New(st, []tts.Engine{e}, "/nonexistent/defuddle", ffmpeg, slog.New(slog.NewTextHandler(io.Discard, nil)))

	run(t, st, n, "txt")
	ep, _ := st.Get("txt")
	if ep.Status != store.StatusFailed || !strings.Contains(ep.Error, "voice not found") {
		t.Fatalf("first run = %q %q", ep.Status, ep.Error)
	}
	if ep.Title != "My Notes" {
		t.Fatalf("title = %q", ep.Title)
	}

	before := engine.calls.Load()
	engine.failOn = 0
	if _, err := st.Update("txt", func(ep *store.Episode) { ep.Status = store.StatusQueued }); err != nil {
		t.Fatal(err)
	}
	run(t, st, n, "txt")
	ep, _ = st.Get("txt")
	if ep.Status != store.StatusReady {
		t.Fatalf("retry = %q %q", ep.Status, ep.Error)
	}
	// Intro, four paragraphs and outro make six chunks; two survived the
	// failed run, so the retry only needs the other four.
	if retried := engine.calls.Load() - before; retried != 4 {
		t.Fatalf("retry made %d requests, want 4", retried)
	}
	if ep.ChaptersFile != "" {
		t.Fatalf("text without headings got chapters: %q", ep.ChaptersFile)
	}
}

func TestNarrateFailsForUnknownEngine(t *testing.T) {
	st := setup(t, store.Episode{ID: "x", Title: "T", Narration: &store.Narration{Engine: "gone"}})
	os.WriteFile(filepath.Join(st.ArticleDir(), "x.txt"), []byte("Hi."), 0o644)
	n := New(st, nil, "defuddle", "ffmpeg", slog.New(slog.NewTextHandler(io.Discard, nil)))
	run(t, st, n, "x")
	if ep, _ := st.Get("x"); ep.Status != store.StatusFailed || !strings.Contains(ep.Error, "gone") {
		t.Fatalf("episode = %q %q", ep.Status, ep.Error)
	}
}
