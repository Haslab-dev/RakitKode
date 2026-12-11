package tui

import (
	"testing"

	"github.com/Haslab-dev/RakitKode/tools"
	tea "charm.land/bubbletea/v2"
)

func TestEscNeverQuitsAndCtrlCExits(t *testing.T) {
	m := resize(newTestModel(t), 100, 30)

	// Idle + empty: Esc must NOT quit.
	handled, cmd := m.interceptKey(tea.KeyPressMsg{Code: tea.KeyEsc, Text: "esc"})
	if !handled {
		t.Fatal("esc should be handled when idle")
	}
	if cmd != nil {
		if _, isQuit := cmd().(tea.QuitMsg); isQuit {
			t.Fatal("esc must never quit when idle")
		}
	}

	// Busy: first Esc stops turn, second Esc still must NOT quit.
	m.busy = true
	handled, cmd = m.interceptKey(tea.KeyPressMsg{Code: tea.KeyEsc, Text: "esc"})
	if !handled || !m.cancelRequested {
		t.Fatal("first esc while busy must request cancellation")
	}
	if cmd != nil {
		if _, isQuit := cmd().(tea.QuitMsg); isQuit {
			t.Fatal("first esc while busy must not quit")
		}
	}
	handled, cmd = m.interceptKey(tea.KeyPressMsg{Code: tea.KeyEsc, Text: "esc"})
	if !handled {
		t.Fatal("second esc while busy should be handled")
	}
	if cmd != nil {
		if _, isQuit := cmd().(tea.QuitMsg); isQuit {
			t.Fatal("second esc while busy must not quit")
		}
	}
	m.busy = false
	m.cancelRequested = false

	// Slash menu open: Esc closes menu without quitting.
	m.menuOpen = true
	m.textarea.SetValue("/mo")
	handled, cmd = m.interceptKey(tea.KeyPressMsg{Code: tea.KeyEsc, Text: "esc"})
	if !handled || m.menuOpen || m.textarea.Value() != "" {
		t.Fatalf("esc should close slash menu and clear input, menuOpen=%v val=%q", m.menuOpen, m.textarea.Value())
	}
	if cmd != nil {
		if _, isQuit := cmd().(tea.QuitMsg); isQuit {
			t.Fatal("esc in slash menu must not quit")
		}
	}

	// Resume session picker open: Esc returns to session without quitting.
	m.sessPicker.open = true
	handled, cmd = m.interceptKey(tea.KeyPressMsg{Code: tea.KeyEsc, Text: "esc"})
	if !handled || m.sessPicker.open {
		t.Fatalf("esc should close session picker, open=%v", m.sessPicker.open)
	}
	if cmd != nil {
		if _, isQuit := cmd().(tea.QuitMsg); isQuit {
			t.Fatal("esc in session picker must not quit")
		}
	}

	// Ctrl+C when idle exits.
	handled, cmd = m.interceptKey(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if !handled || cmd == nil {
		t.Fatal("ctrl+c when idle must return quit cmd")
	}
	if _, isQuit := cmd().(tea.QuitMsg); !isQuit {
		t.Fatal("ctrl+c when idle must produce tea.QuitMsg")
	}
}

func TestEscClosesAskPrompt(t *testing.T) {
	m := resize(newTestModel(t), 100, 30)

	// In write-in mode with options: first Esc exits write-in, second Esc closes ask.
	m.pendingAsk = &askState{
		questions: []tools.AskQuestion{
			{ID: "q1", Question: "Pick one", Options: []string{"A", "B"}},
		},
		picks:   map[string][]string{},
		writing: true,
	}
	handled, cmd := m.interceptKey(tea.KeyPressMsg{Code: tea.KeyEsc, Text: "esc"})
	if !handled || m.pendingAsk == nil || m.pendingAsk.writing {
		t.Fatalf("first esc in write-in mode should return to options, ask=%v", m.pendingAsk)
	}
	if cmd != nil {
		if _, isQuit := cmd().(tea.QuitMsg); isQuit {
			t.Fatal("esc in ask write-in must not quit")
		}
	}
	handled, cmd = m.interceptKey(tea.KeyPressMsg{Code: tea.KeyEsc, Text: "esc"})
	if !handled || m.pendingAsk != nil {
		t.Fatal("second esc on ask prompt must close pendingAsk")
	}
	if cmd != nil {
		if _, isQuit := cmd().(tea.QuitMsg); isQuit {
			t.Fatal("esc closing ask must not quit")
		}
	}

	// Free-text ask (no options): single Esc closes ask.
	m.pendingAsk = &askState{
		questions: []tools.AskQuestion{
			{ID: "q2", Question: "Type answer"},
		},
		picks: map[string][]string{},
	}
	handled, _ = m.interceptKey(tea.KeyPressMsg{Code: tea.KeyEsc, Text: "esc"})
	if !handled || m.pendingAsk != nil {
		t.Fatal("esc on free-text ask must close pendingAsk")
	}
}
