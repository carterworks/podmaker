package article

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBlocksFromStructuredHTML(t *testing.T) {
	got := Blocks(`
		<h1>The Title</h1>
		<p>First   paragraph with <a href="/x">a link</a> and <em>emphasis</em>.<sup id="fnref:1"><a href="#fn:1">1</a></sup></p>
		<figure><img src="a.png"><figcaption>A caption nobody should hear</figcaption></figure>
		<h2>Setup</h2>
		<ul><li>Install it</li><li>Run it!</li></ul>
		<pre><code>go build ./...</code></pre>
		<p>Use <code>go test</code> often.</p>
		<table><tr><th>Head</th></tr><tr><td>cell</td></tr></table>
		<blockquote><p>Quoted words.</p></blockquote>
		<script>alert(1)</script>
		<h2>References</h2>
		<ol><li>Some citation</li></ol>
		<h3>Sub reference</h3><p>Still skipped.</p>
		<h2>Afterword</h2>
		<p>Back again.</p>
		<div id="footnotes"><ol><li id="fn:1">A footnote.</li></ol></div>
	`, "The Title")
	want := []Block{
		{Text: "First paragraph with a link and emphasis."},
		{Text: "Setup", Heading: true},
		{Text: "Install it."},
		{Text: "Run it!"},
		{Text: "Use go test often."},
		{Text: "Quoted words."},
		{Text: "Afterword", Heading: true},
		{Text: "Back again."},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("blocks:\n%#v\nwant:\n%#v", got, want)
	}
}

func TestBlocksSplitBreakSeparatedParagraphs(t *testing.T) {
	got := Blocks(`<td><font>July 2023 <br> <br> One line<br>continues here. <br><br>Second paragraph.</font></td>`, "")
	want := []Block{{Text: "July 2023"}, {Text: "One line continues here."}, {Text: "Second paragraph."}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("blocks = %#v", got)
	}
}

func TestBlocksDecodeEntities(t *testing.T) {
	got := Blocks(`<p>Fish &amp; chips &mdash; &ldquo;good&rdquo;</p>`, "")
	if len(got) != 1 || got[0].Text != "Fish & chips — “good”" {
		t.Fatalf("blocks = %#v", got)
	}
}

func TestFromTextUsesHeadingsAndStripsMarkdown(t *testing.T) {
	a := FromText("", "# My Notes\n\nSome **bold** text with a [link](https://example.com).\nSame paragraph.\n\n## Part two\n\n- item one\n- item two\n\n![img](x.png)\n\n```\ncode\n```\n")
	if a.Title != "My Notes" {
		t.Fatalf("title = %q", a.Title)
	}
	want := []Block{
		{Text: "Some bold text with a link. Same paragraph."},
		{Text: "Part two", Heading: true},
		{Text: "item one."},
		{Text: "item two."},
	}
	if !reflect.DeepEqual(a.Blocks, want) {
		t.Fatalf("blocks:\n%#v", a.Blocks)
	}
}

func TestFromTextTitleFallsBackToFirstWords(t *testing.T) {
	a := FromText("", "Plain text without any heading at all, which keeps going for quite a while longer.\n\nMore.")
	if a.Title != "Plain text without any heading at all, which keeps going…" {
		t.Fatalf("title = %q", a.Title)
	}
	if a := FromText("Given", "Body."); a.Title != "Given" || len(a.Blocks) != 1 {
		t.Fatalf("article = %+v", a)
	}
}

func TestExtractRunsDefuddle(t *testing.T) {
	dir := t.TempDir()
	argsPath := filepath.Join(dir, "args")
	script := `#!/bin/sh
printf '%s\n' "$@" > ` + argsPath + `
cat <<'JSON'
{"title":"How to Do Great Work","author":"Paul Graham","published":"2023-07-01T00:00:00Z","site":"paulgraham.com","domain":"paulgraham.com","description":"A guide.","image":"https://example.com/a.jpg","language":"en","wordCount":4,"content":"<h1>How to Do Great Work</h1><p>Hello there, reader.</p>"}
JSON
`
	bin := filepath.Join(dir, "defuddle")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	a, err := Extract(context.Background(), bin, "https://paulgraham.com/greatwork.html")
	if err != nil {
		t.Fatal(err)
	}
	if a.Title != "How to Do Great Work" || a.Author != "Paul Graham" || a.Site != "paulgraham.com" ||
		a.Image != "https://example.com/a.jpg" || a.Description != "A guide." || a.Published.Year() != 2023 {
		t.Fatalf("article = %+v", a)
	}
	if len(a.Blocks) != 1 || a.Blocks[0].Text != "Hello there, reader." {
		t.Fatalf("blocks = %#v", a.Blocks)
	}
	args, _ := os.ReadFile(argsPath)
	if strings.Join(strings.Fields(string(args)), " ") != "parse --json -- https://paulgraham.com/greatwork.html" {
		t.Fatalf("args = %q", args)
	}
}

func TestExtractFailsWithoutReadableText(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "defuddle")
	os.WriteFile(bin, []byte("#!/bin/sh\necho '{\"title\":\"Paywalled\",\"content\":\"<div></div>\"}'\n"), 0o755)
	if _, err := Extract(context.Background(), bin, "https://example.com"); err == nil || !strings.Contains(err.Error(), "no readable text") {
		t.Fatalf("err = %v", err)
	}
}

func TestExtractReportsDefuddleErrors(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "defuddle")
	os.WriteFile(bin, []byte("#!/bin/sh\necho 'Error: fetch failed: 403' >&2\nexit 1\n"), 0o755)
	if _, err := Extract(context.Background(), bin, "https://example.com"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err = %v", err)
	}
}

func TestBlocksDropNoteMarkersAndPlainNotesSection(t *testing.T) {
	got := Blocks(`<font>Work hard. [1] Then rest.[12]<br><br>Notes<br><br>[1] An endnote.<br><br>Thanks to friends.</font>`, "")
	want := []Block{{Text: "Work hard. Then rest."}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("blocks = %#v", got)
	}
}

func TestBlocksCloseSpacesLeftByInlineLinks(t *testing.T) {
	got := Blocks(`<p>An <a href="/x">XML</a> -based language from the <a href="/w">W3C</a> 's group (<a href="/y">SSML</a> ) , mostly. Temperatures of -5 stay.</p>`, "")
	if len(got) != 1 || got[0].Text != "An XML-based language from the W3C's group (SSML), mostly. Temperatures of -5 stay." {
		t.Fatalf("blocks = %#v", got)
	}
}

func TestFromTextDropsHeadingThatRepeatsGivenTitle(t *testing.T) {
	a := FromText("A note to self", "# A note to self\n\nBody text.\n\n## Next\n\nMore.")
	if len(a.Blocks) != 3 || a.Blocks[0].Text != "Body text." {
		t.Fatalf("blocks = %#v", a.Blocks)
	}
}
