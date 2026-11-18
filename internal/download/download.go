// Package download turns a video URL into an MP3 episode using yt-dlp and
// ffmpeg, with one job processed at a time to keep CPU use predictable.
package download

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/carterworks/podmaker/internal/store"
)

const defaultJobTimeout = 2 * time.Hour

type Metadata struct {
	ID                string                      `json:"id"`
	Title             string                      `json:"title"`
	Description       string                      `json:"description"`
	Uploader          string                      `json:"uploader"`
	Channel           string                      `json:"channel"`
	Duration          float64                     `json:"duration"`
	WebpageURL        string                      `json:"webpage_url"`
	Thumbnail         string                      `json:"thumbnail"`
	Chapters          []MetadataChapter           `json:"chapters"`
	Subtitles         map[string][]SubtitleFormat `json:"subtitles"`
	AutomaticCaptions map[string][]SubtitleFormat `json:"automatic_captions"`
}

type MetadataChapter struct {
	StartTime float64 `json:"start_time"`
	EndTime   float64 `json:"end_time"`
	Title     string  `json:"title"`
}

type SubtitleFormat struct {
	Ext string `json:"ext"`
}

type chapter struct {
	StartTime float64 `json:"startTime"`
	Title     string  `json:"title"`
}

type chaptersDocument struct {
	Version  string    `json:"version"`
	Chapters []chapter `json:"chapters"`
}

type Worker struct {
	store   *store.Store
	ytdlp   string
	logger  *slog.Logger
	timeout time.Duration
	queue   chan string

	mu      sync.Mutex
	cancels map[string]context.CancelFunc
}

func New(st *store.Store, ytdlp string, logger *slog.Logger) *Worker {
	return &Worker{
		store:   st,
		ytdlp:   ytdlp,
		logger:  logger,
		timeout: defaultJobTimeout,
		queue:   make(chan string, 256),
		cancels: make(map[string]context.CancelFunc),
	}
}

func (w *Worker) Start(ctx context.Context) {
	go w.loop(ctx)
}

func (w *Worker) loop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-w.queue:
			w.Process(ctx, id)
		}
	}
}

func (w *Worker) Enqueue(id string) {
	w.queue <- id
}

// Cancel stops an in-flight job, for example when its episode is deleted.
func (w *Worker) Cancel(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if cancel, ok := w.cancels[id]; ok {
		cancel()
	}
}

// Process runs one episode to completion. It is synchronous and safe to call
// directly in tests; Start drains the queue with a single worker.
func (w *Worker) Process(ctx context.Context, id string) {
	ep, ok := w.store.Get(id)
	if !ok || ep.Status == store.StatusReady {
		return
	}
	if _, err := w.store.Update(id, func(ep *store.Episode) {
		ep.Status = store.StatusWorking
		ep.Error = ""
	}); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			w.logger.Error("mark episode working", "id", id, "error", err)
		}
		return
	}

	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	w.mu.Lock()
	w.cancels[id] = cancel
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.cancels, id)
		w.mu.Unlock()
	}()

	err := w.run(ctx, id)
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, store.ErrNotFound) {
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("download timed out")
	}

	w.logger.Error("episode download failed", "id", id, "error", err)
	if _, updateErr := w.store.Update(id, func(ep *store.Episode) {
		ep.Status = store.StatusFailed
		ep.Error = truncate(err.Error(), 800)
	}); updateErr != nil && !errors.Is(updateErr, store.ErrNotFound) {
		w.logger.Error("mark episode failed", "id", id, "error", updateErr)
	}
}

func (w *Worker) run(ctx context.Context, id string) error {
	ep, ok := w.store.Get(id)
	if !ok {
		return store.ErrNotFound
	}
	// A previous process may have written these before being interrupted.
	os.Remove(filepath.Join(w.store.MediaDir(), id+".vtt"))
	os.Remove(filepath.Join(w.store.MediaDir(), id+".json"))

	meta, err := w.fetchMetadata(ctx, ep.SourceURL)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = "Untitled episode"
	}
	author := strings.TrimSpace(meta.Uploader)
	if author == "" {
		author = strings.TrimSpace(meta.Channel)
	}
	if _, err := w.store.Update(id, func(ep *store.Episode) {
		ep.SourceID = meta.ID
		ep.Title = title
		ep.Description = meta.Description
		ep.Author = author
		ep.DurationSeconds = int(math.Round(meta.Duration))
	}); err != nil {
		return err
	}

	tmpDir, err := os.MkdirTemp(w.store.TempDir(), id+"-")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	if err := w.fetchAudio(ctx, ep.SourceURL, id, tmpDir); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	transcriptSrc, transcriptLanguage, err := w.fetchTranscript(ctx, ep.SourceURL, id, tmpDir, meta)
	if err != nil {
		w.logger.Warn("transcript unavailable", "id", id, "error", err)
	}
	chaptersSrc := ""
	if entries := chaptersFor(meta); len(entries) > 0 {
		chaptersSrc = filepath.Join(tmpDir, id+".json")
		if err := writeChaptersFile(chaptersSrc, entries); err != nil {
			w.logger.Warn("chapters unavailable", "id", id, "error", err)
			chaptersSrc = ""
		}
	}

	mediaSrc := filepath.Join(tmpDir, id+".mp3")
	info, err := os.Stat(mediaSrc)
	if err != nil || info.Size() == 0 {
		return errors.New("yt-dlp produced no audio file")
	}

	mediaDest := filepath.Join(w.store.MediaDir(), id+".mp3")
	if err := os.Rename(mediaSrc, mediaDest); err != nil {
		return fmt.Errorf("store audio: %w", err)
	}

	imageFile := ""
	imageDest := ""
	if _, err := os.Stat(filepath.Join(tmpDir, id+".jpg")); err == nil {
		imageDest = filepath.Join(w.store.ImageDir(), id+".jpg")
		if err := os.Rename(filepath.Join(tmpDir, id+".jpg"), imageDest); err != nil {
			os.Remove(mediaDest)
			return fmt.Errorf("store artwork: %w", err)
		}
		imageFile = id + ".jpg"
	}

	transcriptFile := ""
	if transcriptSrc != "" {
		if err := os.Rename(transcriptSrc, filepath.Join(w.store.MediaDir(), id+".vtt")); err != nil {
			w.logger.Warn("store transcript", "id", id, "error", err)
			transcriptLanguage = ""
		} else {
			transcriptFile = id + ".vtt"
		}
	}
	chaptersFile := ""
	if chaptersSrc != "" {
		if err := os.Rename(chaptersSrc, filepath.Join(w.store.MediaDir(), id+".json")); err != nil {
			w.logger.Warn("store chapters", "id", id, "error", err)
		} else {
			chaptersFile = id + ".json"
		}
	}

	if _, err := w.store.Update(id, func(ep *store.Episode) {
		ep.Status = store.StatusReady
		ep.Error = ""
		ep.MediaFile = id + ".mp3"
		ep.ImageFile = imageFile
		ep.TranscriptFile = transcriptFile
		ep.TranscriptLanguage = transcriptLanguage
		ep.ChaptersFile = chaptersFile
		ep.SizeBytes = info.Size()
	}); err != nil {
		os.Remove(mediaDest)
		if imageDest != "" {
			os.Remove(imageDest)
		}
		if transcriptFile != "" {
			os.Remove(filepath.Join(w.store.MediaDir(), transcriptFile))
		}
		if chaptersFile != "" {
			os.Remove(filepath.Join(w.store.MediaDir(), chaptersFile))
		}
		return err
	}

	w.logger.Info("episode ready", "id", id, "title", title, "bytes", info.Size())
	return nil
}

func (w *Worker) fetchMetadata(ctx context.Context, sourceURL string) (Metadata, error) {
	cmd := exec.CommandContext(ctx, w.ytdlp,
		"--ignore-config",
		"--no-playlist",
		"--no-warnings",
		"--skip-download",
		"--dump-single-json",
		"--",
		sourceURL,
	)
	var stderr tailBuffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return Metadata{}, fmt.Errorf("fetch metadata: %w%s", err, suffix(stderr.String()))
	}
	return parseMetadata(out)
}

func (w *Worker) fetchAudio(ctx context.Context, sourceURL, id, tmpDir string) error {
	cmd := exec.CommandContext(ctx, w.ytdlp,
		"--ignore-config",
		"--no-playlist",
		"--no-warnings",
		"--no-progress",
		"--extract-audio",
		"--audio-format", "mp3",
		"--audio-quality", "5",
		"--embed-metadata",
		"--embed-thumbnail",
		"--convert-thumbnails", "jpg",
		"--write-thumbnail",
		"--no-mtime",
		"--output", filepath.Join(tmpDir, id+".%(ext)s"),
		"--",
		sourceURL,
	)
	var output tailBuffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("download audio: %w%s", err, suffix(output.String()))
	}
	return nil
}

func (w *Worker) fetchTranscript(ctx context.Context, sourceURL, id, tmpDir string, meta Metadata) (string, string, error) {
	lang, automatic, ok := selectSubtitle(meta)
	if !ok {
		return "", "", nil
	}

	args := []string{
		"--ignore-config",
		"--no-playlist",
		"--no-warnings",
		"--no-progress",
		"--skip-download",
		"--sub-format", "vtt/srt/best",
		"--convert-subs", "vtt",
		"--sub-langs", lang,
	}
	if automatic {
		args = append(args, "--write-auto-subs")
	} else {
		args = append(args, "--write-subs")
	}
	args = append(args,
		"--output", filepath.Join(tmpDir, id+".%(ext)s"),
		"--",
		sourceURL,
	)
	cmd := exec.CommandContext(ctx, w.ytdlp, args...)
	var output tailBuffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	runErr := cmd.Run()

	src := findSubtitleFile(tmpDir, id)
	if src == "" {
		if runErr != nil {
			return "", "", fmt.Errorf("fetch subtitles: %w%s", runErr, suffix(output.String()))
		}
		return "", "", nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return "", "", fmt.Errorf("read subtitles: %w", err)
	}
	normalized, err := normalizeSubtitle(data, strings.ToLower(filepath.Ext(src)))
	if err != nil {
		return "", "", err
	}
	dest := filepath.Join(tmpDir, id+".vtt")
	if err := os.WriteFile(dest, normalized, 0o644); err != nil {
		return "", "", fmt.Errorf("normalize subtitles: %w", err)
	}
	return dest, subtitleLanguage(lang), nil
}

func selectSubtitle(meta Metadata) (string, bool, bool) {
	sources := []struct {
		tracks    map[string][]SubtitleFormat
		automatic bool
	}{
		{meta.Subtitles, false},
		{meta.AutomaticCaptions, true},
	}
	for _, source := range sources {
		if lang, ok := findLanguage(source.tracks, func(key string) bool {
			return strings.EqualFold(key, "en")
		}); ok {
			return lang, source.automatic, true
		}
	}
	for _, source := range sources {
		if lang, ok := findLanguage(source.tracks, func(key string) bool {
			key = strings.ToLower(key)
			return strings.HasPrefix(key, "en-") || strings.HasPrefix(key, "en_")
		}); ok {
			return lang, source.automatic, true
		}
	}
	for _, source := range sources {
		if lang, ok := findLanguage(source.tracks, func(string) bool { return true }); ok {
			return lang, source.automatic, true
		}
	}
	return "", false, false
}

func findLanguage(tracks map[string][]SubtitleFormat, match func(string) bool) (string, bool) {
	keys := make([]string, 0, len(tracks))
	for key, formats := range tracks {
		if len(formats) == 0 || strings.Contains(strings.ToLower(key), "live_chat") {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if match(key) {
			return key, true
		}
	}
	return "", false
}

func subtitleLanguage(lang string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en-orig") {
		return "en"
	}
	return strings.TrimSpace(lang)
}

func findSubtitleFile(dir, id string) string {
	patterns := []string{
		filepath.Join(dir, id+".*.vtt"),
		filepath.Join(dir, id+".*.srt"),
		filepath.Join(dir, id+".vtt"),
		filepath.Join(dir, id+".srt"),
	}
	for _, pattern := range patterns {
		matches, _ := filepath.Glob(pattern)
		if len(matches) > 0 {
			sort.Strings(matches)
			return matches[0]
		}
	}
	return ""
}

var errNoTranscriptCues = errors.New("subtitle has no cues")

type subtitleCue struct {
	start time.Duration
	end   time.Duration
	lines []string
}

// normalizeSubtitle rewrites YouTube's rolling caption VTT into the simple
// one-line-per-cue WebVTT that Apple Podcasts ingests. YouTube repeats each
// line in the following cue and puts word timing tags inside the text; left
// alone, Apple either rejects the file or renders duplicated words.
func normalizeSubtitle(data []byte, ext string) ([]byte, error) {
	text := strings.TrimPrefix(string(data), "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.ToValidUTF8(text, "")

	if ext == ".srt" {
		text = string(srtToVTT(text))
	}

	cues := parseSubtitleCues(text)
	if len(cues) == 0 {
		return nil, errNoTranscriptCues
	}

	out := make([]subtitleCue, 0, len(cues))
	lastLine := ""
	for _, cue := range cues {
		var lines []string
		for _, line := range cue.lines {
			if line == "" || line == lastLine {
				continue
			}
			lines = append(lines, line)
			lastLine = line
		}
		if len(lines) == 0 {
			continue
		}
		if cue.end <= cue.start {
			cue.end = cue.start + time.Second
		}
		out = append(out, subtitleCue{start: cue.start, end: cue.end, lines: lines})
	}
	if len(out) == 0 {
		return nil, errNoTranscriptCues
	}

	var b strings.Builder
	b.WriteString("WEBVTT\n\n")
	for _, cue := range out {
		b.WriteString(formatTimestamp(cue.start))
		b.WriteString(" --> ")
		b.WriteString(formatTimestamp(cue.end))
		b.WriteString("\n")
		b.WriteString(strings.Join(cue.lines, "\n"))
		b.WriteString("\n\n")
	}
	return []byte(b.String()), nil
}

func parseSubtitleCues(text string) []subtitleCue {
	var cues []subtitleCue
	var current *subtitleCue
	flush := func() {
		if current != nil && len(current.lines) > 0 {
			cues = append(cues, *current)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "-->") {
			start, end, ok := parseTiming(line)
			flush()
			current = nil
			if ok {
				current = &subtitleCue{start: start, end: end}
			}
			continue
		}
		if current == nil {
			continue
		}
		if line = cleanCueLine(line); line != "" {
			current.lines = append(current.lines, line)
		}
	}
	flush()
	return cues
}

func parseTiming(line string) (time.Duration, time.Duration, bool) {
	fields := strings.Fields(line)
	if len(fields) < 3 || fields[1] != "-->" {
		return 0, 0, false
	}
	start, ok := parseTimestamp(fields[0])
	if !ok {
		return 0, 0, false
	}
	end, ok := parseTimestamp(fields[2])
	if !ok {
		return 0, 0, false
	}
	return start, end, true
}

func parseTimestamp(value string) (time.Duration, bool) {
	parts := strings.Split(value, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	var hours, minutes int
	var err error
	if len(parts) == 3 {
		hours, err = strconv.Atoi(parts[0])
		if err != nil || hours < 0 {
			return 0, false
		}
		parts = parts[1:]
	}
	minutes, err = strconv.Atoi(parts[0])
	if err != nil || minutes < 0 || minutes > 59 {
		return 0, false
	}
	seconds, err := strconv.ParseFloat(parts[1], 64)
	if err != nil || seconds < 0 || seconds >= 60 {
		return 0, false
	}
	return time.Duration(hours)*time.Hour +
		time.Duration(minutes)*time.Minute +
		time.Duration(seconds*float64(time.Second)), true
}

func cleanCueLine(line string) string {
	line = inlineCueTagPattern.ReplaceAllString(line, "")
	line = strings.TrimSpace(line)
	if strings.Contains(line, "-->") {
		return ""
	}
	return line
}

var inlineCueTagPattern = regexp.MustCompile(`<[^>]*>`)

func formatTimestamp(d time.Duration) string {
	total := int64(d / time.Millisecond)
	hours := total / (60 * 60 * 1000)
	total %= 60 * 60 * 1000
	minutes := total / (60 * 1000)
	total %= 60 * 1000
	seconds := total / 1000
	millis := total % 1000
	return fmt.Sprintf("%02d:%02d:%02d.%03d", hours, minutes, seconds, millis)
}

// NormalizeStoredTranscripts upgrades transcripts written by older versions.
// It is idempotent so it is safe to run on every start.
func NormalizeStoredTranscripts(st *store.Store, logger *slog.Logger) (int, error) {
	normalized := 0
	for _, ep := range st.List() {
		if ep.TranscriptFile == "" {
			continue
		}
		path := filepath.Join(st.MediaDir(), ep.TranscriptFile)
		data, err := os.ReadFile(path)
		if err != nil {
			logger.Warn("read stored transcript", "id", ep.ID, "error", err)
			continue
		}
		clean, err := normalizeSubtitle(data, strings.ToLower(filepath.Ext(ep.TranscriptFile)))
		if err != nil {
			logger.Warn("normalize stored transcript", "id", ep.ID, "error", err)
			continue
		}
		if bytes.Equal(data, clean) {
			continue
		}
		if err := os.WriteFile(path, clean, 0o644); err != nil {
			logger.Warn("write stored transcript", "id", ep.ID, "error", err)
			continue
		}
		normalized++
	}
	return normalized, nil
}

func srtToVTT(srt string) []byte {
	lines := strings.Split(srt, "\n")
	out := make([]string, 0, len(lines)+2)
	out = append(out, "WEBVTT", "")
	for i, line := range lines {
		line = strings.TrimRight(line, " \t")
		trimmed := strings.TrimSpace(line)
		if isDigits(trimmed) && i+1 < len(lines) && strings.Contains(lines[i+1], "-->") {
			continue
		}
		if strings.Contains(line, "-->") {
			line = strings.ReplaceAll(line, ",", ".")
		}
		out = append(out, line)
	}
	return []byte(strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n")
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func chaptersFor(meta Metadata) []chapter {
	if len(meta.Chapters) > 0 {
		out := make([]chapter, 0, len(meta.Chapters))
		for _, c := range meta.Chapters {
			title := cleanChapterTitle(c.Title)
			if title == "" || c.StartTime < 0 || math.IsNaN(c.StartTime) || math.IsInf(c.StartTime, 0) {
				continue
			}
			out = append(out, chapter{StartTime: c.StartTime, Title: title})
		}
		return normalizeChapters(out)
	}
	return parseDescriptionChapters(meta.Description, meta.Duration)
}

var descriptionChapterPattern = regexp.MustCompile(`^\s*(?:\(\s*|\[\s*)?(?:(\d{1,2}):)?(\d{1,3}):(\d{2})(?:[.,]\d{1,3})?(?:\s*\)|\s*\])?\s*(?:[-–—:|]\s*|\s+)(\S.*?)\s*$`)

func parseDescriptionChapters(description string, duration float64) []chapter {
	var out []chapter
	for _, line := range strings.Split(description, "\n") {
		match := descriptionChapterPattern.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		hours := 0
		if match[1] != "" {
			hours, _ = strconv.Atoi(match[1])
		}
		minutes, _ := strconv.Atoi(match[2])
		seconds, _ := strconv.Atoi(match[3])
		if seconds > 59 {
			continue
		}
		start := float64(hours*3600 + minutes*60 + seconds)
		if duration > 0 && start > duration+1 {
			continue
		}
		title := cleanChapterTitle(match[4])
		if title == "" {
			continue
		}
		out = append(out, chapter{StartTime: start, Title: title})
	}
	if len(out) < 2 {
		return nil
	}
	return normalizeChapters(out)
}

func normalizeChapters(chapters []chapter) []chapter {
	sort.SliceStable(chapters, func(i, j int) bool {
		return chapters[i].StartTime < chapters[j].StartTime
	})
	out := chapters[:0]
	for _, c := range chapters {
		c.StartTime = math.Round(c.StartTime*1000) / 1000
		if len(out) > 0 && out[len(out)-1].StartTime == c.StartTime {
			continue
		}
		out = append(out, c)
	}
	if len(out) > 0 && out[0].StartTime > 0 {
		out = append([]chapter{{StartTime: 0, Title: "Intro"}}, out...)
	}
	return out
}

func cleanChapterTitle(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return ' '
		case r < 0x20 || r == 0x7f:
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func writeChaptersFile(path string, chapters []chapter) error {
	data, err := json.MarshalIndent(chaptersDocument{
		Version:  "1.2.0",
		Chapters: chapters,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode chapters: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write chapters: %w", err)
	}
	return nil
}

func parseMetadata(data []byte) (Metadata, error) {
	var meta Metadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return Metadata{}, fmt.Errorf("parse yt-dlp metadata: %w", err)
	}
	return meta, nil
}

// CanonicalURL validates user input and normalizes YouTube links so the same
// video is deduplicated regardless of share URL flavor or tracking params.
func CanonicalURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("URL is not valid")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("URL must start with http:// or https://")
	}
	if u.Host == "" {
		return "", errors.New("URL is missing a host")
	}
	if u.User != nil {
		return "", errors.New("URLs with credentials are not supported")
	}
	u.Fragment = ""
	host := strings.ToLower(u.Hostname())

	switch host {
	case "youtu.be", "www.youtu.be":
		id := strings.Trim(u.Path, "/")
		if isYouTubeID(id) {
			return youtubeWatchURL(id), nil
		}
		return "", errors.New("not a single YouTube video URL")
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		if id := u.Query().Get("v"); isYouTubeID(id) {
			return youtubeWatchURL(id), nil
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) == 2 && (parts[0] == "shorts" || parts[0] == "live" || parts[0] == "embed") && isYouTubeID(parts[1]) {
			return youtubeWatchURL(parts[1]), nil
		}
		return "", errors.New("not a single YouTube video URL")
	}
	return u.String(), nil
}

func youtubeWatchURL(id string) string {
	return "https://www.youtube.com/watch?v=" + id
}

func isYouTubeID(s string) bool {
	if len(s) != 11 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

func suffix(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = truncate(s, 600)
	return ": " + s
}

func truncate(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > 16*1024 {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-16*1024:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
