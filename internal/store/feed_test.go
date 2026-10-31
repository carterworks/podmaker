package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEnsureDefaultFeedCreatesAndMigrates(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Add(Episode{
		ID:        "orphan",
		SourceURL: "https://example.com/video",
		Title:     "Old episode",
		Status:    StatusReady,
		MediaFile: "orphan.mp3",
	}); err != nil {
		t.Fatal(err)
	}

	seed := Feed{
		Token:       "seededtoken",
		Title:       "Default Feed",
		Description: "The original feed",
		Author:      "Carter",
		Created:     time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	defaultFeed, err := st.EnsureDefaultFeed(seed)
	if err != nil {
		t.Fatalf("EnsureDefaultFeed: %v", err)
	}
	if defaultFeed.ID == "" {
		t.Fatal("default feed has no ID")
	}
	if defaultFeed.Token != "seededtoken" {
		t.Fatalf("token = %q", defaultFeed.Token)
	}

	ep, _ := st.Get("orphan")
	if ep.FeedID != defaultFeed.ID {
		t.Fatalf("orphan feed ID = %q, want %q", ep.FeedID, defaultFeed.ID)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reopened.GetFeedByToken("seededtoken")
	if !ok {
		t.Fatal("default feed did not persist")
	}
	if got.Title != "Default Feed" || got.Description != "The original feed" {
		t.Fatalf("unexpected default feed: %+v", got)
	}
	ep, _ = reopened.Get("orphan")
	if ep.FeedID != got.ID {
		t.Fatalf("orphan feed ID not persisted: %q", ep.FeedID)
	}
}

func TestEnsureDefaultFeedKeepsExistingFeeds(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	created, err := st.AddFeed(Feed{Title: "Existing", Description: "Already here"})
	if err != nil {
		t.Fatal(err)
	}

	returned, err := st.EnsureDefaultFeed(Feed{Token: "seedtoken", Title: "Seed"})
	if err != nil {
		t.Fatal(err)
	}
	if returned.ID != created.ID || returned.Title != "Existing" {
		t.Fatalf("existing feed was replaced: %+v", returned)
	}
	if feeds := st.ListFeeds(); len(feeds) != 1 {
		t.Fatalf("expected 1 feed, got %d", len(feeds))
	}
}

func TestAddFeedAndUpdate(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	first, err := st.AddFeed(Feed{Title: "Field Notes", Description: "A show"})
	if err != nil {
		t.Fatalf("AddFeed: %v", err)
	}
	if first.ID == "" || len(first.Token) < 16 {
		t.Fatalf("feed not initialized: %+v", first)
	}
	second, err := st.AddFeed(Feed{Title: "Second"})
	if err != nil {
		t.Fatal(err)
	}
	if first.Token == second.Token {
		t.Fatal("feed tokens are not unique")
	}
	info, err := os.Stat(filepath.Join(dir, "feeds.json"))
	if err != nil {
		t.Fatalf("stat feeds file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("feeds file mode = %o, want 600", info.Mode().Perm())
	}
	if _, ok := st.GetFeed(first.ID); !ok {
		t.Fatal("feed missing by ID")
	}
	if _, ok := st.GetFeedByToken(first.Token); !ok {
		t.Fatal("feed missing by token")
	}

	if err := st.Add(Episode{ID: "one", FeedID: first.ID, SourceURL: "https://example.com/1", Status: StatusReady}); err != nil {
		t.Fatal(err)
	}
	if got := st.ListByFeed(first.ID); len(got) != 1 || got[0].ID != "one" {
		t.Fatalf("ListByFeed = %+v", got)
	}
	if got := st.ListByFeed(second.ID); len(got) != 0 {
		t.Fatalf("expected no episodes in second feed, got %d", len(got))
	}

	updated, err := st.UpdateFeed(first.ID, func(feed *Feed) {
		feed.Title = "Renamed"
		feed.ImageFile = "feed-art.jpg"
	})
	if err != nil {
		t.Fatalf("UpdateFeed: %v", err)
	}
	if updated.Title != "Renamed" || updated.ImageFile != "feed-art.jpg" {
		t.Fatalf("unexpected update: %+v", updated)
	}
	if _, err := st.UpdateFeed("missing", func(*Feed) {}); !errors.Is(err, ErrFeedNotFound) {
		t.Fatalf("expected ErrFeedNotFound, got %v", err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reopened.GetFeed(first.ID)
	if !ok || got.Title != "Renamed" || got.ImageFile != "feed-art.jpg" {
		t.Fatalf("update did not persist: %+v", got)
	}
}

func TestListFeedsOldestFirst(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, title := range []string{"old", "new", "middle"} {
		if _, err := st.AddFeed(Feed{Title: title, Created: base.Add(time.Duration(i) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	feeds := st.ListFeeds()
	want := []string{"old", "new", "middle"}
	for i := range want {
		if feeds[i].Title != want[i] {
			t.Fatalf("position %d: got %q want %q", i, feeds[i].Title, want[i])
		}
	}
}
