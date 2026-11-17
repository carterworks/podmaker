// Package narrate reads articles aloud: it extracts the text, synthesizes
// it chunk by chunk through a speech engine, and publishes one MP3 with a
// transcript and chapters timed from the exact length of every chunk.
package narrate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/carterworks/podmaker/internal/article"
	"github.com/carterworks/podmaker/internal/jobs"
	"github.com/carterworks/podmaker/internal/store"
	"github.com/carterworks/podmaker/internal/tts"
)

const (
	// A local engine on a small CPU runs at about real time, so a very long
	// article can take hours.
	jobTimeout = 8 * time.Hour
	maxChars   = 1500
	maxCover   = 10 << 20
)

type Narrator struct {
	store    *store.Store
	engines  map[string]tts.Engine
	defuddle string
	ffmpeg   string
	logger   *slog.Logger
}

func New(st *store.Store, engines []tts.Engine, defuddle, ffmpeg string, logger *slog.Logger) *Narrator {
	byID := make(map[string]tts.Engine, len(engines))
	for _, e := range engines {
		byID[e.Info().ID] = e
	}
	return &Narrator{store: st, engines: byID, defuddle: defuddle, ffmpeg: ffmpeg, logger: logger}
}

func (n *Narrator) Processor() jobs.Processor {
	return jobs.Processor{Run: n.run, Timeout: jobTimeout}
}

// WorkDir keeps synthesized chunks between attempts, so a retry after a
// failure only pays for the chunks that are missing.
func WorkDir(st *store.Store, id string) string {
	return filepath.Join(st.TempDir(), id+"-narration")
}

func (n *Narrator) run(ctx context.Context, ep store.Episode, report jobs.Report) error {
	cfg := ep.Narration
	if cfg == nil {
		return errors.New("episode has no narration settings")
	}
	engine, ok := n.engines[cfg.Engine]
	if !ok {
		return fmt.Errorf("speech engine %q is not configured", cfg.Engine)
	}

	a, err := n.load(ctx, ep)
	if err != nil {
		return err
	}
	if _, err := n.store.Update(ep.ID, func(e *store.Episode) {
		e.Title = a.Title
		e.Author = firstNonEmpty(a.Author, a.Site)
		e.Description = showNotes(a, ep.SourceURL)
	}); err != nil {
		return err
	}

	feedTitle := ""
	if feed, ok := n.store.GetFeed(ep.FeedID); ok {
		feedTitle = feed.Title
	}
	chunks := Plan(a, cfg.Intro, cfg.Outro, map[string]string{"feed": feedTitle}, maxChars)
	if len(chunks) == 0 {
		return errors.New("nothing to read aloud")
	}

	work := WorkDir(n.store, ep.ID)
	if err := os.MkdirAll(work, 0o755); err != nil {
		return fmt.Errorf("create work dir: %w", err)
	}
	paths, err := n.synthesize(ctx, engine, cfg, chunks, work, report)
	if err != nil {
		return err
	}

	pcmPath := filepath.Join(work, "narration.pcm")
	timeline, err := assemble(pcmPath, paths, chunks, cfg.Speed)
	if err != nil {
		return err
	}
	cover := n.cover(ctx, a.Image, work)
	mp3Path := filepath.Join(work, ep.ID+".mp3")
	if err := n.encode(ctx, pcmPath, cover, mp3Path, a, feedTitle); err != nil {
		return err
	}

	extras := map[string][]byte{ep.ID + ".vtt": timeline.transcript()}
	if chapters := timeline.chaptersJSON(a.Title); chapters != nil {
		extras[ep.ID+".json"] = chapters
	}
	if err := n.publish(ep.ID, mp3Path, cover, extras, timeline.duration); err != nil {
		return err
	}
	os.RemoveAll(work)
	n.logger.Info("article narrated", "id", ep.ID, "title", a.Title, "chunks", len(chunks), "seconds", int(timeline.duration.Seconds()))
	return nil
}

func (n *Narrator) load(ctx context.Context, ep store.Episode) (article.Article, error) {
	if ep.SourceURL != "" {
		return article.Extract(ctx, n.defuddle, ep.SourceURL)
	}
	text, err := os.ReadFile(filepath.Join(n.store.ArticleDir(), ep.ID+".txt"))
	if err != nil {
		return article.Article{}, fmt.Errorf("read pasted text: %w", err)
	}
	a := article.FromText(ep.Title, string(text))
	if len(a.Blocks) == 0 {
		return article.Article{}, errors.New("the pasted text has nothing to read aloud")
	}
	return a, nil
}

func (n *Narrator) synthesize(ctx context.Context, engine tts.Engine, cfg *store.Narration, chunks []Chunk, work string, report jobs.Report) ([]string, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	paths := make([]string, len(chunks))
	var mu sync.Mutex
	done := 0
	advance := func() {
		mu.Lock()
		done++
		p := jobs.Progress{Done: done, Total: len(chunks)}
		mu.Unlock()
		report(p)
	}
	report(jobs.Progress{Total: len(chunks)})

	slots := make(chan struct{}, max(engine.Info().Concurrency, 1))
	var wg sync.WaitGroup
	for i, c := range chunks {
		paths[i] = filepath.Join(work, chunkName(cfg, c.Text))
		if _, err := os.Stat(paths[i]); err == nil {
			advance()
			continue
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			pcm, err := engine.Synthesize(ctx, tts.Request{Model: cfg.Model, Voice: cfg.Voice, Input: c.Text, Speed: cfg.Speed})
			if err == nil {
				err = writeAtomic(paths[i], pcm)
			}
			if err != nil {
				cancel(err)
				return
			}
			advance()
		})
	}
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	return paths, nil
}

func chunkName(cfg *store.Narration, text string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{cfg.Engine, cfg.Model, cfg.Voice, strconv.FormatFloat(cfg.Speed, 'f', -1, 64), text}, "\x00")))
	return hex.EncodeToString(sum[:12]) + ".pcm"
}

type timeline struct {
	cues     []cue
	chapters []chapter
	duration time.Duration
}

type chapter struct {
	StartTime float64 `json:"startTime"`
	Title     string  `json:"title"`
}

// assemble joins the chunks and their pauses into one PCM file. Pauses are
// shortened along with the speech when the voice is sped up.
func assemble(dest string, paths []string, chunks []Chunk, speed float64) (timeline, error) {
	if speed <= 0 {
		speed = 1
	}
	out, err := os.Create(dest)
	if err != nil {
		return timeline{}, fmt.Errorf("create narration: %w", err)
	}
	defer out.Close()

	var tl timeline
	for i, c := range chunks {
		pcm, err := os.ReadFile(paths[i])
		if err != nil {
			return timeline{}, fmt.Errorf("read chunk: %w", err)
		}
		length := tts.Duration(pcm)
		if c.Heading {
			tl.chapters = append(tl.chapters, chapter{StartTime: tl.duration.Seconds(), Title: c.Text})
		}
		tl.cues = append(tl.cues, cuesFor(c.Text, tl.duration, length)...)
		silence := tts.Silence(time.Duration(float64(c.Pause) / speed))
		if _, err := out.Write(pcm); err != nil {
			return timeline{}, fmt.Errorf("write narration: %w", err)
		}
		if _, err := out.Write(silence); err != nil {
			return timeline{}, fmt.Errorf("write narration: %w", err)
		}
		tl.duration += length + tts.Duration(silence)
	}
	return tl, out.Close()
}

func (tl timeline) transcript() []byte {
	var b strings.Builder
	b.WriteString("WEBVTT\n\n")
	for _, c := range tl.cues {
		fmt.Fprintf(&b, "%s --> %s\n%s\n\n", timestamp(c.start), timestamp(c.end), c.text)
	}
	return []byte(b.String())
}

// chaptersJSON returns nil for articles without headings, where a single
// chapter would add nothing.
func (tl timeline) chaptersJSON(title string) []byte {
	if len(tl.chapters) == 0 {
		return nil
	}
	chapters := tl.chapters
	if chapters[0].StartTime > 0 {
		chapters = append([]chapter{{StartTime: 0, Title: title}}, chapters...)
	}
	data, _ := json.MarshalIndent(struct {
		Version  string    `json:"version"`
		Chapters []chapter `json:"chapters"`
	}{"1.2.0", chapters}, "", "  ")
	return append(data, '\n')
}

func timestamp(d time.Duration) string {
	ms := d.Milliseconds()
	return fmt.Sprintf("%02d:%02d:%02d.%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}

// cover fetches the article's lead image and normalizes it to a JPEG no
// wider than podcast artwork needs. A missing cover never fails narration.
func (n *Narrator) cover(ctx context.Context, imageURL, work string) string {
	if !strings.HasPrefix(imageURL, "https://") && !strings.HasPrefix(imageURL, "http://") {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
	if err != nil {
		return ""
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		n.logger.Warn("fetch article image", "error", err)
		return ""
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCover+1))
	if err != nil || resp.StatusCode != http.StatusOK || len(data) > maxCover ||
		!strings.HasPrefix(http.DetectContentType(data), "image/") {
		return ""
	}
	src := filepath.Join(work, "cover-source")
	dest := filepath.Join(work, "cover.jpg")
	if os.WriteFile(src, data, 0o644) != nil {
		return ""
	}
	cmd := exec.CommandContext(ctx, n.ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-i", src, "-vf", "scale='min(1400,iw)':-2", "-frames:v", "1", dest)
	if out, err := cmd.CombinedOutput(); err != nil {
		n.logger.Warn("convert article image", "error", err, "output", strings.TrimSpace(string(out)))
		return ""
	}
	return dest
}

func (n *Narrator) encode(ctx context.Context, pcm, cover, dest string, a article.Article, album string) error {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-f", "s16le", "-ar", strconv.Itoa(tts.SampleRate), "-ac", "1", "-i", pcm}
	if cover != "" {
		args = append(args, "-i", cover, "-map", "0:a", "-map", "1:v", "-c:v", "copy", "-disposition:v:0", "attached_pic")
	}
	// Constant bitrate keeps seeking exact, which chapter links depend on.
	args = append(args, "-c:a", "libmp3lame", "-b:a", "64k", "-id3v2_version", "3",
		"-metadata", "title="+a.Title,
		"-metadata", "artist="+firstNonEmpty(a.Author, a.Site),
		"-metadata", "album="+album,
		"-metadata", "genre=Podcast",
		dest)
	cmd := exec.CommandContext(ctx, n.ffmpeg, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("encode MP3: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func (n *Narrator) publish(id, mp3, cover string, extras map[string][]byte, duration time.Duration) error {
	info, err := os.Stat(mp3)
	if err != nil || info.Size() == 0 {
		return errors.New("ffmpeg produced no audio")
	}
	var placed []string
	place := func(src, dest string) error {
		if err := os.Rename(src, dest); err != nil {
			return err
		}
		placed = append(placed, dest)
		return nil
	}
	rollback := func(err error) error {
		for _, p := range placed {
			os.Remove(p)
		}
		return err
	}

	if err := place(mp3, filepath.Join(n.store.MediaDir(), id+".mp3")); err != nil {
		return rollback(fmt.Errorf("store audio: %w", err))
	}
	imageFile := ""
	if cover != "" {
		if err := place(cover, filepath.Join(n.store.ImageDir(), id+".jpg")); err != nil {
			return rollback(fmt.Errorf("store artwork: %w", err))
		}
		imageFile = id + ".jpg"
	}
	for name, data := range extras {
		dest := filepath.Join(n.store.MediaDir(), name)
		if err := writeAtomic(dest, data); err != nil {
			return rollback(fmt.Errorf("store %s: %w", name, err))
		}
		placed = append(placed, dest)
	}

	_, err = n.store.Update(id, func(ep *store.Episode) {
		ep.Status = store.StatusReady
		ep.Error = ""
		ep.MediaFile = id + ".mp3"
		ep.ImageFile = imageFile
		ep.TranscriptFile = id + ".vtt"
		ep.TranscriptLanguage = "en"
		ep.ChaptersFile = ""
		if _, ok := extras[id+".json"]; ok {
			ep.ChaptersFile = id + ".json"
		}
		ep.SizeBytes = info.Size()
		ep.DurationSeconds = int(duration.Round(time.Second).Seconds())
	})
	if err != nil {
		return rollback(err)
	}
	return nil
}

func showNotes(a article.Article, sourceURL string) string {
	notes := a.Description
	if notes == "" && len(a.Blocks) > 0 {
		notes = a.Blocks[0].Text
		if r := []rune(notes); len(r) > 400 {
			notes = string(r[:400]) + "…"
		}
	}
	if sourceURL != "" {
		notes = strings.TrimSpace(notes + "\n\nRead the original: " + sourceURL)
	}
	return notes
}

func writeAtomic(path string, data []byte) error {
	tmp := path + ".partial"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
