package narrate

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/carterworks/podmaker/internal/article"
)

func TestRenderDropsOptionalPartsWithEmptyValues(t *testing.T) {
	vars := map[string]string{"title": "Great Work", "author": "", "site": "paulgraham.com"}
	tests := map[string]string{
		"{title}[, by {author}][, from {site}].": "Great Work, from paulgraham.com.",
		"[{author} wrote ]{title}.":              "Great Work.",
		"Unknown {nope} stays.":                  "Unknown {nope} stays.",
		"  ":                                     "",
		"Unclosed [bracket {title}":              "Unclosed [bracket Great Work",
	}
	for tmpl, want := range tests {
		if got := Render(tmpl, vars); got != want {
			t.Errorf("Render(%q) = %q, want %q", tmpl, got, want)
		}
	}
}

func TestSentencesSplitOnTerminalPunctuation(t *testing.T) {
	got := Sentences(`He said "Stop." Then e.g. nothing happened! Was it 3.5 times? Yes… Fine`)
	want := []string{`He said "Stop."`, "Then e.g. nothing happened!", "Was it 3.5 times?", "Yes…", "Fine"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sentences = %#v", got)
	}
}

func TestPlanFramesArticleWithIntroAndOutro(t *testing.T) {
	a := article.Article{
		Title: "Great Work",
		Site:  "paulgraham.com",
		Blocks: []article.Block{
			{Text: "First paragraph."},
			{Text: "Part Two", Heading: true},
			{Text: "Second paragraph."},
		},
	}
	chunks := Plan(a, "{title}[, from {site}].", "That was {title}.", map[string]string{"feed": "Reading"}, 1500)
	var texts []string
	for _, c := range chunks {
		texts = append(texts, c.Text)
	}
	want := []string{"Great Work, from paulgraham.com.", "First paragraph.", "Part Two", "Second paragraph.", "That was Great Work."}
	if !reflect.DeepEqual(texts, want) {
		t.Fatalf("texts = %#v", texts)
	}
	if !chunks[2].Heading || chunks[1].Heading {
		t.Fatal("heading flag not carried")
	}
	if chunks[1].Pause >= chunks[0].Pause || chunks[1].Pause >= time.Second || chunks[2].Pause == 0 {
		t.Fatalf("pauses = %v %v %v", chunks[0].Pause, chunks[1].Pause, chunks[2].Pause)
	}
	if chunks[len(chunks)-1].Pause != 0 {
		t.Fatalf("final pause = %v", chunks[len(chunks)-1].Pause)
	}
}

func TestPlanSkipsEmptyTemplates(t *testing.T) {
	chunks := Plan(article.Article{Title: "T", Blocks: []article.Block{{Text: "Only."}}}, "", " ", nil, 1500)
	if len(chunks) != 1 || chunks[0].Text != "Only." {
		t.Fatalf("chunks = %+v", chunks)
	}
}

func TestPlanSplitsLongParagraphsAtSentencesWithinLimit(t *testing.T) {
	sentence := "Start " + strings.Repeat("word ", 30) + "end."
	long := strings.TrimSpace(strings.Repeat(sentence+" ", 10))
	chunks := Plan(article.Article{Blocks: []article.Block{{Text: long}}}, "", "", nil, 400)
	if len(chunks) < 4 {
		t.Fatalf("expected the paragraph to be split, got %d chunks", len(chunks))
	}
	var joined []string
	for i, c := range chunks {
		if len([]rune(c.Text)) > 400 {
			t.Fatalf("chunk %d has %d chars", i, len([]rune(c.Text)))
		}
		if !strings.HasSuffix(c.Text, "end.") {
			t.Fatalf("chunk %d does not end at a sentence: %q", i, c.Text)
		}
		if i < len(chunks)-1 && c.Pause != 0 {
			t.Fatalf("pause inside a paragraph at chunk %d", i)
		}
		joined = append(joined, c.Text)
	}
	if strings.Join(joined, " ") != long {
		t.Fatal("splitting lost or changed text")
	}
}

func TestPlanSplitsOverlongSentenceAtWords(t *testing.T) {
	huge := strings.TrimSpace(strings.Repeat("blah ", 200))
	chunks := Plan(article.Article{Blocks: []article.Block{{Text: huge}}}, "", "", nil, 300)
	var joined []string
	for _, c := range chunks {
		if len([]rune(c.Text)) > 300 {
			t.Fatalf("chunk too long: %d", len([]rune(c.Text)))
		}
		joined = append(joined, c.Text)
	}
	if strings.Join(joined, " ") != huge {
		t.Fatal("splitting lost text")
	}
}

func TestCuesSpreadChunkTimeAcrossSentences(t *testing.T) {
	cues := cuesFor("One two. Three four five six.", 10*time.Second, 6*time.Second)
	if len(cues) != 2 {
		t.Fatalf("cues = %+v", cues)
	}
	if cues[0].start != 10*time.Second || cues[1].end != 16*time.Second || cues[0].end != cues[1].start {
		t.Fatalf("cues = %+v", cues)
	}
	if cues[0].end-cues[0].start >= cues[1].end-cues[1].start {
		t.Fatal("shorter sentence should get less time")
	}
}

func TestPlanDoesNotRepeatSiteAsAuthor(t *testing.T) {
	a := article.Article{Title: "SSML", Author: "Wikipedia", Site: "Wikipedia", Blocks: []article.Block{{Text: "Body."}}}
	chunks := Plan(a, DefaultIntro, "", nil, 1500)
	if chunks[0].Text != "SSML, from Wikipedia." {
		t.Fatalf("intro = %q", chunks[0].Text)
	}
}
