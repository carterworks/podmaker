package feed

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"

	"github.com/carterworks/podmaker/internal/store"
)

type parsedFeed struct {
	XMLName xml.Name `xml:"rss"`
	Channel struct {
		Title       string `xml:"title"`
		Description string `xml:"description"`
		Link        string `xml:"link"`
		Image       struct {
			URL string `xml:"url"`
		} `xml:"image"`
		Items []struct {
			Title     string `xml:"title"`
			GUID      string `xml:"guid"`
			Link      string `xml:"link"`
			PubDate   string `xml:"pubDate"`
			Duration  string `xml:"duration"`
			Enclosure struct {
				URL    string `xml:"url,attr"`
				Length string `xml:"length,attr"`
				Type   string `xml:"type,attr"`
			} `xml:"enclosure"`
			Image struct {
				HREF string `xml:"href,attr"`
			} `xml:"http://www.itunes.com/dtds/podcast-1.0.dtd image"`
			ITunesAuthor string `xml:"http://www.itunes.com/dtds/podcast-1.0.dtd author"`
			Transcript   struct {
				URL      string `xml:"url,attr"`
				Type     string `xml:"type,attr"`
				Language string `xml:"language,attr"`
				Rel      string `xml:"rel,attr"`
			} `xml:"https://podcastindex.org/namespace/1.0 transcript"`
			Chapters struct {
				URL  string `xml:"url,attr"`
				Type string `xml:"type,attr"`
			} `xml:"https://podcastindex.org/namespace/1.0 chapters"`
		} `xml:"item"`
	} `xml:"channel"`
}

func testOption() Options {
	return Options{
		Title:       "My Podcast",
		Description: "Private listens",
		Author:      "Carter",
		Email:       "carter@example.com",
		Language:    "en-us",
		SiteURL:     "https://pod.example.com",
		FeedURL:     "https://pod.example.com/feed/secret.xml",
		Token:       "secret",
		Category:    "Technology",
	}
}

func parse(t *testing.T, data []byte) parsedFeed {
	t.Helper()
	var f parsedFeed
	if err := xml.Unmarshal(data, &f); err != nil {
		t.Fatalf("feed is not valid XML: %v\n%s", err, data)
	}
	return f
}

func TestBuildFeed(t *testing.T) {
	opts := testOption()
	opts.CoverURL = "https://pod.example.com/images/secret/cover.jpg"
	eps := []store.Episode{
		{
			ID:              "new",
			SourceURL:       "https://www.youtube.com/watch?v=abc",
			SourceID:        "abc",
			Title:           "New <Episode> & Friends",
			Description:     "A talk about code.",
			Author:          "Some Channel",
			DurationSeconds: 3725,
			Published:       time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC),
			Status:          store.StatusReady,
			MediaFile:       "new.mp3",
			ImageFile:       "new.jpg",
			SizeBytes:       1234567,
		},
		{
			ID:        "old",
			SourceURL: "https://www.youtube.com/watch?v=def",
			SourceID:  "def",
			Title:     "Old Episode",
			Published: time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC),
			Status:    store.StatusReady,
			MediaFile: "old.mp3",
			SizeBytes: 222,
		},
		{
			ID:        "failed",
			Title:     "Should not appear",
			Status:    store.StatusFailed,
			MediaFile: "failed.mp3",
		},
	}
	data, err := Build(eps, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	f := parse(t, data)

	if f.Channel.Title != "My Podcast" || f.Channel.Description != "Private listens" {
		t.Fatalf("unexpected channel: %+v", f.Channel)
	}
	if !strings.Contains(string(data), "<atom:link") || !strings.Contains(string(data), `href="`+opts.FeedURL+`"`) {
		t.Fatalf("missing atom self link:\n%s", data)
	}
	if strings.Count(string(data), "<itunes:explicit>false</itunes:explicit>") != 3 {
		t.Fatalf("expected explicit tags on channel and both items:\n%s", data)
	}
	if f.Channel.Image.URL != opts.CoverURL {
		t.Fatalf("unexpected cover: %q", f.Channel.Image.URL)
	}
	if len(f.Channel.Items) != 2 {
		t.Fatalf("expected 2 feed items, got %d", len(f.Channel.Items))
	}

	item := f.Channel.Items[0]
	if item.Title != "New <Episode> & Friends" {
		t.Fatalf("title not round-tripped: %q", item.Title)
	}
	if item.GUID != "https://www.youtube.com/watch?v=abc" {
		t.Fatalf("unexpected guid: %q", item.GUID)
	}
	if item.Enclosure.URL != "https://pod.example.com/media/secret/new.mp3" {
		t.Fatalf("unexpected enclosure: %q", item.Enclosure.URL)
	}
	if item.Enclosure.Type != "audio/mpeg" || item.Enclosure.Length != "1234567" {
		t.Fatalf("unexpected enclosure attrs: %+v", item.Enclosure)
	}
	if item.Duration != "1:02:05" {
		t.Fatalf("unexpected duration: %q", item.Duration)
	}
	if item.Image.HREF != "https://pod.example.com/images/secret/cover.jpg" {
		t.Fatalf("unexpected item image: %q", item.Image.HREF)
	}
	if f.Channel.Items[1].GUID != "https://www.youtube.com/watch?v=def" {
		t.Fatalf("items not newest first: %+v", f.Channel.Items)
	}
}

func TestBuildAdvertisesTranscriptsAndChapters(t *testing.T) {
	opts := testOption()
	eps := []store.Episode{
		{
			ID:                 "with-extras",
			SourceURL:          "https://www.youtube.com/watch?v=abc",
			Title:              "With extras",
			Published:          time.Now(),
			Status:             store.StatusReady,
			MediaFile:          "with-extras.mp3",
			TranscriptFile:     "with-extras.vtt",
			TranscriptLanguage: "en",
			ChaptersFile:       "with-extras.json",
			SizeBytes:          10,
		},
		{
			ID:        "plain",
			SourceURL: "https://www.youtube.com/watch?v=def",
			Title:     "Plain",
			Published: time.Now().Add(-time.Hour),
			Status:    store.StatusReady,
			MediaFile: "plain.mp3",
			SizeBytes: 10,
		},
	}
	data, err := Build(eps, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !strings.Contains(string(data), `xmlns:podcast="https://podcastindex.org/namespace/1.0"`) {
		t.Fatalf("missing podcast namespace:\n%s", data)
	}
	f := parse(t, data)
	withExtras := f.Channel.Items[0]
	if withExtras.Transcript.URL != "https://pod.example.com/media/secret/with-extras.vtt" {
		t.Fatalf("unexpected transcript URL: %q", withExtras.Transcript.URL)
	}
	if withExtras.Transcript.Type != "text/vtt" || withExtras.Transcript.Language != "en" || withExtras.Transcript.Rel != "captions" {
		t.Fatalf("unexpected transcript attrs: %+v", withExtras.Transcript)
	}
	if withExtras.Chapters.URL != "https://pod.example.com/media/secret/with-extras.json" {
		t.Fatalf("unexpected chapters URL: %q", withExtras.Chapters.URL)
	}
	if withExtras.Chapters.Type != "application/json+chapters" {
		t.Fatalf("unexpected chapters type: %q", withExtras.Chapters.Type)
	}
	plain := f.Channel.Items[1]
	if plain.Transcript.URL != "" || plain.Chapters.URL != "" {
		t.Fatalf("plain episode has extra tags: %+v", plain)
	}
}

func TestBuildVersionsExtrasWithoutChangingEnclosure(t *testing.T) {
	opts := testOption()
	opts.Versions = map[string]string{
		"with-extras.vtt":  "111",
		"with-extras.json": "222",
	}
	eps := []store.Episode{
		{
			ID:             "with-extras",
			SourceURL:      "https://www.youtube.com/watch?v=abc",
			Title:          "With extras",
			Published:      time.Now(),
			Status:         store.StatusReady,
			MediaFile:      "with-extras.mp3",
			TranscriptFile: "with-extras.vtt",
			ChaptersFile:   "with-extras.json",
			SizeBytes:      10,
		},
	}
	data, err := Build(eps, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	body := string(data)
	for _, want := range []string{
		`<enclosure url="https://pod.example.com/media/secret/with-extras.mp3"`,
		`<podcast:transcript url="https://pod.example.com/media/secret/with-extras.vtt?v=111"`,
		`<podcast:chapters url="https://pod.example.com/media/secret/with-extras.json?v=222"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("feed missing %q:\n%s", want, body)
		}
	}
}

func TestBuildWritesChaptersIntoShowNotes(t *testing.T) {
	opts := testOption()
	opts.Chapters = map[string][]Chapter{
		"with-chapters": {
			{StartTime: 0, Title: "Intro"},
			{StartTime: 61, Title: "The problem"},
			{StartTime: 3661, Title: "Wrap up"},
		},
	}
	eps := []store.Episode{
		{
			ID:        "with-chapters",
			SourceURL: "https://www.youtube.com/watch?v=abc",
			Title:     "With chapters",
			Published: time.Now(),
			Status:    store.StatusReady,
			MediaFile: "with-chapters.mp3",
			SizeBytes: 10,
		},
	}
	data, err := Build(eps, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	want := "Chapters:\n00:00:00 Intro\n00:01:01 The problem\n01:01:01 Wrap up"
	if !strings.Contains(string(data), want) {
		t.Fatalf("show notes missing chapters %q:\n%s", want, data)
	}
}

func TestBuildAddsIntroChapterWhenSourceStartsLate(t *testing.T) {
	opts := testOption()
	opts.Chapters = map[string][]Chapter{
		"late": {
			{StartTime: 30, Title: "First topic"},
			{StartTime: 90, Title: "Second topic"},
		},
	}
	eps := []store.Episode{
		{
			ID:        "late",
			SourceURL: "https://www.youtube.com/watch?v=abc",
			Title:     "Late chapters",
			Published: time.Now(),
			Status:    store.StatusReady,
			MediaFile: "late.mp3",
			SizeBytes: 10,
		},
	}
	data, err := Build(eps, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !strings.Contains(string(data), "Chapters:\n00:00:00 Intro\n00:00:30 First topic") {
		t.Fatalf("show notes missing intro chapter:\n%s", data)
	}
}

func TestBuildDoesNotDuplicateExistingDescriptionChapters(t *testing.T) {
	opts := testOption()
	opts.Chapters = map[string][]Chapter{
		"with-chapters": {
			{StartTime: 0, Title: "Intro"},
			{StartTime: 60, Title: "Main topic"},
			{StartTime: 120, Title: "Wrap up"},
		},
	}
	eps := []store.Episode{
		{
			ID:          "with-chapters",
			SourceURL:   "https://www.youtube.com/watch?v=abc",
			Title:       "With chapters",
			Description: "Timestamps\n\n0:00 - Intro\n1:00 - Main topic\n2:00 - Wrap up",
			Published:   time.Now(),
			Status:      store.StatusReady,
			MediaFile:   "with-chapters.mp3",
			SizeBytes:   10,
		},
	}
	data, err := Build(eps, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if strings.Contains(string(data), "Chapters:\n00:00:00 Intro") {
		t.Fatalf("show notes duplicated the existing chapter list:\n%s", data)
	}
}

func TestBuildEmptyFeed(t *testing.T) {
	data, err := Build(nil, testOption())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	f := parse(t, data)
	if len(f.Channel.Items) != 0 {
		t.Fatalf("expected no items, got %d", len(f.Channel.Items))
	}
	if f.Channel.Title != "My Podcast" {
		t.Fatalf("unexpected title: %q", f.Channel.Title)
	}
}

func TestBuildStripsInvalidXMLCharacters(t *testing.T) {
	ep := store.Episode{
		ID:          "ep",
		SourceURL:   "https://example.com/video",
		Title:       "Bell \x07 and \x00null",
		Description: "Control \x1b char",
		Published:   time.Now(),
		Status:      store.StatusReady,
		MediaFile:   "ep.mp3",
		SizeBytes:   10,
	}
	data, err := Build([]store.Episode{ep}, testOption())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	f := parse(t, data)
	if strings.ContainsAny(f.Channel.Items[0].Title, "\x07\x00") {
		t.Fatalf("invalid characters survived: %q", f.Channel.Items[0].Title)
	}
}

func TestBuildFallsBackToGenericDescription(t *testing.T) {
	ep := store.Episode{
		ID:        "ep",
		SourceURL: "https://example.com/video",
		Title:     "Only a title",
		Published: time.Now(),
		Status:    store.StatusReady,
		MediaFile: "ep.mp3",
		SizeBytes: 10,
	}
	data, err := Build([]store.Episode{ep}, testOption())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !strings.Contains(string(data), "<description>Audio from YouTube.</description>") {
		t.Fatalf("expected generic description fallback:\n%s", data)
	}
	f := parse(t, data)
	if f.Channel.Items[0].ITunesAuthor != "Carter" {
		t.Fatalf("item author = %q, want channel author", f.Channel.Items[0].ITunesAuthor)
	}
}

func TestBuildGivesPastedTextAStableNonPermalinkGUID(t *testing.T) {
	ep := store.Episode{
		ID:        "txt1",
		Kind:      store.KindArticle,
		Title:     "My notes",
		Published: time.Now(),
		Status:    store.StatusReady,
		MediaFile: "txt1.mp3",
		SizeBytes: 10,
	}
	data, err := Build([]store.Episode{ep}, testOption())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !strings.Contains(string(data), `<guid isPermaLink="false">podmaker:episode:txt1</guid>`) {
		t.Fatalf("expected a stable episode GUID:\n%s", data)
	}
	if !strings.Contains(string(data), "<description>Narrated by PodMaker.</description>") {
		t.Fatalf("expected the article description fallback:\n%s", data)
	}
	if f := parse(t, data); f.Channel.Items[0].Link != "https://pod.example.com/" {
		t.Fatalf("link = %q", f.Channel.Items[0].Link)
	}
}

func TestBuildKeepsSourceURLGUIDs(t *testing.T) {
	ep := store.Episode{ID: "v", SourceURL: "https://www.youtube.com/watch?v=dQw4w9WgXcQ", Published: time.Now(), Status: store.StatusReady, MediaFile: "v.mp3"}
	data, _ := Build([]store.Episode{ep}, testOption())
	if !strings.Contains(string(data), "<guid>https://www.youtube.com/watch?v=dQw4w9WgXcQ</guid>") {
		t.Fatalf("existing GUIDs must not change:\n%s", data)
	}
}
