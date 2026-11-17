package narrate

import (
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/carterworks/podmaker/internal/article"
)

const (
	DefaultIntro = "{title}[, by {author}][, from {site}]."
	DefaultOutro = "That was {title}[, by {author}]."
)

// Pauses are generated as silence rather than left to the engine, so the
// rhythm between paragraphs is the same for every voice and model.
const (
	pauseAfterIntro     = 1200 * time.Millisecond
	pauseAfterParagraph = 600 * time.Millisecond
	pauseBeforeHeading  = 900 * time.Millisecond
	pauseAfterHeading   = 600 * time.Millisecond
)

// Chunk is one speech request. Pause is the silence that follows it.
type Chunk struct {
	Text    string
	Heading bool
	Pause   time.Duration
}

var placeholder = regexp.MustCompile(`\{(\w+)\}`)

// Render fills {name} placeholders. A [bracketed] part is dropped when any
// placeholder inside it is empty, so "[, by {author}]" vanishes for an
// article without a byline.
func Render(tmpl string, vars map[string]string) string {
	var b strings.Builder
	for {
		open := strings.IndexByte(tmpl, '[')
		if open < 0 {
			break
		}
		end := strings.IndexByte(tmpl[open:], ']')
		if end < 0 {
			break
		}
		b.WriteString(fill(tmpl[:open], vars))
		optional := tmpl[open+1 : open+end]
		complete := true
		for _, m := range placeholder.FindAllStringSubmatch(optional, -1) {
			if v, known := vars[m[1]]; known && strings.TrimSpace(v) == "" {
				complete = false
			}
		}
		if complete {
			b.WriteString(fill(optional, vars))
		}
		tmpl = tmpl[open+end+1:]
	}
	b.WriteString(fill(tmpl, vars))
	return strings.Join(strings.Fields(b.String()), " ")
}

func fill(s string, vars map[string]string) string {
	return placeholder.ReplaceAllStringFunc(s, func(m string) string {
		if v, ok := vars[m[1:len(m)-1]]; ok {
			return v
		}
		return m
	})
}

// Plan turns an article into speech requests of at most maxChars, framed
// by the rendered intro and outro. Extra vars (such as the feed title) are
// available to the templates alongside the article's own.
func Plan(a article.Article, intro, outro string, extra map[string]string, maxChars int) []Chunk {
	vars := map[string]string{
		"title":  a.Title,
		"author": a.Author,
		"site":   a.Site,
		"date":   "",
	}
	if !a.Published.IsZero() {
		vars["date"] = a.Published.Format("January 2, 2006")
	}
	// Sites without bylines often report themselves as the author.
	if strings.EqualFold(vars["author"], vars["site"]) {
		vars["author"] = ""
	}
	for k, v := range extra {
		vars[k] = v
	}

	var chunks []Chunk
	if text := Render(intro, vars); text != "" {
		chunks = append(chunks, Chunk{Text: text, Pause: pauseAfterIntro})
	}
	for i, block := range a.Blocks {
		pause := pauseAfterParagraph
		switch {
		case block.Heading:
			pause = pauseAfterHeading
		case i+1 < len(a.Blocks) && a.Blocks[i+1].Heading:
			pause = pauseBeforeHeading
		}
		parts := split(block.Text, maxChars)
		for j, part := range parts {
			c := Chunk{Text: part, Heading: block.Heading && j == 0}
			if j == len(parts)-1 {
				c.Pause = pause
			}
			chunks = append(chunks, c)
		}
	}
	if text := Render(outro, vars); text != "" {
		if n := len(chunks); n > 0 {
			chunks[n-1].Pause = max(chunks[n-1].Pause, pauseAfterIntro)
		}
		chunks = append(chunks, Chunk{Text: text})
	}
	if n := len(chunks); n > 0 {
		chunks[n-1].Pause = 0
	}
	return chunks
}

// split packs whole sentences into pieces of at most maxChars, falling back
// to word boundaries for a sentence that is longer than that on its own.
func split(text string, maxChars int) []string {
	if utf8.RuneCountInString(text) <= maxChars {
		return []string{text}
	}
	var pieces []string
	var current []string
	size := 0
	push := func() {
		if len(current) > 0 {
			pieces = append(pieces, strings.Join(current, " "))
			current, size = nil, 0
		}
	}
	for _, sentence := range Sentences(text) {
		for _, part := range splitWords(sentence, maxChars) {
			n := utf8.RuneCountInString(part)
			if size > 0 && size+1+n > maxChars {
				push()
			}
			current = append(current, part)
			size += n
			if len(current) > 1 {
				size++
			}
		}
	}
	push()
	return pieces
}

func splitWords(sentence string, maxChars int) []string {
	if utf8.RuneCountInString(sentence) <= maxChars {
		return []string{sentence}
	}
	var parts []string
	var b strings.Builder
	for _, word := range strings.Fields(sentence) {
		if b.Len() > 0 && utf8.RuneCountInString(b.String())+1+utf8.RuneCountInString(word) > maxChars {
			parts = append(parts, b.String())
			b.Reset()
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(word)
	}
	if b.Len() > 0 {
		parts = append(parts, b.String())
	}
	return parts
}

// Sentences splits after ., !, ? or … (and any closing quotes or brackets)
// when the next word starts like a new sentence. Lowercase continuations
// such as "e.g. this" stay together.
func Sentences(text string) []string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	var out []string
	start := 0
	for i := 0; i < len(runes); i++ {
		if !strings.ContainsRune(".!?…", runes[i]) {
			continue
		}
		end := i + 1
		for end < len(runes) && strings.ContainsRune(`"'”’)]»`, runes[end]) {
			end++
		}
		if end+1 >= len(runes) || runes[end] != ' ' {
			continue
		}
		next := runes[end+1]
		if unicode.IsUpper(next) || unicode.IsDigit(next) || strings.ContainsRune(`"'“‘(«`, next) {
			out = append(out, string(runes[start:end]))
			start = end + 1
			i = end
		}
	}
	if start < len(runes) {
		out = append(out, string(runes[start:]))
	}
	return out
}

type cue struct {
	start, end time.Duration
	text       string
}

// cuesFor times each sentence of a chunk in proportion to its length.
// Engines return one clip per request, so this is as precise as a
// transcript can be without word-level timestamps.
func cuesFor(text string, start, length time.Duration) []cue {
	sentences := Sentences(text)
	total := 0
	for _, s := range sentences {
		total += utf8.RuneCountInString(s)
	}
	if total == 0 {
		return nil
	}
	cues := make([]cue, 0, len(sentences))
	at, used := start, 0
	for i, s := range sentences {
		used += utf8.RuneCountInString(s)
		end := start + time.Duration(float64(length)*float64(used)/float64(total))
		if i == len(sentences)-1 {
			end = start + length
		}
		cues = append(cues, cue{start: at, end: end, text: s})
		at = end
	}
	return cues
}
