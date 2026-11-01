// Package feed renders ready episodes as a private podcast RSS feed.
package feed

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/eduncan911/podcast"

	"github.com/carterworks/podmaker/internal/store"
)

const genericDescription = "Audio from YouTube."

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

	now := time.Now().UTC()
	p := podcast.New(
		clean(opts.Title),
		siteURL+"/",
		clean(opts.Description),
		&now,
		&now,
	)
	p.Language = opts.Language
	p.IExplicit = "false"
	if author := clean(opts.Author); author != "" {
		p.IAuthor = author
	}
	if opts.Email != "" {
		p.IOwner = &podcast.Author{Name: clean(opts.Author), Email: opts.Email}
	}
	p.AddAtomLink(opts.FeedURL)
	p.AddCategory(opts.Category, nil)
	p.AddSummary(clean(opts.Description))
	if opts.CoverURL != "" {
		p.AddImage(opts.CoverURL)
	}

	for _, ep := range ready {
		title := clean(ep.Title)
		if title == "" {
			title = "Untitled episode"
		}
		description := clean(ep.Description)
		if description == "" {
			description = genericDescription
		}
		link := ep.SourceURL
		if link == "" {
			link = siteURL + "/"
		}
		guid := ep.SourceURL
		if guid == "" {
			guid = mediaURL(siteURL, opts.Token, ep)
		}

		item := podcast.Item{
			Title:       title,
			Link:        link,
			Description: description,
			GUID:        guid,
			IAuthor:     clean(ep.Author),
			IExplicit:   "false",
		}
		item.AddEnclosure(mediaURL(siteURL, opts.Token, ep), podcast.MP3, ep.SizeBytes)
		published := ep.Published
		item.AddPubDate(&published)
		item.AddDuration(int64(ep.DurationSeconds))
		item.AddSummary(description)
		// Episode artwork deliberately inherits the channel image below.
		// YouTube thumbnails are 16:9 and too small for Apple's podcast artwork
		// rules, so they stay in the web UI rather than the feed.

		if _, err := p.AddItem(item); err != nil {
			return nil, fmt.Errorf("add feed item %q: %w", ep.ID, err)
		}
	}

	return p.Bytes(), nil
}

func mediaURL(siteURL, token string, ep store.Episode) string {
	return siteURL + "/media/" + url.PathEscape(token) + "/" + url.PathEscape(ep.MediaFile)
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
