package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestInAppMouseDragSelectionAndScroll(t *testing.T) {
	m := resize(newTestModel(t), 100, 24)
	m.transcript = nil
	for i := 0; i < 30; i++ {
		m.appendBlock("line-" + string(rune('A'+i%26)) + " hello world sample text")
	}
	m.refreshViewport()
	m.viewport.GotoTop()
	m.stuckBottom = false

	top := m.viewportOriginY()
	m.handleMouseClick(tea.MouseClickMsg{Button: tea.MouseLeft, X: 7, Y: top})
	if !m.selActive {
		t.Fatal("expected selActive=true on left click inside viewport")
	}

	// Dragging below viewport auto-scrolls down while extending selection.
	m.handleMouseMotion(tea.MouseMotionMsg{X: 17, Y: top + m.viewport.Height() + 1})
	if !m.selHas {
		t.Fatal("expected selHas=true after drag")
	}
	if m.viewport.YOffset() == 0 {
		t.Fatal("expected dragging below viewport to auto-scroll down")
	}

	got := m.extractSelectedText()
	if !strings.Contains(got, "hello world") {
		t.Fatalf("expected extracted selection to contain 'hello world', got %q", got)
	}

	hl := m.highlightSelection(m.viewport.View())
	if !strings.Contains(hl, "\x1b[7m") {
		t.Fatal("expected reverse-video highlight in viewport view")
	}

	m.handleMouseRelease(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: 17, Y: top + 1})
	if m.selActive || m.selHas {
		t.Fatal("expected selection cleared after mouse release")
	}
}
