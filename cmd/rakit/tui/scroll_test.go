package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// fillTranscript pushes enough lines through appendBlock to overflow the
// viewport, so scroll offsets are meaningful.
func fillTranscript(m *Model, n int) {
	for i := 0; i < n; i++ {
		m.appendBlock("line")
	}
	m.refreshViewport()
}

// TestTypingDoesNotStealScrollPosition guards the "jalan sendiri" symptom:
// editing while reading scrollback used to snap the transcript back to the
// bottom on every keystroke.
func TestTypingDoesNotStealScrollPosition(t *testing.T) {
	m := resize(newTestModel(t), 80, 24)
	fillTranscript(&m, 40)

	// Scroll up deliberately, the way wheel-up / pgup does.
	m.stuckBottom = false
	m.viewport.SetYOffset(3)
	if m.viewport.YOffset() != 3 {
		t.Fatalf("precondition: offset = %d, want 3", m.viewport.YOffset())
	}

	updated, _ := m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	m = updated.(Model)

	if got := m.viewport.YOffset(); got != 3 {
		t.Fatalf("typing moved the transcript: offset = %d, want 3", got)
	}
	if m.stuckBottom {
		t.Fatal("typing must not re-pin the transcript to the bottom")
	}
	if m.textarea.Value() != "a" {
		t.Fatalf("keystroke did not reach the input: value = %q", m.textarea.Value())
	}
}

// TestRefreshViewportDoesNotCreep: re-rendering identical content must leave
// the offset untouched, otherwise spinner ticks slowly drift the view.
func TestRefreshViewportDoesNotCreep(t *testing.T) {
	m := resize(newTestModel(t), 80, 24)
	fillTranscript(&m, 40)

	m.stuckBottom = false
	m.viewport.SetYOffset(2)

	for i := 0; i < 5; i++ {
		m.refreshViewport()
		if got := m.viewport.YOffset(); got != 2 {
			t.Fatalf("refresh %d drifted the offset to %d, want 2", i, got)
		}
	}
}

// TestRefreshViewportKeepsPinnedOnResize: identical content must still follow
// the bottom when the user is pinned, because a resize changes the height
// without changing the text.
func TestRefreshViewportKeepsPinnedOnResize(t *testing.T) {
	m := resize(newTestModel(t), 80, 24)
	fillTranscript(&m, 40)
	if !m.stuckBottom {
		t.Fatal("model must start pinned")
	}

	m.syncLayout()
	m.refreshViewport()
	if !m.viewport.AtBottom() {
		t.Fatal("pinned transcript must remain at the bottom after a layout sync")
	}

	// A taller transcript arriving while pinned must still follow the bottom.
	m.appendBlock("more")
	if !m.viewport.AtBottom() {
		t.Fatal("pinned transcript must follow new output")
	}
}

// TestWheelDownOnlyRepinsAtBottom guards the other half of "jalan sendiri":
// scrolling down one notch mid-transcript used to yank the view to the very
// end, so the wheel felt like it ran away.
func TestWheelDownOnlyRepinsAtBottom(t *testing.T) {
	m := resize(newTestModel(t), 80, 24)
	fillTranscript(&m, 40)

	// Wheel up unpins.
	m.handleWheel(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.stuckBottom {
		t.Fatal("wheel up must unpin")
	}

	// Wheel down away from the bottom must stay unpinned.
	m.viewport.SetYOffset(2)
	m.handleWheel(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.stuckBottom {
		t.Fatal("wheel down away from the bottom must not re-pin")
	}

	// Wheel down at the bottom re-pins.
	m.viewport.GotoBottom()
	m.handleWheel(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if !m.stuckBottom {
		t.Fatal("wheel down at the bottom must re-pin")
	}
}

// TestHasViewportAnimation: the per-tick transcript rebuild is only needed
// when something inside it embeds the spinner. Idle streams must not rebuild,
// which is what dropped frames during scroll.
func TestHasViewportAnimation(t *testing.T) {
	m := resize(newTestModel(t), 80, 24)
	toolIdx := len(m.transcript)
	m.transcript = append(m.transcript, block{
		kind: blockTool,
		tool: &toolInfo{name: "bash", state: toolRunning},
	})
	m.transcript = append(m.transcript, block{kind: blockText, sealed: true})

	if m.hasViewportAnimation() {
		t.Fatal("an idle model must not report animation")
	}

	m.busy = true
	if !m.hasViewportAnimation() {
		t.Fatal("a running tool block must report animation while busy")
	}

	// Finish the tool and add no live reasoning: nothing left to animate.
	m.transcript[toolIdx].tool.state = toolOK
	if m.hasViewportAnimation() {
		t.Fatal("a finished tool block must not report animation")
	}

	// An unsealed reasoning block animates.
	m.transcript = append(m.transcript, block{kind: blockReasoning, sealed: false})
	if !m.hasViewportAnimation() {
		t.Fatal("a live reasoning block must report animation")
	}
}

// TestViewportNeverNegativeHeight: with absurdly small terminals the viewport
// used to be floored at 3 rows, which made the assembled frame taller than the
// screen. An overflowing alt-screen frame is what smears rows and leaves
// ghost text behind.
func TestViewportNeverNegativeHeight(t *testing.T) {
	for _, h := range []int{5, 6, 8, 12, 24, 40} {
		m := resize(newTestModel(t), 80, h)
		if got := m.viewport.Height(); got < 1 {
			t.Fatalf("height %d: viewport height = %d, want >= 1", h, got)
		}
	}
}

// TestFrameFitsUsualTerminals: the composed view must not be taller than the
// terminal at realistic sizes, which is the precondition for a clean redraw.
func TestFrameFitsUsualTerminals(t *testing.T) {
	sizes := []struct{ w, h int }{
		{80, 24}, {100, 30}, {120, 40}, {60, 20}, {132, 43},
	}
	for _, s := range sizes {
		m := resize(newTestModel(t), s.w, s.h)
		fillTranscript(&m, 60)
		frames := strings.Count(m.View().Content, "\n") + 1
		if frames > s.h {
			t.Fatalf("%dx%d: view has %d rows, exceeds terminal height", s.w, s.h, frames)
		}
	}
}
