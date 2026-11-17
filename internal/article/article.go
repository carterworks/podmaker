// Package article turns a web page or pasted text into plain blocks of
// prose ready to be read aloud. Pages are extracted with Defuddle; anything
// that does not survive being spoken (code, tables, figures, footnotes,
// reference lists) is left out.
package article

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

type Article struct {
	Title       string
	Author      string
	Site        string
	Description string
	Image       string
	Language    string
	Published   time.Time
	Blocks      []Block
}

// Block is one paragraph, list item, or heading.
type Block struct {
	Text    string
	Heading bool
}

// Extract fetches and cleans a page with the Defuddle CLI.
func Extract(ctx context.Context, defuddle, pageURL string) (Article, error) {
	cmd := exec.CommandContext(ctx, defuddle, "parse", "--json", "--", pageURL)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return Article{}, ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 600 {
			msg = msg[len(msg)-600:]
		}
		return Article{}, fmt.Errorf("extract article: %w: %s", err, msg)
	}

	var doc struct {
		Title       string `json:"title"`
		Author      string `json:"author"`
		Published   string `json:"published"`
		Site        string `json:"site"`
		Domain      string `json:"domain"`
		Description string `json:"description"`
		Image       string `json:"image"`
		Language    string `json:"language"`
		Content     string `json:"content"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return Article{}, fmt.Errorf("parse Defuddle output: %w", err)
	}
	a := Article{
		Title:       clean(doc.Title),
		Author:      clean(doc.Author),
		Site:        clean(firstNonEmpty(doc.Site, doc.Domain)),
		Description: clean(doc.Description),
		Image:       strings.TrimSpace(doc.Image),
		Language:    strings.TrimSpace(doc.Language),
		Published:   parseDate(doc.Published),
	}
	a.Blocks = Blocks(doc.Content, a.Title)
	if len(a.Blocks) == 0 {
		return Article{}, errors.New("no readable text found on that page")
	}
	return a, nil
}

// skipped elements carry nothing a listener could follow by ear.
var skipped = map[string]bool{
	"script": true, "style": true, "noscript": true, "template": true,
	"pre": true, "figure": true, "img": true, "picture": true, "svg": true,
	"math": true, "video": true, "audio": true, "iframe": true, "canvas": true,
	"nav": true, "aside": true, "form": true, "button": true, "select": true,
	"textarea": true, "input": true,
}

var blockLevel = map[string]bool{
	"p": true, "div": true, "li": true, "blockquote": true, "section": true,
	"article": true, "header": true, "footer": true, "main": true, "ul": true,
	"ol": true, "dl": true, "dd": true, "dt": true, "td": true, "tr": true,
	"table": true, "tbody": true, "hr": true, "details": true, "summary": true,
}

var headingLevel = map[string]int{"h1": 1, "h2": 2, "h3": 3, "h4": 4, "h5": 5, "h6": 6}

// backMatter sections list sources or links rather than prose.
var backMatter = map[string]bool{
	"references": true, "see also": true, "external links": true,
	"further reading": true, "notes": true, "bibliography": true,
	"sources": true, "citations": true, "footnotes": true, "notes and references": true,
}

// Blocks converts Defuddle's cleaned HTML into speakable blocks. A heading
// that repeats the article title is dropped because the intro says it.
func Blocks(content, title string) []Block {
	root, err := html.Parse(strings.NewReader(content))
	if err != nil {
		return nil
	}
	w := &walker{title: strings.ToLower(clean(title))}
	w.walk(root)
	w.flush(false)
	return w.blocks
}

type walker struct {
	title     string
	blocks    []Block
	buf       strings.Builder
	skipLevel int
}

func (w *walker) walk(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		w.buf.WriteString(n.Data)
		return
	case html.ElementNode:
	default:
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			w.walk(c)
		}
		return
	}

	tag := n.Data
	if skipped[tag] || isFootnote(n) || (tag == "table" && hasDescendant(n, "th")) {
		return
	}
	if level, ok := headingLevel[tag]; ok {
		w.flush(false)
		w.heading(level, textOf(n))
		return
	}
	if tag == "br" {
		w.buf.WriteByte('\n')
		return
	}
	if !blockLevel[tag] {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			w.walk(c)
		}
		return
	}
	w.flush(false)
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.walk(c)
	}
	w.flush(tag == "li")
}

func (w *walker) heading(level int, text string) {
	if w.skipLevel > 0 && level <= w.skipLevel {
		w.skipLevel = 0
	}
	if w.skipLevel > 0 || text == "" {
		return
	}
	if backMatter[strings.ToLower(strings.TrimRight(text, ":"))] {
		w.skipLevel = level
		return
	}
	if strings.ToLower(text) == w.title {
		return
	}
	w.blocks = append(w.blocks, Block{Text: text, Heading: true})
}

var (
	paragraphBreak = regexp.MustCompile(`\n\s*\n`)
	noteMarker     = regexp.MustCompile(`\s*\[\d{1,3}\]`)
	// Inline links are often serialized with a space after them, which
	// leaves "XML -based" or "W3C 's" for the voice to stumble over.
	spaceBeforePunct  = regexp.MustCompile(`\s+([,.;:!?)\]]|['’]s\b)`)
	spaceBeforeSuffix = regexp.MustCompile(`(\pL)\s+-(\p{Ll})`)
)

func tidy(s string) string {
	s = spaceBeforePunct.ReplaceAllString(clean(s), "$1")
	return spaceBeforeSuffix.ReplaceAllString(s, "$1-$2")
}

// flush ends the current run of text. Pages without <p> tags separate
// paragraphs with blank <br> lines, so those split here too.
func (w *walker) flush(listItem bool) {
	raw := w.buf.String()
	w.buf.Reset()
	if w.skipLevel > 0 {
		return
	}
	for _, part := range paragraphBreak.Split(raw, -1) {
		text := tidy(noteMarker.ReplaceAllString(part, ""))
		if text == "" {
			continue
		}
		// Pages without headings mark their endnotes with a bare "Notes" line.
		if backMatter[strings.ToLower(strings.TrimRight(text, ":"))] {
			w.skipLevel = 1
			return
		}
		if listItem {
			text = terminate(text)
		}
		w.blocks = append(w.blocks, Block{Text: text})
	}
}

func textOf(n *html.Node) string {
	w := &walker{}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.walk(c)
	}
	return clean(w.buf.String())
}

func isFootnote(n *html.Node) bool {
	id, class := attr(n, "id"), attr(n, "class")
	if id == "footnotes" || strings.Contains(class, "footnotes") {
		return true
	}
	if n.Data != "sup" {
		return false
	}
	if strings.HasPrefix(id, "fnref") {
		return true
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data == "a" && strings.HasPrefix(attr(c, "href"), "#") {
			return true
		}
	}
	return false
}

func hasDescendant(n *html.Node, tag string) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if (c.Type == html.ElementNode && c.Data == tag) || hasDescendant(c, tag) {
			return true
		}
	}
	return false
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

var (
	mdImage    = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	mdLink     = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	mdHeading  = regexp.MustCompile(`^#{1,6}\s+`)
	mdListItem = regexp.MustCompile(`^\s*(?:[-*+]|\d+[.)])\s+`)
	mdEmphasis = strings.NewReplacer("**", "", "__", "", "*", "", "`", "")
)

// FromText reads pasted plain text or Markdown. Without a title, the first
// heading or the opening words become one.
func FromText(title, text string) Article {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	var blocks []Block
	inFence := false
	var para []string
	flush := func() {
		if len(para) > 0 {
			if text := cleanMarkdown(strings.Join(para, " ")); text != "" {
				blocks = append(blocks, Block{Text: text})
			}
			para = nil
		}
	}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			flush()
			inFence = !inFence
			continue
		}
		switch {
		case inFence:
		case trimmed == "":
			flush()
		case mdHeading.MatchString(trimmed):
			flush()
			if h := cleanMarkdown(mdHeading.ReplaceAllString(trimmed, "")); h != "" {
				blocks = append(blocks, Block{Text: h, Heading: true})
			}
		case mdListItem.MatchString(line):
			flush()
			if item := cleanMarkdown(mdListItem.ReplaceAllString(line, "")); item != "" {
				blocks = append(blocks, Block{Text: terminate(item)})
			}
		default:
			para = append(para, trimmed)
		}
	}
	flush()

	title = clean(title)
	if len(blocks) > 0 && blocks[0].Heading && (title == "" || strings.EqualFold(title, blocks[0].Text)) {
		title, blocks = blocks[0].Text, blocks[1:]
	}
	if title == "" && len(blocks) > 0 {
		title = openingWords(blocks[0].Text, 10)
	}
	return Article{Title: title, Blocks: blocks}
}

func cleanMarkdown(s string) string {
	s = mdImage.ReplaceAllString(s, "")
	s = mdLink.ReplaceAllString(s, "$1")
	s = strings.TrimPrefix(strings.TrimSpace(s), "> ")
	return clean(mdEmphasis.Replace(s))
}

func openingWords(s string, n int) string {
	words := strings.Fields(s)
	if len(words) <= n {
		return s
	}
	return strings.Join(words[:n], " ") + "…"
}

func terminate(s string) string {
	if r, _ := utf8.DecodeLastRuneInString(s); strings.ContainsRune(".!?:;…\"”'’)", r) {
		return s
	}
	return s + "."
}

func clean(s string) string {
	return strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func parseDate(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}
