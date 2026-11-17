package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenEmpty(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if got := st.List(); len(got) != 0 {
		t.Fatalf("expected empty store, got %d episodes", len(got))
	}
	for _, sub := range []string{"media", "images", "tmp"} {
		if fi, err := os.Stat(filepath.Join(dir, sub)); err != nil || !fi.IsDir() {
			t.Fatalf("expected directory %s: %v", sub, err)
		}
	}
}

func TestAddPersistsAndReopens(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ep := Episode{
		ID:        "abc123",
		SourceURL: "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		Title:     "An episode",
		Published: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Status:    StatusReady,
		MediaFile: "abc123.mp3",
		SizeBytes: 4096,
	}
	if err := st.Add(ep); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := st.Add(ep); err == nil {
		t.Fatal("expected duplicate add to fail")
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reopened.Get("abc123")
	if !ok {
		t.Fatal("episode missing after reopen")
	}
	if got.Title != ep.Title || got.Status != ep.Status || got.SizeBytes != ep.SizeBytes {
		t.Fatalf("episode mismatch after reopen: %+v", got)
	}
}

func TestUpdateAndDelete(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Add(Episode{ID: "one", SourceURL: "https://example.com/1", Status: StatusQueued}); err != nil {
		t.Fatal(err)
	}

	updated, err := st.Update("one", func(ep *Episode) {
		ep.Status = StatusFailed
		ep.Error = "boom"
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.Status != StatusFailed || updated.Error != "boom" {
		t.Fatalf("unexpected update result: %+v", updated)
	}

	if _, err := st.Update("missing", func(*Episode) {}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	deleted, err := st.Delete("one")
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if deleted.ID != "one" {
		t.Fatalf("unexpected delete result: %+v", deleted)
	}
	if _, ok := st.Get("one"); ok {
		t.Fatal("episode still present after delete")
	}
	if _, err := st.Delete("one"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on second delete, got %v", err)
	}
}

func TestListNewestFirst(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, id := range []string{"old", "new", "middle"} {
		if err := st.Add(Episode{ID: id, SourceURL: "https://example.com/" + id, Published: base.Add(time.Duration(i) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	got := st.List()
	want := []string{"middle", "new", "old"}
	for i := range want {
		if got[i].ID != want[i] {
			t.Fatalf("position %d: got %q want %q", i, got[i].ID, want[i])
		}
	}
}

func TestRequeueInterrupted(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for id, status := range map[string]Status{
		"working": StatusWorking,
		"queued":  StatusQueued,
		"ready":   StatusReady,
		"failed":  StatusFailed,
	} {
		if err := st.Add(Episode{ID: id, SourceURL: "https://example.com/" + id, Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := st.RequeueInterrupted()
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 {
		t.Fatalf("expected 2 requeued episodes, got %v", ids)
	}
	for _, id := range ids {
		ep, _ := st.Get(id)
		if ep.Status != StatusQueued {
			t.Fatalf("%s has status %q, want queued", id, ep.Status)
		}
	}
	ready, _ := st.Get("ready")
	if ready.Status != StatusReady {
		t.Fatalf("ready episode was modified: %+v", ready)
	}
}

func TestNextQueuedIsOldestFirst(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.NextQueued(); ok {
		t.Fatal("empty store returned a queued episode")
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, ep := range []Episode{
		{ID: "newer", Status: StatusQueued, Published: base.Add(2 * time.Hour)},
		{ID: "ready", Status: StatusReady, Published: base},
		{ID: "older", Status: StatusQueued, Published: base.Add(time.Hour)},
	} {
		if err := st.Add(ep); err != nil {
			t.Fatalf("add %d: %v", i, err)
		}
	}
	next, ok := st.NextQueued()
	if !ok || next.ID != "older" {
		t.Fatalf("next = %q, %v; want older", next.ID, ok)
	}
}

func TestEpisodesWithoutKindLoadAsVideos(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"episodes":[{"id":"old","feedId":"f","sourceUrl":"https://www.youtube.com/watch?v=dQw4w9WgXcQ","title":"Old","published":"2026-01-01T00:00:00Z","status":"ready"}]}`
	if err := os.WriteFile(filepath.Join(dir, "episodes.json"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ep, _ := st.Get("old")
	if ep.Kind != KindVideo {
		t.Fatalf("kind = %q, want %q", ep.Kind, KindVideo)
	}
}

func TestAddDefaultsKindToVideo(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Add(Episode{ID: "e", SourceURL: "https://example.com/v"}); err != nil {
		t.Fatal(err)
	}
	if ep, _ := st.Get("e"); ep.Kind != KindVideo {
		t.Fatalf("kind = %q", ep.Kind)
	}
}
