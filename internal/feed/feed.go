// Package feed renders ready episodes as a private podcast RSS feed.
package feed

import (
	"encoding/xml"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/carterworks/podmaker/internal/store"
)

const (
	genericDescription = "Audio from YouTube."
	articleDescription = "Narrated by PodMaker."
	atomNamespace      = "http://www.w3.org/2005/Atom"
	itunesNamespace    = "http://www.itunes.com/dtds/podcast-1.0.dtd"
	podcastNamespace   = "https://podcastindex.org/namespace/1.0"
)

type Options struct {
	Title       string
	Description string
	Author      string
	Email       string
	Language    string
	Category    string
	SiteURL     string
	FeedURL     string
	Token       string
	CoverURL    string
	Chapters    map[string][]Chapter
	Versions    map[string]string
}

// Chapter mirrors the Podcasting 2.0 chapters file for the parts the feed
// duplicates into show notes, where Apple Podcasts also looks for chapters.
type Chapter struct {
	StartTime float64
	Title     string
}

type rssDocument struct {
	XMLName   xml.Name   `xml:"rss"`
	Version   string     `xml:"version,attr"`
	AtomNS    string     `xml:"xmlns:atom,attr,omitempty"`
	ITunesNS  string     `xml:"xmlns:itunes,attr"`
	PodcastNS string     `xml:"xmlns:podcast,attr"`
	Channel   rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title            string           `xml:"title"`
	Link             string           `xml:"link"`
	Description      string           `xml:"description"`
	Category         string           `xml:"category,omitempty"`
	Generator        string           `xml:"generator,omitempty"`
	Language         string           `xml:"language,omitempty"`
	LastBuildDate    string           `xml:"lastBuildDate,omitempty"`
	PubDate          string           `xml:"pubDate,omitempty"`
	Image            *channelImage    `xml:"image,omitempty"`
	AtomLink         *atomLink        `xml:"atom:link,omitempty"`
	ITunesAuthor     string           `xml:"itunes:author,omitempty"`
	ITunesSummary    *cdata           `xml:"itunes:summary,omitempty"`
	ITunesImage      *itunesImage     `xml:"itunes:image,omitempty"`
	ITunesExplicit   string           `xml:"itunes:explicit,omitempty"`
	ITunesOwner      *itunesOwner     `xml:"itunes:owner,omitempty"`
	ITunesCategories []itunesCategory `xml:"itunes:category,omitempty"`
	Items            []rssItem        `xml:"item"`
}

type rssItem struct {
	Title          string             `xml:"title"`
	Link           string             `xml:"link"`
	Description    string             `xml:"description"`
	GUID           guid               `xml:"guid"`
	PubDate        string             `xml:"pubDate,omitempty"`
	Enclosure      enclosure          `xml:"enclosure"`
	ITunesAuthor   string             `xml:"itunes:author,omitempty"`
	ITunesExplicit string             `xml:"itunes:explicit,omitempty"`
	ITunesDuration string             `xml:"itunes:duration,omitempty"`
	ITunesSummary  *cdata             `xml:"itunes:summary,omitempty"`
	ITunesImage    *itunesImage       `xml:"itunes:image,omitempty"`
	Transcript     *podcastTranscript `xml:"podcast:transcript,omitempty"`
	Chapters       *podcastChapters   `xml:"podcast:chapters,omitempty"`
}

// guid omits isPermaLink for source URLs so existing GUIDs, and the
// subscriptions that track them, stay byte-for-byte the same.
type guid struct {
	Value       string `xml:",chardata"`
	IsPermaLink string `xml:"isPermaLink,attr,omitempty"`
}

type channelImage struct {
	URL   string `xml:"url"`
	Title string `xml:"title"`
	Link  string `xml:"link"`
}

type atomLink struct {
	HREF string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Type string `xml:"type,attr"`
}

type itunesImage struct {
	HREF string `xml:"href,attr"`
}

type itunesOwner struct {
	Name  string `xml:"itunes:name"`
	Email string `xml:"itunes:email"`
}

type itunesCategory struct {
	Text       string           `xml:"text,attr"`
	Categories []itunesCategory `xml:"itunes:category,omitempty"`
}

type enclosure struct {
	URL    string `xml:"url,attr"`
	Length string `xml:"length,attr"`
	Type   string `xml:"type,attr"`
}

type podcastTranscript struct {
	URL      string `xml:"url,attr"`
	Type     string `xml:"type,attr"`
	Language string `xml:"language,attr,omitempty"`
	Rel      string `xml:"rel,attr,omitempty"`
}

type podcastChapters struct {
	URL  string `xml:"url,attr"`
	Type string `xml:"type,attr"`
}

type cdata struct {
	Text string `xml:",cdata"`
}

// Build returns an RSS document containing only episodes with playable media.
func Build(episodes []store.Episode, opts Options) ([]byte, error) {
	siteURL := strings.TrimRight(opts.SiteURL, "/")

	ready := make([]store.Episode, 0, len(episodes))
	for _, ep := range episodes {
		if ep.Status == store.StatusReady && ep.MediaFile != "" {
			ready = append(ready, ep)
		}
	}
	sort.Slice(ready, func(i, j int) bool {
		return ready[i].Published.After(ready[j].Published)
	})

	now := time.Now().UTC().Format(time.RFC1123Z)
	doc := rssDocument{
		Version:   "2.0",
		ITunesNS:  itunesNamespace,
		PodcastNS: podcastNamespace,
		Channel: rssChannel{
			Title:       clean(opts.Title),
			Link:        siteURL + "/",
			Description: clean(opts.Description),
			Generator:   "PodMaker",
			Language:    opts.Language,
			PubDate:     now,
			Image: &channelImage{
				URL:   opts.CoverURL,
				Title: clean(opts.Title),
				Link:  siteURL + "/",
			},
			ITunesExplicit: "false",
		},
	}
	if opts.FeedURL != "" {
		doc.AtomNS = atomNamespace
		doc.Channel.AtomLink = &atomLink{
			HREF: opts.FeedURL,
			Rel:  "self",
			Type: "application/rss+xml",
		}
	}
	if opts.CoverURL == "" {
		doc.Channel.Image = nil
	}
	if author := clean(opts.Author); author != "" {
		doc.Channel.ITunesAuthor = author
		if opts.Email != "" {
			doc.Channel.ITunesOwner = &itunesOwner{Name: author, Email: opts.Email}
		}
	}
	if description := clean(opts.Description); description != "" {
		doc.Channel.ITunesSummary = &cdata{Text: description}
	}
	if opts.CoverURL != "" {
		doc.Channel.ITunesImage = &itunesImage{HREF: opts.CoverURL}
	}
	if category := clean(opts.Category); category != "" {
		doc.Channel.Category = category
		doc.Channel.ITunesCategories = []itunesCategory{{Text: category}}
	}

	for _, ep := range ready {
		title := clean(ep.Title)
		if title == "" {
			title = "Untitled episode"
		}
		description := clean(ep.Description)
		if description == "" && ep.Kind == store.KindArticle {
			description = articleDescription
		} else if description == "" {
			description = genericDescription
		}
		if chapters := opts.Chapters[ep.ID]; len(chapters) > 0 {
			description = appendChapters(description, chapters)
		}
		link := ep.SourceURL
		if link == "" {
			link = siteURL + "/"
		}
		id := guid{Value: ep.SourceURL}
		if id.Value == "" {
			id = guid{Value: "podmaker:episode:" + ep.ID, IsPermaLink: "false"}
		}

		published := ep.Published
		itemAuthor := clean(ep.Author)
		if itemAuthor == "" {
			itemAuthor = clean(opts.Author)
		}
		item := rssItem{
			Title:       title,
			Link:        link,
			Description: description,
			GUID:        id,
			PubDate:     published.Format(time.RFC1123Z),
			Enclosure: enclosure{
				URL:    mediaURL(siteURL, opts.Token, ep.MediaFile, ""),
				Length: strconv.FormatInt(ep.SizeBytes, 10),
				Type:   "audio/mpeg",
			},
			ITunesAuthor:   itemAuthor,
			ITunesExplicit: "false",
			ITunesDuration: formatDuration(int64(ep.DurationSeconds)),
			ITunesSummary:  &cdata{Text: description},
		}
		// Episode artwork deliberately inherits the channel image below.
		// YouTube thumbnails are 16:9 and too small for Apple's podcast artwork
		// rules, so they stay in the web UI rather than the feed.
		if opts.CoverURL != "" {
			item.ITunesImage = &itunesImage{HREF: opts.CoverURL}
		}
		if ep.TranscriptFile != "" {
			item.Transcript = &podcastTranscript{
				URL:      mediaURL(siteURL, opts.Token, ep.TranscriptFile, opts.Versions[ep.TranscriptFile]),
				Type:     "text/vtt",
				Language: ep.TranscriptLanguage,
				Rel:      "captions",
			}
		}
		if ep.ChaptersFile != "" {
			item.Chapters = &podcastChapters{
				URL:  mediaURL(siteURL, opts.Token, ep.ChaptersFile, opts.Versions[ep.ChaptersFile]),
				Type: "application/json+chapters",
			}
		}
		doc.Channel.Items = append(doc.Channel.Items, item)
	}

	data, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode feed: %w", err)
	}
	return append([]byte(xml.Header), append(data, '\n')...), nil
}

// appendChapters also puts the chapter list in the episode show notes. Apple
// Podcasts reads chapters from show notes as well as from podcast:chapters,
// which matters for feeds it does not ingest into its catalog.
func appendChapters(description string, chapters []Chapter) string {
	if strings.Contains(description, "\nChapters:\n") || descriptionHasChapters(description) {
		return description
	}

	entries := make([]Chapter, 0, len(chapters))
	for _, c := range chapters {
		title := clean(c.Title)
		if title == "" || c.StartTime < 0 {
			continue
		}
		entries = append(entries, Chapter{StartTime: c.StartTime, Title: title})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].StartTime < entries[j].StartTime
	})
	deduped := entries[:0]
	for _, c := range entries {
		if len(deduped) > 0 && deduped[len(deduped)-1].StartTime == c.StartTime {
			continue
		}
		deduped = append(deduped, c)
	}
	if len(deduped) == 0 {
		return description
	}
	if deduped[0].StartTime > 0 {
		deduped = append([]Chapter{{StartTime: 0, Title: "Intro"}}, deduped...)
	}

	var b strings.Builder
	b.WriteString(description)
	b.WriteString("\n\nChapters:\n")
	for _, c := range deduped {
		b.WriteString(formatChapterTime(c.StartTime))
		b.WriteString(" ")
		b.WriteString(c.Title)
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

var showNotesChapterPattern = regexp.MustCompile(`(?m)^\s*(?:\(\s*|\[\s*)?(?:\d{1,2}:)?\d{1,2}:\d{2}(?:\s*\)|\s*\])?\s*(?:[-–—:|]\s*|\s+)\S`)

func descriptionHasChapters(description string) bool {
	return len(showNotesChapterPattern.FindAllString(description, 3)) >= 2
}

func formatChapterTime(seconds float64) string {
	total := int(seconds + 0.5)
	return fmt.Sprintf("%02d:%02d:%02d", total/3600, total%3600/60, total%60)
}

func mediaURL(siteURL, token, name, version string) string {
	u := siteURL + "/media/" + url.PathEscape(token) + "/" + url.PathEscape(name)
	if version != "" {
		u += "?v=" + url.QueryEscape(version)
	}
	return u
}

func formatDuration(duration int64) string {
	if duration <= 0 {
		return ""
	}
	h := duration / 3600
	duration = duration % 3600
	m := duration / 60
	s := duration % 60
	if h > 9 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	if m > 9 {
		return fmt.Sprintf("%02d:%02d", m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

// clean removes characters that are invalid in XML 1.0 and trims outer space.
func clean(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return r
		case r < 0x20:
			return -1
		case r <= 0xD7FF:
			return r
		case r >= 0xE000 && r <= 0xFFFD:
			return r
		case r >= 0x10000 && r <= 0x10FFFF:
			return r
		}
		return -1
	}, s)
	return strings.TrimSpace(s)
}
