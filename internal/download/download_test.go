package download

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/carterworks/podmaker/internal/store"
)

func TestCanonicalURL(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{"watch url", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", false},
		{"watch with tracking", "https://youtube.com/watch?v=dQw4w9WgXcQ&list=PL123&t=42s", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", false},
		{"short url", "https://youtu.be/dQw4w9WgXcQ?si=abc", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", false},
		{"shorts", "https://www.youtube.com/shorts/dQw4w9WgXcQ", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", false},
		{"live", "https://m.youtube.com/live/dQw4w9WgXcQ", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", false},
		{"other site", "https://vimeo.com/12345?x=1#frag", "https://vimeo.com/12345?x=1", false},
		{"youtube channel", "https://www.youtube.com/@somechannel", "", true},
		{"empty", "   ", "", true},
		{"not a url", "hello world", "", true},
		{"ftp", "ftp://example.com/file.mp3", "", true},
		{"credentials", "https://user:pass@example.com/video", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := CanonicalURL(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("CanonicalURL: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseMetadata(t *testing.T) {
	meta, err := parseMetadata([]byte(`{
		"id": "abc123",
		"title": "A Video",
		"description": "Details here",
		"uploader": "Channel Name",
		"duration": 125.6,
		"webpage_url": "https://www.youtube.com/watch?v=abc123",
		"thumbnail": "https://img.example.com/thumb.jpg"
	}`))
	if err != nil {
		t.Fatalf("parseMetadata: %v", err)
	}
	if meta.ID != "abc123" || meta.Title != "A Video" || meta.Uploader != "Channel Name" {
		t.Fatalf("unexpected metadata: %+v", meta)
	}
	if meta.Duration != 125.6 {
		t.Fatalf("unexpected duration: %v", meta.Duration)
	}
}

func TestParseMetadataRejectsGarbage(t *testing.T) {
	if _, err := parseMetadata([]byte("not json")); err == nil {
		t.Fatal("expected error")
	}
}

func TestProcessWithFakeYTDLP(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "episode1"
	if err := st.Add(store.Episode{
		ID:        id,
		SourceURL: "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		Status:    store.StatusQueued,
	}); err != nil {
		t.Fatal(err)
	}

	w := New(st, writeFakeYTDLP(t), slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Process(context.Background(), id)

	ep, ok := st.Get(id)
	if !ok {
		t.Fatal("episode disappeared")
	}
	if ep.Status != store.StatusReady {
		t.Fatalf("status = %q, error = %q", ep.Status, ep.Error)
	}
	if ep.Title != "Fake Video Title" || ep.Author != "Fake Channel" {
		t.Fatalf("metadata not applied: %+v", ep)
	}
	if ep.DurationSeconds != 90 {
		t.Fatalf("duration = %d", ep.DurationSeconds)
	}
	if ep.SourceID != "dQw4w9WgXcQ" {
		t.Fatalf("source ID = %q", ep.SourceID)
	}
	if ep.MediaFile != id+".mp3" || ep.ImageFile != id+".jpg" {
		t.Fatalf("unexpected files: %+v", ep)
	}
	if ep.SizeBytes == 0 {
		t.Fatal("size was not recorded")
	}
	for _, path := range []string{
		filepath.Join(st.MediaDir(), id+".mp3"),
		filepath.Join(st.ImageDir(), id+".jpg"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected output %s: %v", path, err)
		}
	}
}

func TestProcessMarksFailure(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "bad"
	if err := st.Add(store.Episode{ID: id, SourceURL: "https://example.com/video", Status: store.StatusQueued}); err != nil {
		t.Fatal(err)
	}

	w := New(st, writeFailingYTDLP(t), slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Process(context.Background(), id)

	ep, _ := st.Get(id)
	if ep.Status != store.StatusFailed {
		t.Fatalf("status = %q", ep.Status)
	}
	if !strings.Contains(ep.Error, "unsupported URL") {
		t.Fatalf("error = %q", ep.Error)
	}
}

func TestProcessFetchesTranscriptAndChapters(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "episode1"
	if err := st.Add(store.Episode{
		ID:        id,
		SourceURL: "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		Status:    store.StatusQueued,
	}); err != nil {
		t.Fatal(err)
	}

	metadata := `{"id":"dQw4w9WgXcQ","title":"Fake Video Title","description":"Fake description","uploader":"Fake Channel","duration":90.4,"webpage_url":"https://www.youtube.com/watch?v=dQw4w9WgXcQ","thumbnail":"https://img.example.com/thumb.jpg","subtitles":{"en":[{"ext":"vtt"}]},"automatic_captions":{"en":[{"ext":"vtt"}]},"chapters":[{"start_time":0,"end_time":60,"title":"Intro"},{"start_time":60.5,"end_time":90,"title":"Main topic"}]}`
	ytdlp, argsPath := writeFakeYTDLPWith(t, metadata, ".en.vtt", "WEBVTT\n\n00:00:00.000 --> 00:00:02.000\nHello there\n")
	w := New(st, ytdlp, slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Process(context.Background(), id)

	ep, _ := st.Get(id)
	if ep.Status != store.StatusReady {
		t.Fatalf("status = %q, error = %q", ep.Status, ep.Error)
	}
	if ep.TranscriptFile != id+".vtt" || ep.TranscriptLanguage != "en" {
		t.Fatalf("unexpected transcript: %+v", ep)
	}
	if ep.ChaptersFile != id+".json" {
		t.Fatalf("unexpected chapters file: %q", ep.ChaptersFile)
	}

	transcript, err := os.ReadFile(filepath.Join(st.MediaDir(), id+".vtt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(transcript), "WEBVTT\n") {
		t.Fatalf("transcript is not WebVTT:\n%s", transcript)
	}

	chapters := readChapters(t, filepath.Join(st.MediaDir(), id+".json"))
	if len(chapters) != 2 || chapters[0].StartTime != 0 || chapters[1].StartTime != 60.5 {
		t.Fatalf("unexpected chapters: %+v", chapters)
	}

	args := readArgs(t, argsPath)
	if !containsArg(args, "--write-subs") || containsArg(args, "--write-auto-subs") {
		t.Fatalf("expected manual subtitles to be preferred:\n%s", args)
	}
}

func TestNormalizeYouTubeRollingVTT(t *testing.T) {
	raw := `WEBVTT
Kind: captions
Language: en

00:00:00.000 --> 00:00:01.510 align:start position:0%
 
We've<00:00:00.240><c> spent</c><00:00:00.400><c> a</c><00:00:00.560><c> ton</c><00:00:00.719><c> of</c><00:00:00.800><c> time</c><00:00:01.040><c> recently</c>

00:00:01.510 --> 00:00:01.520 align:start position:0%
We've spent a ton of time recently
 

00:00:01.520 --> 00:00:02.790 align:start position:0%
We've spent a ton of time recently
talking<00:00:01.760><c> about</c><00:00:01.920><c> how</c><00:00:02.159><c> to</c><00:00:02.320><c> build</c><00:00:02.560><c> as</c>

00:00:02.790 --> 00:00:02.800 align:start position:0%
talking about how to build as
 

00:00:02.800 --> 00:00:04.630 align:start position:0%
talking about how to build as
effectively<00:00:03.120><c> with</c><00:00:03.360><c> agents</c><00:00:03.760><c> as</c><00:00:03.919><c> possible.</c><00:00:04.480><c> But</c>

00:00:04.630 --> 00:00:04.640 align:start position:0%
effectively with agents as possible. But
 

00:00:04.640 --> 00:00:06.000 align:start position:0%
effectively with agents as possible. But
I<00:00:04.799><c> don't</c><00:00:05.120><c> think</c><00:00:05.359><c> we've</c><00:00:05.520><c> talked</c><00:00:05.759><c> enough</c>
`
	got, err := normalizeSubtitle([]byte(raw), ".vtt")
	if err != nil {
		t.Fatalf("normalizeSubtitle: %v", err)
	}
	out := string(got)
	if !strings.HasPrefix(out, "WEBVTT\n\n") {
		t.Fatalf("missing WebVTT header:\n%s", out)
	}
	for _, unwanted := range []string{"Kind:", "Language:", "<c>", "<00:", "align:start", "position:0%"} {
		if strings.Contains(out, unwanted) {
			t.Fatalf("output still contains %q:\n%s", unwanted, out)
		}
	}
	for _, want := range []string{
		"00:00:00.000 --> 00:00:01.510\nWe've spent a ton of time recently",
		"00:00:01.520 --> 00:00:02.790\ntalking about how to build as",
		"00:00:02.800 --> 00:00:04.630\neffectively with agents as possible. But",
		"00:00:04.640 --> 00:00:06.000\nI don't think we've talked enough",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "talking about how to build as") != 1 {
		t.Fatalf("rolling caption was not deduplicated:\n%s", out)
	}
}

func TestNormalizeSubtitleRejectsEmptyTranscript(t *testing.T) {
	if _, err := normalizeSubtitle([]byte("WEBVTT\n\n"), ".vtt"); err == nil {
		t.Fatal("expected an error for a transcript without cues")
	}
}

func TestNormalizeStoredTranscripts(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "episode1"
	if err := st.Add(store.Episode{
		ID:             id,
		Status:         store.StatusReady,
		MediaFile:      id + ".mp3",
		TranscriptFile: id + ".vtt",
	}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(st.MediaDir(), id+".vtt")
	raw := "WEBVTT\nKind: captions\nLanguage: en\n\n00:00:00.000 --> 00:00:01.000 align:start position:0%\nHello<00:00:00.500><c> there</c>\n"
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, err := NormalizeStoredTranscripts(st, logger); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "Kind:") || strings.Contains(string(data), "<c>") {
		t.Fatalf("stored transcript was not normalized:\n%s", data)
	}
	if !strings.Contains(string(data), "00:00:00.000 --> 00:00:01.000\nHello there") {
		t.Fatalf("unexpected normalized transcript:\n%s", data)
	}
}

func TestProcessNormalizesSRTAndUsesAutomaticCaptions(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "episode2"
	if err := st.Add(store.Episode{
		ID:        id,
		SourceURL: "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		Status:    store.StatusQueued,
	}); err != nil {
		t.Fatal(err)
	}

	metadata := `{"id":"dQw4w9WgXcQ","title":"Fake Video Title","description":"No chapters here","uploader":"Fake Channel","duration":90.4,"subtitles":{},"automatic_captions":{"en-US":[{"ext":"srt"}]}}`
	srt := "1\n00:00:00,000 --> 00:00:02,500\nHello\n\n2\n00:00:02,500 --> 00:00:04,000\nWorld\n"
	ytdlp, argsPath := writeFakeYTDLPWith(t, metadata, ".en-US.srt", srt)
	w := New(st, ytdlp, slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Process(context.Background(), id)

	ep, _ := st.Get(id)
	if ep.Status != store.StatusReady {
		t.Fatalf("status = %q, error = %q", ep.Status, ep.Error)
	}
	if ep.TranscriptFile != id+".vtt" || ep.TranscriptLanguage != "en-US" {
		t.Fatalf("unexpected transcript: %+v", ep)
	}
	transcript, err := os.ReadFile(filepath.Join(st.MediaDir(), id+".vtt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"WEBVTT", "00:00:00.000 --> 00:00:02.500", "00:00:02.500 --> 00:00:04.000"} {
		if !strings.Contains(string(transcript), want) {
			t.Fatalf("converted transcript missing %q:\n%s", want, transcript)
		}
	}
	if strings.Contains(string(transcript), ",") {
		t.Fatalf("converted transcript kept SRT commas:\n%s", transcript)
	}

	args := readArgs(t, argsPath)
	if !containsArg(args, "--write-auto-subs") || containsArg(args, "--write-subs") {
		t.Fatalf("expected automatic subtitles to be used:\n%s", args)
	}
}

func TestProcessParsesDescriptionChapters(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "episode3"
	if err := st.Add(store.Episode{
		ID:        id,
		SourceURL: "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		Status:    store.StatusQueued,
	}); err != nil {
		t.Fatal(err)
	}

	description := `A talk with timestamps.
Chapters:
00:00 Intro
01:02:03 Main topic
(1:30:00) Wrap up
Not a chapter: 01:00 mention mid-sentence.
`
	metadata := `{"id":"dQw4w9WgXcQ","title":"Fake Video Title","description":` + jsonString(description) + `,"uploader":"Fake Channel","duration":5400}`
	ytdlp, _ := writeFakeYTDLPWith(t, metadata, "", "")
	w := New(st, ytdlp, slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Process(context.Background(), id)

	ep, _ := st.Get(id)
	if ep.Status != store.StatusReady {
		t.Fatalf("status = %q, error = %q", ep.Status, ep.Error)
	}
	if ep.TranscriptFile != "" {
		t.Fatalf("unexpected transcript: %q", ep.TranscriptFile)
	}
	chapters := readChapters(t, filepath.Join(st.MediaDir(), id+".json"))
	want := []float64{0, 3723, 5400}
	if len(chapters) != len(want) {
		t.Fatalf("chapters = %+v", chapters)
	}
	for i, start := range want {
		if chapters[i].StartTime != start {
			t.Fatalf("chapter %d start = %v, want %v", i, chapters[i].StartTime, start)
		}
	}
}

func TestProcessWithoutCaptionsOrChaptersStillSucceeds(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "episode4"
	if err := st.Add(store.Episode{
		ID:        id,
		SourceURL: "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		Status:    store.StatusQueued,
	}); err != nil {
		t.Fatal(err)
	}

	metadata := `{"id":"dQw4w9WgXcQ","title":"No extras","description":"Just a description","uploader":"Fake Channel","duration":90,"subtitles":{},"automatic_captions":{}}`
	ytdlp, _ := writeFakeYTDLPWith(t, metadata, "", "")
	w := New(st, ytdlp, slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Process(context.Background(), id)

	ep, _ := st.Get(id)
	if ep.Status != store.StatusReady {
		t.Fatalf("status = %q, error = %q", ep.Status, ep.Error)
	}
	if ep.TranscriptFile != "" || ep.ChaptersFile != "" {
		t.Fatalf("unexpected extras: %+v", ep)
	}
}

func TestProcessRemovesStaleExtrasWhenRetryHasNone(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "episode5"
	if err := st.Add(store.Episode{
		ID:        id,
		SourceURL: "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		Status:    store.StatusQueued,
	}); err != nil {
		t.Fatal(err)
	}
	staleTranscript := filepath.Join(st.MediaDir(), id+".vtt")
	staleChapters := filepath.Join(st.MediaDir(), id+".json")
	for _, path := range []string{staleTranscript, staleChapters} {
		if err := os.WriteFile(path, []byte("stale"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	metadata := `{"id":"dQw4w9WgXcQ","title":"No extras","description":"Just a description","uploader":"Fake Channel","duration":90}`
	ytdlp, _ := writeFakeYTDLPWith(t, metadata, "", "")
	w := New(st, ytdlp, slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Process(context.Background(), id)

	ep, _ := st.Get(id)
	if ep.Status != store.StatusReady {
		t.Fatalf("status = %q, error = %q", ep.Status, ep.Error)
	}
	for _, path := range []string{staleTranscript, staleChapters} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("stale file %s survived: %v", path, err)
		}
	}
}

func TestNormalizeChaptersStartsWithIntro(t *testing.T) {
	got := normalizeChapters([]chapter{
		{StartTime: 30, Title: "Start"},
		{StartTime: 90, Title: "Middle"},
		{StartTime: 150, Title: "End"},
	})
	if len(got) != 4 {
		t.Fatalf("chapters = %+v", got)
	}
	if got[0].StartTime != 0 || got[0].Title != "Intro" {
		t.Fatalf("first chapter = %+v, want Intro at 0", got[0])
	}
	if got[1].StartTime != 30 || got[1].Title != "Start" {
		t.Fatalf("second chapter = %+v", got[1])
	}
}

func TestParseDescriptionChapters(t *testing.T) {
	got := parseDescriptionChapters(`Intro
00:00 Start
1:23 Topic
01:02:03 - Third
[00:05] Bracket
(1:02:03) Paren
00:10
Watch at 00:20 for more
`, 0)
	want := []chapterJSON{
		{StartTime: 0, Title: "Start"},
		{StartTime: 5, Title: "Bracket"},
		{StartTime: 83, Title: "Topic"},
		{StartTime: 3723, Title: "Third"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].StartTime != want[i].StartTime || got[i].Title != want[i].Title {
			t.Fatalf("chapter %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

type chapterJSON struct {
	StartTime float64 `json:"startTime"`
	Title     string  `json:"title"`
}

func readChapters(t *testing.T, path string) []chapterJSON {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Version  string        `json:"version"`
		Chapters []chapterJSON `json:"chapters"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if file.Version != "1.2.0" {
		t.Fatalf("chapters version = %q", file.Version)
	}
	return file.Chapters
}

func readArgs(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func containsArg(args, want string) bool {
	for _, line := range strings.Split(args, "\n") {
		if line == want {
			return true
		}
	}
	return false
}

func jsonString(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}

func writeFakeYTDLPWith(t *testing.T, metadata, subtitleSuffix, subtitle string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "yt-dlp")
	argsPath := filepath.Join(dir, "args.log")
	subtitlePath := filepath.Join(dir, "subtitle.fixture")
	if err := os.WriteFile(subtitlePath, []byte(subtitle), 0o644); err != nil {
		t.Fatal(err)
	}

	script := `#!/bin/sh
printf '%s\n' "$@" >> ` + shellQuote(argsPath) + `
for a in "$@"; do
  if [ "$a" = "--dump-single-json" ]; then
    cat <<'JSON'
` + metadata + `
JSON
    exit 0
  fi
done
out=""
prev=""
sub=""
for a in "$@"; do
  if [ "$prev" = "--output" ]; then out="$a"; fi
  if [ "$prev" = "--sub-langs" ]; then sub="$a"; fi
  prev="$a"
done
base=$(printf '%s' "$out" | sed 's/%(ext)s//')
if [ -n ` + shellQuote(subtitleSuffix) + ` ]; then
  cp ` + shellQuote(subtitlePath) + ` "${base}${sub}` + subtitleSuffix + `"
fi
printf 'fake mp3 data' > "${base}mp3"
printf 'fake jpg data' > "${base}jpg"
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, argsPath
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func writeFakeYTDLP(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "yt-dlp")
	script := `#!/bin/sh
for a in "$@"; do
  if [ "$a" = "--dump-single-json" ]; then
    cat <<'JSON'
{"id":"dQw4w9WgXcQ","title":"Fake Video Title","description":"Fake description","uploader":"Fake Channel","duration":90.4,"webpage_url":"https://www.youtube.com/watch?v=dQw4w9WgXcQ","thumbnail":"https://img.example.com/thumb.jpg"}
JSON
    exit 0
  fi
done
out=""
prev=""
for a in "$@"; do
  if [ "$prev" = "--output" ]; then out="$a"; fi
  prev="$a"
done
base=$(printf '%s' "$out" | sed 's/%(ext)s//')
printf 'fake mp3 data' > "${base}mp3"
printf 'fake jpg data' > "${base}jpg"
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeFailingYTDLP(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "yt-dlp")
	script := "#!/bin/sh\necho 'ERROR: unsupported URL' >&2\nexit 1\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}
