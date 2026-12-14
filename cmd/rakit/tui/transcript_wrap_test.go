package tui

import (
	"strings"
	"testing"
)

func TestSanitizeUserTextStripsANSIAndNormalizesWhitespace(t *testing.T) {
	in := "\x1b[48;5;236mHello\x1b[0m\tWorld   \r\nLine2   "
	got := sanitizeUserText(in)
	want := "Hello  World\nLine2"
	if got != want {
		t.Fatalf("sanitizeUserText() = %q, want %q", got, want)
	}
}

func TestWrapPlainTextWrapsAtWordBoundaries(t *testing.T) {
	in := userStyle.Render("❯ ") + "Here's the workspace structure with long implementation details and verification steps"
	got := wrapPlainText(in, 40)
	for _, ln := range strings.Split(got, "\n") {
		if w := len([]rune(stripAnsi(ln))); w > 40 {
			t.Fatalf("line %q exceeds width 40 (%d)", stripAnsi(ln), w)
		}
	}
	if strings.Contains(got, "implemen\n") || strings.Contains(got, "verifi\n") {
		t.Fatalf("expected word-boundary wrap, got mid-word split:\n%s", got)
	}
}

func TestRenderBlockWrapsPlainUserBlocks(t *testing.T) {
	m := &Model{width: 56}
	m.appendBlock(userStyle.Render("❯ ") + "alpha beta gamma delta epsilon zeta eta theta iota kappa lambda")
	out := m.renderBlock(0)
	w := m.markdownWidth()
	for _, ln := range strings.Split(out, "\n") {
		if gotW := len([]rune(stripAnsi(ln))); gotW > w {
			t.Fatalf("rendered plain block line %q exceeds markdownWidth %d (%d)", stripAnsi(ln), w, gotW)
		}
	}
	if m.transcript[0].rendered == "" || m.transcript[0].renderedWidth != w {
		t.Fatalf("expected rendered cache at width %d, got width=%d", w, m.transcript[0].renderedWidth)
	}
}

func TestRenderBlockStreamsMarkdownLive(t *testing.T) {
	m := &Model{width: 100, cur: streamBlocks{reasoning: -1, text: -1}}
	m.streamText("**Hello** `world`")
	out := m.renderBlock(m.cur.text)
	if strings.Contains(out, "**Hello**") || strings.Contains(out, "`world`") {
		t.Fatalf("expected live stream block to render markdown instead of raw syntax, got %q", out)
	}
	if !strings.Contains(out, "▋") {
		t.Fatalf("expected streaming cursor in rendered output, got %q", out)
	}
}
