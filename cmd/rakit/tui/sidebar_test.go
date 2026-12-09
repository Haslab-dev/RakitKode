package tui

import (
	"strings"
	"testing"
)

func TestSidebarVisibilityAndToggle(t *testing.T) {
	m := New(nil, "s1")
	m.ready = true
	m.height = 36

	m.width = 90
	if m.sidebarVisible() {
		t.Fatal("sidebar should be hidden on narrow terminals (<112)")
	}
	if m.mainWidth() != 90 {
		t.Fatalf("mainWidth = %d, want 90", m.mainWidth())
	}

	m.width = 130
	if !m.sidebarVisible() {
		t.Fatal("sidebar should be visible on wide terminals (>=112)")
	}
	if m.mainWidth() >= 130 {
		t.Fatalf("mainWidth should leave room for sidebar, got %d", m.mainWidth())
	}
	out := m.renderSidebar()
	if !strings.Contains(out, "SESSION") || !strings.Contains(out, "MODEL & CONTEXT") {
		t.Fatalf("unexpected sidebar output: %s", out)
	}

	m.sidebarHidden = true
	if m.sidebarVisible() {
		t.Fatal("sidebar should stay hidden when toggled off")
	}
}

func TestSidebarAndPetVisibleOnWideTerminal(t *testing.T) {
	m := New(nil, "s1")
	m.ready = true
	m.width = 160
	m.height = 40
	m.syncLayout()

	if !m.sidebarVisible() {
		t.Fatal("expected sidebarVisible() == true for 160x40")
	}
	barW := len([]rune(stripAnsi(m.renderStatusBar())))
	if barW > m.mainWidth() {
		t.Fatalf("statusBar width %d exceeds mainWidth %d", barW, m.mainWidth())
	}
	viewStr := stripAnsi(m.View().Content)
	if !strings.Contains(viewStr, "COMPANION") {
		t.Fatalf("expected COMPANION pet card in rendered View on wide terminal")
	}
}
