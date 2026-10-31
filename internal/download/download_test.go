package download

import (
	"context"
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
