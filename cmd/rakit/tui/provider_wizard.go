package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Haslab-dev/RakitKode/llm"
)

type provWizardMode int

const (
	provModeClosed provWizardMode = iota
	provModeList
	provModeType
	provModeName
	provModeEndpoint
	provModeKey
	provModeModels
	provModeEditKey
	provModeEditURL
)

type providerWizard struct {
	open bool
	mode provWizardMode

	profiles []llm.ProviderProfile
	sel      int

	// Add / edit wizard state
	editingID    string
	editingName  string
	apiType      string // "openai" | "anthropic"
	typeSel      int    // 0 = openai, 1 = anthropic
	nameInput    string
	urlInput     string
	keyInput     string
	manualModels string

	fetching  bool
	fetchErr  string
	models    []string
	selected  map[string]bool
	modelSel  int
	statusMsg string
}

type providerModelsFetchedMsg struct {
	providerID string
	models     []string
	err        error
	forWizard  bool
}

func (m *Model) openProviderWizard() {
	m.providerWiz = providerWizard{
		open:     true,
		mode:     provModeList,
		selected: make(map[string]bool),
	}
	m.reloadProviderWizardList()
}

func (m *Model) reloadProviderWizardList() {
	if m.eng != nil {
		m.providerWiz.profiles = m.eng.Profiles()
	}
	if m.providerWiz.sel >= len(m.providerWiz.profiles) {
		m.providerWiz.sel = len(m.providerWiz.profiles) - 1
	}
	if m.providerWiz.sel < 0 {
		m.providerWiz.sel = 0
	}
}

func (m *Model) fetchProviderModelsCmd(providerID, apiKey, baseURL, apiType string, forWizard bool) tea.Cmd {
	eng := m.eng
	return func() tea.Msg {
		if eng == nil || eng.LLM() == nil {
			return providerModelsFetchedMsg{providerID: providerID, err: fmt.Errorf("no LLM client"), forWizard: forWizard}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if !forWizard && providerID != "" {
			models, err := eng.LLM().RefreshProviderModels(ctx, providerID)
			return providerModelsFetchedMsg{providerID: providerID, models: models, err: err, forWizard: false}
		}
		models, err := eng.LLM().FetchModelsWithType(ctx, apiKey, baseURL, apiType)
		return providerModelsFetchedMsg{providerID: providerID, models: models, err: err, forWizard: true}
	}
}

func (m *Model) handleProviderWizardKey(msg tea.KeyPressMsg) (bool, tea.Cmd) {
	if !m.providerWiz.open {
		return false, nil
	}
	key := msg.String()
	pw := &m.providerWiz

	if key == "ctrl+c" || key == "ctrl+d" {
		return true, tea.Quit
	}

	switch pw.mode {
	case provModeList:
		switch key {
		case "esc", "q":
			pw.open = false
			pw.mode = provModeClosed
			return true, nil
		case "up", "ctrl+p":
			if pw.sel > 0 {
				pw.sel--
			}
			return true, nil
		case "down", "ctrl+n":
			if pw.sel < len(pw.profiles)-1 {
				pw.sel++
			}
			return true, nil
		case "k":
			if pw.sel < len(pw.profiles) {
				p := pw.profiles[pw.sel]
				pw.editingID = p.ID
				pw.editingName = p.Name
				pw.keyInput = ""
				pw.statusMsg = ""
				pw.mode = provModeEditKey
			}
			return true, nil
		case "u":
			if pw.sel < len(pw.profiles) {
				p := pw.profiles[pw.sel]
				pw.editingID = p.ID
				pw.editingName = p.Name
				pw.urlInput = p.BaseURL
				pw.statusMsg = ""
				pw.mode = provModeEditURL
			}
			return true, nil
		case "a":
			pw.mode = provModeType
			pw.typeSel = 0
			pw.apiType = "openai"
			pw.nameInput = ""
			pw.urlInput = ""
			pw.keyInput = ""
			pw.manualModels = ""
			pw.models = nil
			pw.selected = make(map[string]bool)
			pw.fetchErr = ""
			pw.statusMsg = ""
			return true, nil
		case " ", "e":
			if pw.sel < len(pw.profiles) && m.eng != nil && m.eng.LLM() != nil {
				p := pw.profiles[pw.sel]
				updated, err := m.eng.LLM().SetProviderEnabled(p.ID, !p.Enabled)
				if err != nil {
					pw.statusMsg = "error: " + err.Error()
				} else {
					state := "disabled"
					if updated.Enabled {
						state = "enabled"
					}
					pw.statusMsg = fmt.Sprintf("%s %s", updated.Name, state)
					m.reloadProviderWizardList()
				}
			}
			return true, nil
		case "f":
			if pw.sel < len(pw.profiles) && !pw.fetching {
				p := pw.profiles[pw.sel]
				pw.fetching = true
				pw.fetchErr = ""
				pw.statusMsg = "fetching latest models for " + p.Name + "…"
				return true, m.fetchProviderModelsCmd(p.ID, p.APIKey, p.BaseURL, p.APIType, false)
			}
			return true, nil
		case "d":
			if pw.sel < len(pw.profiles) && m.eng != nil && m.eng.LLM() != nil {
				p := pw.profiles[pw.sel]
				if err := m.eng.LLM().DeleteProviderProfile(p.ID); err != nil {
					pw.statusMsg = "error: " + err.Error()
				} else {
					pw.statusMsg = "deleted " + p.Name
					m.reloadProviderWizardList()
				}
			}
			return true, nil
		case "enter":
			if pw.sel < len(pw.profiles) {
				p := pw.profiles[pw.sel]
				pw.open = false
				pw.mode = provModeClosed
				m.openModelPicker(p.Name)
			}
			return true, nil
		}
		return true, nil

	case provModeType:
		switch key {
		case "esc":
			pw.mode = provModeList
			return true, nil
		case "up", "down", "tab", "left", "right":
			pw.typeSel = 1 - pw.typeSel
			return true, nil
		case "1":
			pw.typeSel = 0
			pw.apiType = "openai"
			pw.urlInput = "https://api.openai.com/v1"
			pw.mode = provModeName
			return true, nil
		case "2":
			pw.typeSel = 1
			pw.apiType = "anthropic"
			pw.urlInput = "https://api.anthropic.com/v1"
			pw.mode = provModeName
			return true, nil
		case "enter":
			if pw.typeSel == 1 {
				pw.apiType = "anthropic"
				pw.urlInput = "https://api.anthropic.com/v1"
			} else {
				pw.apiType = "openai"
				pw.urlInput = "https://api.openai.com/v1"
			}
			pw.mode = provModeName
			return true, nil
		}
		return true, nil

	case provModeName:
		switch key {
		case "esc":
			pw.mode = provModeType
			return true, nil
		case "enter":
			if strings.TrimSpace(pw.nameInput) == "" {
				pw.statusMsg = "provider name cannot be empty"
				return true, nil
			}
			pw.statusMsg = ""
			pw.mode = provModeEndpoint
			return true, nil
		case "backspace":
			pw.nameInput = trimLastRune(pw.nameInput)
			return true, nil
		default:
			if msg.Text != "" {
				pw.nameInput += msg.Text
			}
			return true, nil
		}

	case provModeEndpoint:
		switch key {
		case "esc":
			pw.mode = provModeName
			return true, nil
		case "enter":
			if strings.TrimSpace(pw.urlInput) == "" {
				pw.statusMsg = "endpoint URL cannot be empty"
				return true, nil
			}
			pw.statusMsg = ""
			pw.mode = provModeKey
			return true, nil
		case "backspace":
			pw.urlInput = trimLastRune(pw.urlInput)
			return true, nil
		default:
			if msg.Text != "" {
				pw.urlInput += msg.Text
			}
			return true, nil
		}

	case provModeKey:
		switch key {
		case "esc":
			pw.mode = provModeEndpoint
			return true, nil
		case "enter":
			pw.fetching = true
			pw.fetchErr = ""
			pw.statusMsg = "fetching models from " + pw.urlInput + "…"
			pw.mode = provModeModels
			return true, m.fetchProviderModelsCmd("", strings.TrimSpace(pw.keyInput), strings.TrimSpace(pw.urlInput), pw.apiType, true)
		case "backspace":
			pw.keyInput = trimLastRune(pw.keyInput)
			return true, nil
		default:
			if msg.Text != "" {
				pw.keyInput += msg.Text
			}
			return true, nil
		}

	case provModeModels:
		switch key {
		case "esc":
			pw.mode = provModeKey
			return true, nil
		case "up", "ctrl+p":
			if pw.modelSel > 0 {
				pw.modelSel--
			}
			return true, nil
		case "down", "ctrl+n":
			if pw.modelSel < len(pw.models)-1 {
				pw.modelSel++
			}
			return true, nil
		case " ":
			if len(pw.models) > 0 && pw.modelSel < len(pw.models) {
				id := pw.models[pw.modelSel]
				pw.selected[id] = !pw.selected[id]
			} else if len(pw.models) == 0 {
				pw.manualModels += " "
			}
			return true, nil
		case "ctrl+a":
			if len(pw.models) > 0 {
				allSelected := true
				for _, id := range pw.models {
					if !pw.selected[id] {
						allSelected = false
						break
					}
				}
				for _, id := range pw.models {
					pw.selected[id] = !allSelected
				}
			}
			return true, nil
		case "ctrl+r":
			if !pw.fetching {
				pw.fetching = true
				pw.fetchErr = ""
				pw.statusMsg = "re-fetching latest models…"
				return true, m.fetchProviderModelsCmd("", strings.TrimSpace(pw.keyInput), strings.TrimSpace(pw.urlInput), pw.apiType, true)
			}
			return true, nil
		case "enter":
			if pw.fetching {
				return true, nil
			}
			var selModels []string
			if len(pw.models) > 0 {
				for _, id := range pw.models {
					if pw.selected[id] {
						selModels = append(selModels, id)
					}
				}
				if len(selModels) == 0 {
					// Default to highlighted or first model
					idx := pw.modelSel
					if idx < 0 || idx >= len(pw.models) {
						idx = 0
					}
					selModels = []string{pw.models[idx]}
				}
			} else {
				for _, part := range strings.Split(pw.manualModels, ",") {
					if t := strings.TrimSpace(part); t != "" {
						selModels = append(selModels, t)
					}
				}
				pw.models = selModels
			}
			if len(selModels) == 0 {
				pw.statusMsg = "enter at least one model id (comma-separated)"
				return true, nil
			}
			name := strings.TrimSpace(pw.nameInput)
			prof := llm.ProviderProfile{
				ID:              slugifyProviderID(name),
				Name:            name,
				APIType:         pw.apiType,
				APIKey:          strings.TrimSpace(pw.keyInput),
				BaseURL:         strings.TrimSpace(pw.urlInput),
				Enabled:         true,
				AvailableModels: pw.models,
				SelectedModels:  selModels,
			}
			if m.eng != nil && m.eng.LLM() != nil {
				if _, err := m.eng.LLM().UpsertProviderProfile(prof); err != nil {
					pw.statusMsg = "save error: " + err.Error()
					return true, nil
				}
				// Also switch active model if none is set yet.
				if m.modelName == "" || !m.eng.HasProvider() {
					m.eng.SetModel(prof.ID + "/" + selModels[0])
					if m.mgr != nil {
						_ = m.mgr.SetSessionModel(m.sessionID, prof.ID+"/"+selModels[0])
					}
					m.modelName = prof.ID + "/" + selModels[0]
				}
			}
			pw.statusMsg = fmt.Sprintf("saved %s (%d models)", prof.Name, len(selModels))
			pw.mode = provModeList
			m.reloadProviderWizardList()
			return true, nil
		case "backspace":
			if len(pw.models) == 0 {
				pw.manualModels = trimLastRune(pw.manualModels)
			}
			return true, nil
		default:
			if len(pw.models) == 0 && msg.Text != "" {
				pw.manualModels += msg.Text
			}
			return true, nil
		}

	case provModeEditKey:
		switch key {
		case "esc":
			pw.mode = provModeList
			pw.statusMsg = ""
			return true, nil
		case "enter":
			if m.eng != nil && m.eng.LLM() != nil {
				if err := m.eng.LLM().UpdateProviderKey(pw.editingID, pw.keyInput); err != nil {
					pw.statusMsg = "error: " + err.Error()
				} else {
					pw.statusMsg = "updated API key for " + pw.editingName
					m.reloadProviderWizardList()
				}
			}
			pw.keyInput = ""
			pw.mode = provModeList
			return true, nil
		case "backspace":
			pw.keyInput = trimLastRune(pw.keyInput)
			return true, nil
		default:
			if msg.Text != "" {
				pw.keyInput += msg.Text
			}
			return true, nil
		}

	case provModeEditURL:
		switch key {
		case "esc":
			pw.mode = provModeList
			pw.statusMsg = ""
			return true, nil
		case "enter":
			if strings.TrimSpace(pw.urlInput) == "" {
				pw.statusMsg = "base URL cannot be empty"
				return true, nil
			}
			if m.eng != nil && m.eng.LLM() != nil {
				if err := m.eng.LLM().UpdateProviderBaseURL(pw.editingID, pw.urlInput); err != nil {
					pw.statusMsg = "error: " + err.Error()
				} else {
					pw.statusMsg = "updated endpoint for " + pw.editingName
					m.reloadProviderWizardList()
				}
			}
			pw.mode = provModeList
			return true, nil
		case "backspace":
			pw.urlInput = trimLastRune(pw.urlInput)
			return true, nil
		default:
			if msg.Text != "" {
				pw.urlInput += msg.Text
			}
			return true, nil
		}
	}
	return true, nil
}

func (m Model) renderProviderWizard() string {
	pw := m.providerWiz
	if !pw.open {
		return ""
	}
	var rows []string
	switch pw.mode {
	case provModeList:
		rows = append(rows, headerStyle.Render(fmt.Sprintf("providers (%d)", len(pw.profiles))))
		if len(pw.profiles) == 0 {
			rows = append(rows, statusStyle.Render("  no providers configured yet — press 'a' to add one"))
		} else {
			for i, p := range pw.profiles {
				cursor, style := "  ", menuRowStyle
				if i == pw.sel {
					cursor, style = "❯ ", menuRowSelectedStyle
				}
				badge := statusStyle.Render("○ off")
				if p.Enabled {
					badge = toolDotOKStyle.Render("● on ")
				}
				apiType := p.APIType
				if apiType == "" {
					apiType = "openai"
				}
				mc := len(p.SelectedModels)
				if mc == 0 {
					mc = len(p.AvailableModels)
				}
				rows = append(rows, style.Render(fmt.Sprintf("%s%s  %-16s [%s]  %d models  %s",
					cursor, badge, p.Name, apiType, mc, statusStyle.Render(p.BaseURL))))
			}
		}
		if pw.statusMsg != "" {
			rows = append(rows, toolDotOKStyle.Render("  "+pw.statusMsg))
		}
		rows = append(rows, statusStyle.Render("↑/↓ move · space/e toggle · k key · u url · f fetch · a add · d delete · enter pick · esc close"))

	case provModeType:
		rows = append(rows, headerStyle.Render("add provider (1/5) — choose API compatibility"))
		opts := []string{"1. OpenAI-compatible (/v1/models, /chat/completions)", "2. Anthropic-compatible (/v1/models, /messages)"}
		for i, o := range opts {
			cursor, style := "  ", menuRowStyle
			if i == pw.typeSel {
				cursor, style = "❯ ", menuRowSelectedStyle
			}
			rows = append(rows, style.Render(cursor+o))
		}
		rows = append(rows, statusStyle.Render("↑/↓ or 1/2 select · enter next · esc back"))

	case provModeName:
		rows = append(rows, headerStyle.Render("add provider (2/5) — provider name"))
		rows = append(rows, menuRowStyle.Render("  Type: "+pw.apiType))
		rows = append(rows, menuRowSelectedStyle.Render("  Name: "+pw.nameInput+"▌"))
		if pw.statusMsg != "" {
			rows = append(rows, errorStyle.Render("  "+pw.statusMsg))
		}
		rows = append(rows, statusStyle.Render("type name (e.g. OpenRouter, Z.ai, Ollama) · enter next · esc back"))

	case provModeEndpoint:
		rows = append(rows, headerStyle.Render("add provider (3/5) — endpoint / base URL"))
		rows = append(rows, menuRowStyle.Render("  Provider: "+pw.nameInput+" ("+pw.apiType+")"))
		rows = append(rows, menuRowSelectedStyle.Render("  Base URL: "+pw.urlInput+"▌"))
		if pw.statusMsg != "" {
			rows = append(rows, errorStyle.Render("  "+pw.statusMsg))
		}
		rows = append(rows, statusStyle.Render("edit or paste URL · enter next · esc back"))

	case provModeKey:
		rows = append(rows, headerStyle.Render("add provider (4/5) — API key"))
		rows = append(rows, menuRowStyle.Render("  Endpoint: "+pw.urlInput))
		masked := strings.Repeat("•", len([]rune(pw.keyInput)))
		rows = append(rows, menuRowSelectedStyle.Render("  API Key: "+masked+"▌"))
		rows = append(rows, statusStyle.Render("paste key (leave empty for localhost) · enter to auto-fetch models · esc back"))

	case provModeModels:
		rows = append(rows, headerStyle.Render("add provider (5/5) — select models"))
		if pw.fetching {
			rows = append(rows, statusStyle.Render("  ⏳ fetching models from "+pw.urlInput+"…"))
		} else if len(pw.models) > 0 {
			if pw.fetchErr != "" {
				rows = append(rows, errorStyle.Render("  "+pw.fetchErr))
			}
			maxShow := 10
			start := pw.modelSel - maxShow/2
			if start < 0 {
				start = 0
			}
			end := start + maxShow
			if end > len(pw.models) {
				end = len(pw.models)
				start = end - maxShow
				if start < 0 {
					start = 0
				}
			}
			for i := start; i < end; i++ {
				id := pw.models[i]
				cursor, style := "  ", menuRowStyle
				if i == pw.modelSel {
					cursor, style = "❯ ", menuRowSelectedStyle
				}
				box := "[ ]"
				if pw.selected[id] {
					box = "[✓]"
				}
				rows = append(rows, style.Render(cursor+box+" "+id))
			}
			rows = append(rows, statusStyle.Render(fmt.Sprintf("↑/↓ move · space toggle · ctrl+a all · ctrl+r refresh (%d found) · enter save", len(pw.models))))
		} else {
			if pw.fetchErr != "" {
				rows = append(rows, errorStyle.Render("  fetch note: "+pw.fetchErr))
			}
			rows = append(rows, menuRowSelectedStyle.Render("  Models (comma-separated): "+pw.manualModels+"▌"))
			if pw.statusMsg != "" {
				rows = append(rows, errorStyle.Render("  "+pw.statusMsg))
			}
			rows = append(rows, statusStyle.Render("type model IDs · ctrl+r retry fetch · enter save · esc back"))
		}

	case provModeEditKey:
		rows = append(rows, headerStyle.Render("update API key — "+pw.editingName))
		masked := strings.Repeat("•", len([]rune(pw.keyInput)))
		rows = append(rows, menuRowSelectedStyle.Render("  New API Key: "+masked+"▌"))
		rows = append(rows, statusStyle.Render("paste new key (empty clears key) · enter save · esc cancel"))

	case provModeEditURL:
		rows = append(rows, headerStyle.Render("update endpoint URL — "+pw.editingName))
		rows = append(rows, menuRowSelectedStyle.Render("  Base URL: "+pw.urlInput+"▌"))
		if pw.statusMsg != "" {
			rows = append(rows, errorStyle.Render("  "+pw.statusMsg))
		}
		rows = append(rows, statusStyle.Render("edit URL (e.g. https://gateway/v1) · enter save · esc cancel"))
	}
	return menuStyle.Render(strings.Join(rows, "\n"))
}

func slugifyProviderID(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return fmt.Sprintf("prov-%d", time.Now().Unix())
	}
	return out
}

func trimLastRune(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return ""
	}
	return string(r[:len(r)-1])
}
