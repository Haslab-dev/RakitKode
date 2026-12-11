package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func TestPetAnimationsAndMoods(t *testing.T) {
	m := Model{
		width:  120,
		height: 40,
		status: "ready",
	}

	// Idle blink vs open eyes across ticks.
	m.tick = 0
	blink := stripAnsi(m.renderMiniPet())
	m.tick = 10
	awake := stripAnsi(m.renderMiniPet())
	if blink == awake {
		t.Fatalf("expected idle pet to animate blink vs awake, both %q", blink)
	}

	// Thinking, writing, happy moods produce distinct 3-line sidebar cards.
	m.busy = true
	m.cur.reasoning = 0
	m.cur.text = -1
	if m.currentPetMood() != petMoodThinking {
		t.Fatalf("expected petMoodThinking, got %v", m.currentPetMood())
	}
	thinkCard := m.renderPetCard(28)
	if len(thinkCard) != 3 {
		t.Fatalf("expected 3-line pet card, got %d", len(thinkCard))
	}

	m.cur.text = 1
	if m.currentPetMood() != petMoodWriting {
		t.Fatalf("expected petMoodWriting, got %v", m.currentPetMood())
	}

	m.busy = false
	m.lastTurnAt = time.Now()
	if m.currentPetMood() != petMoodHappy {
		t.Fatalf("expected petMoodHappy, got %v", m.currentPetMood())
	}
}

func TestPetSlashCommandAndActivityLine(t *testing.T) {
	m := Model{
		width:            100,
		height:           30,
		status:           "ready",
		lastTurnDuration: 2400 * time.Millisecond,
		lastTurnTools:    5,
	}

	line := stripAnsi(m.activityLine())
	if !strings.Contains(line, "2.4s") || !strings.Contains(line, "5 tools") {
		t.Fatalf("expected elapsed time and tool count in activityLine, got %q", line)
	}

	m.pendingSlashArgs = []string{"fox"}
	lines, _ := actionPet(&m)
	if m.petSpeciesName() != "fox" || len(lines) == 0 {
		t.Fatalf("expected fox pet after /pet fox, got %q", m.petSpeciesName())
	}

	m.pendingSlashArgs = []string{"off"}
	_, _ = actionPet(&m)
	if !m.petHidden || m.renderMiniPet() != "" {
		t.Fatalf("expected pet hidden after /pet off")
	}

	m.pendingSlashArgs = []string{"bot"}
	_, _ = actionPet(&m)
	if m.petHidden || m.petSpeciesName() != "bot" {
		t.Fatalf("expected bot pet restored after /pet bot")
	}
}

func TestPasteCollapseAndImageDragDropAndSelectMode(t *testing.T) {
	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "Screen Shot 2026.png")
	if err := os.WriteFile(imgPath, []byte("fakepng"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := New(nil, "")
	m.ready = true
	m.width = 120
	m.height = 40

	// 1. Drag-and-drop image with backslash-escaped spaces.
	escaped := strings.ReplaceAll(imgPath, " ", `\ `)
	m.handleInputPaste(escaped)
	if len(m.attachedImages) != 1 || m.attachedImages[0] != imgPath {
		t.Fatalf("expected attached image %q, got %v", imgPath, m.attachedImages)
	}
	if bar := stripAnsi(m.renderAttachmentBar()); !strings.Contains(bar, "attachment_1") {
		t.Fatalf("expected attachment bar to show attachment_1, got %q", bar)
	}

	// 1b. Pasting base64 data-URI image attaches as attachment_2 without dumping base64 into textarea.
	b64 := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	m.handleInputPaste(b64)
	if len(m.attachedImages) != 2 {
		t.Fatalf("expected 2 attachments after base64 paste, got %d", len(m.attachedImages))
	}
	if strings.Contains(m.textarea.Value(), "iVBORw0KGgo") {
		t.Fatalf("base64 payload must not appear in textarea")
	}
	if bar := stripAnsi(m.renderAttachmentBar()); !strings.Contains(bar, "attachment_2") {
		t.Fatalf("expected attachment_2 in bar, got %q", bar)
	}

	// 2. Long multi-line paste collapses into a compact token and expands on submit.
	longPaste := "line1\nline2\nline3\nline4\nline5\nline6"
	m.handleInputPaste(longPaste)
	val := m.textarea.Value()
	if !strings.Contains(val, "[Pasted text #1 +6 lines]") {
		t.Fatalf("expected collapsed paste token, got %q", val)
	}
	if got := m.expandPastedTokens(val); got != longPaste {
		t.Fatalf("expanded paste mismatch: got %q, want %q", got, longPaste)
	}

	// 3. Default is wheel capture (MouseModeCellMotion) so scrolling moves only the chat viewport;
	// F3 toggles native terminal drag-to-select (MouseModeNone).
	if m.mouseSelectMode || m.View().MouseMode != tea.MouseModeCellMotion {
		t.Fatalf("expected default MouseModeCellMotion for chat viewport scrolling")
	}
	_, _ = actionSelectMode(&m)
	if !m.mouseSelectMode || m.View().MouseMode != tea.MouseModeNone {
		t.Fatalf("expected MouseModeNone after toggling F3")
	}
}
