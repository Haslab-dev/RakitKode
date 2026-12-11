package tui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestProviderWizard_AddFetchEnableDisable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"test-model-a"},{"id":"test-model-b"}]}`))
	}))
	defer srv.Close()

	e, sessID := setupTestEngineWithMCPAndSkills(t)
	m := resize(New(e, sessID), 120, 35)

	// Open /provider wizard
	_, _ = m.handleSlashInput("/provider add")
	if !m.providerWiz.open || m.providerWiz.mode != provModeType {
		t.Fatalf("expected provider wizard open at type step, got open=%v mode=%v", m.providerWiz.open, m.providerWiz.mode)
	}

	// Select OpenAI-compatible (1)
	_, _ = m.handleProviderWizardKey(tea.KeyPressMsg{Code: '1', Text: "1"})
	if m.providerWiz.mode != provModeName {
		t.Fatalf("expected provModeName, got %v", m.providerWiz.mode)
	}

	// Type name
	m.providerWiz.nameInput = "MyProxy"
	_, _ = m.handleProviderWizardKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.providerWiz.mode != provModeEndpoint {
		t.Fatalf("expected provModeEndpoint, got %v", m.providerWiz.mode)
	}

	// Set endpoint to mock server
	m.providerWiz.urlInput = srv.URL + "/v1"
	_, _ = m.handleProviderWizardKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.providerWiz.mode != provModeKey {
		t.Fatalf("expected provModeKey, got %v", m.providerWiz.mode)
	}

	// Submit API key -> triggers async fetch
	m.providerWiz.keyInput = "sk-test"
	_, cmd := m.handleProviderWizardKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected async fetch command after API key")
	}
	msg := cmd()
	updated, _ := m.Update(msg)
	m2 := updated.(Model)
	if m2.providerWiz.mode != provModeList {
		t.Fatalf("expected auto-save to provModeList after fetch, got %v (err=%s)", m2.providerWiz.mode, m2.providerWiz.fetchErr)
	}
	if len(m2.providerWiz.profiles) == 0 || len(m2.providerWiz.profiles[len(m2.providerWiz.profiles)-1].AvailableModels) != 2 {
		t.Fatalf("expected all 2 fetched models saved, got %+v", m2.providerWiz.profiles)
	}

	// Shift+Tab cycles reasoning effort
	m2.cycleReasoningEffort()
	if m2.effortSet != "low" {
		t.Fatalf("expected first shift+tab effort 'low', got %q", m2.effortSet)
	}
	m2.cycleReasoningEffort()
	if m2.effortSet != "medium" {
		t.Fatalf("expected second shift+tab effort 'medium', got %q", m2.effortSet)
	}

	// Toggle enable/disable via /provider disable & enable
	lines, _ := m2.handleSlashInput("/provider disable myproxy")
	if !strings.Contains(stripAnsi(strings.Join(lines, "\n")), "enabled=false") {
		t.Fatalf("expected enabled=false, got %v", lines)
	}
	lines, _ = m2.handleSlashInput("/provider enable myproxy")
	if !strings.Contains(stripAnsi(strings.Join(lines, "\n")), "enabled=true") {
		t.Fatalf("expected enabled=true, got %v", lines)
	}

	// Edit API key via 'k' shortcut in provider wizard list
	m2.openProviderWizard()
	_, _ = m2.handleProviderWizardKey(tea.KeyPressMsg{Code: 'k', Text: "k"})
	if m2.providerWiz.mode != provModeEditKey {
		t.Fatalf("expected provModeEditKey on 'k', got %v", m2.providerWiz.mode)
	}
	m2.providerWiz.keyInput = "sk-rotated-key"
	_, _ = m2.handleProviderWizardKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m2.providerWiz.mode != provModeList {
		t.Fatalf("expected provModeList after saving key, got %v", m2.providerWiz.mode)
	}

	// Edit API key via /provider key command
	lines, _ = m2.handleSlashInput("/provider key myproxy sk-slash-key")
	if !strings.Contains(stripAnsi(strings.Join(lines, "\n")), "updated API key") {
		t.Fatalf("expected updated API key confirmation, got %v", lines)
	}
}

func TestMCPWizard_ParseCLIAndJSON(t *testing.T) {
	e, sessID := setupTestEngineWithMCPAndSkills(t)
	m := resize(New(e, sessID), 120, 35)

	_, _ = m.handleSlashInput("/mcp add claude mcp add my-http --transport http https://mcp.example.com/mcp --header \"Authorization: Bearer tok\"")
	if !m.mcpWiz.open || m.mcpWiz.mode != mcpModePreview || len(m.mcpWiz.parsed) != 1 {
		t.Fatalf("expected MCP preview mode with 1 server, got open=%v mode=%v parsed=%v", m.mcpWiz.open, m.mcpWiz.mode, m.mcpWiz.parsed)
	}
	if m.mcpWiz.parsed[0].Name != "my-http" || m.mcpWiz.parsed[0].Type != "http" {
		t.Fatalf("unexpected parsed MCP: %+v", m.mcpWiz.parsed[0])
	}

	// Pressing 'i' in mcpModeList triggers auto-import
	m.openMCPWizard()
	_, cmd := m.handleMCPWizardKey(tea.KeyPressMsg{Code: 'i', Text: "i"})
	if cmd == nil {
		t.Fatal("expected async auto-import cmd on 'i'")
	}
	msg := cmd()
	updated, _ := m.Update(msg)
	m2 := updated.(Model)
	if m2.mcpWiz.busy {
		t.Fatal("expected busy=false after mcpSavedMsg")
	}
}

func TestSkillsWizard_InstallFromLocalPath(t *testing.T) {
	e, sessID := setupTestEngineWithMCPAndSkills(t)
	m := resize(New(e, sessID), 120, 35)

	srcDir := filepath.Join(t.TempDir(), "custom-lint")
	if err := os.MkdirAll(srcDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("---\nname: custom-lint\ndescription: Custom linter\n---\n\nRun lint."), 0644); err != nil {
		t.Fatal(err)
	}

	_, cmd := m.handleSlashInput("/skills install " + srcDir)
	if cmd == nil {
		t.Fatal("expected async install command")
	}
	msg := cmd()
	updated, _ := m.Update(msg)
	m2 := updated.(Model)
	if m2.skillsWiz.errMsg != "" {
		t.Fatalf("unexpected install error: %s", m2.skillsWiz.errMsg)
	}
	found := false
	for _, s := range e.Skills() {
		if s.Name == "custom-lint" {
			found = true
		}
	}
	if !found {
		t.Fatal("expected custom-lint skill to be registered in engine")
	}
}

func TestSkillsSlashOpensWizardWithoutTimelineDump(t *testing.T) {
	e, sessID := setupTestEngineWithMCPAndSkills(t)
	m := resize(New(e, sessID), 120, 35)
	before := len(m.transcript)

	lines, _ := m.handleSlashInput("/skills")
	if len(lines) != 0 {
		t.Fatalf("expected /skills to not dump skill list to timeline, got %d lines", len(lines))
	}
	if !m.skillsWiz.open {
		t.Fatal("expected /skills to open skills wizard")
	}
	if len(m.transcript) != before {
		t.Fatalf("expected transcript length %d unchanged, got %d", before, len(m.transcript))
	}
	if out := m.renderSkillsWizard(); out == "" {
		t.Fatal("expected rendered skills wizard output")
	}
}

func TestSkillsWizard_EnterUsesSkillAndAllowsTyping(t *testing.T) {
	e, sessID := setupTestEngineWithMCPAndSkills(t)
	m := resize(New(e, sessID), 120, 35)

	m.handleSlashInput("/skills")
	if !m.skillsWiz.open || len(m.skillsWiz.view) == 0 {
		t.Fatal("expected open skills wizard with items")
	}
	wantName := m.skillsWiz.view[0].Name

	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, Text: "enter"})
	m2 := updated.(Model)
	if m2.skillsWiz.open {
		t.Fatal("expected enter on skill list to close skills wizard")
	}
	if m2.menuOpen {
		t.Fatal("expected slash menu to stay closed after selecting a skill")
	}
	wantPrefix := "/skill:" + wantName + " "
	if got := m2.textarea.Value(); got != wantPrefix {
		t.Fatalf("textarea = %q, want %q", got, wantPrefix)
	}
}

func TestSlashMenuNavigationSurvivesNonTextUpdate(t *testing.T) {
	m := resize(newTestModel(t), 100, 30)

	updated, _ := m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = updated.(Model)
	if !m.menuOpen {
		t.Fatal("expected '/' to open slash menu")
	}

	updated, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown, Text: "down"})
	m = updated.(Model)
	if m.menuSelected != 1 {
		t.Fatalf("expected menuSelected=1 after down, got %d", m.menuSelected)
	}

	// Simulate non-text update (e.g. cursor blink / focus): selection must NOT snap back to 0.
	updated, _ = m.Update(tea.FocusMsg{})
	m = updated.(Model)
	if !m.menuOpen || m.menuSelected != 1 {
		t.Fatalf("non-text Update reset slash menu selection: open=%v sel=%d", m.menuOpen, m.menuSelected)
	}
}
