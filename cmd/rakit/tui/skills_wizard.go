package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Haslab-dev/RakitKode/skills"
)

type skillsWizardMode int

const (
	skillModeClosed skillsWizardMode = iota
	skillModeList
	skillModeDetail
	skillModeInstall
)

type skillsWizard struct {
	open bool
	mode skillsWizardMode

	all          []skills.Skill
	view         []skills.Skill
	filter       string
	sel          int
	detailScroll int
	sourceIn     string
	scope        string // "workspace" or "global"
	busy         bool
	statusMsg    string
	errMsg       string
}

type skillInstalledMsg struct {
	skill *skills.Skill
	err   error
}

func (m *Model) openSkillsWizard() {
	scope := "workspace"
	if m.eng == nil || m.eng.Workspace() == "" {
		scope = "global"
	}
	m.skillsWiz = skillsWizard{
		open:  true,
		mode:  skillModeList,
		scope: scope,
	}
	m.reloadSkillsWizardList()
}

func (m *Model) reloadSkillsWizardList() {
	if m.eng != nil {
		m.skillsWiz.all = m.eng.Skills()
	}
	m.filterSkillsWizard()
}

func (m *Model) filterSkillsWizard() {
	q := strings.ToLower(strings.TrimSpace(m.skillsWiz.filter))
	m.skillsWiz.view = m.skillsWiz.view[:0]
	for _, s := range m.skillsWiz.all {
		if q == "" || strings.Contains(strings.ToLower(s.Name), q) || strings.Contains(strings.ToLower(s.Description), q) {
			m.skillsWiz.view = append(m.skillsWiz.view, s)
		}
	}
	if m.skillsWiz.sel >= len(m.skillsWiz.view) {
		m.skillsWiz.sel = len(m.skillsWiz.view) - 1
	}
	if m.skillsWiz.sel < 0 {
		m.skillsWiz.sel = 0
	}
}

func (m *Model) installSkillCmd(source, scope string) tea.Cmd {
	eng := m.eng
	return func() tea.Msg {
		if eng == nil || eng.SkillManager() == nil {
			return skillInstalledMsg{err: fmt.Errorf("skill manager unavailable")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		sk, err := eng.SkillManager().InstallFromSource(ctx, source, scope, eng.Workspace())
		return skillInstalledMsg{skill: sk, err: err}
	}
}

func (m *Model) handleSkillsWizardKey(msg tea.KeyPressMsg) (bool, tea.Cmd) {
	if !m.skillsWiz.open {
		return false, nil
	}
	key := msg.String()
	sw := &m.skillsWiz

	if key == "ctrl+c" || key == "ctrl+d" {
		return true, tea.Quit
	}

	switch sw.mode {
	case skillModeList:
		switch key {
		case "esc":
			if sw.filter != "" {
				sw.filter = ""
				m.filterSkillsWizard()
				return true, nil
			}
			sw.open = false
			sw.mode = skillModeClosed
			return true, nil
		case "up", "ctrl+p":
			if sw.sel > 0 {
				sw.sel--
			}
			return true, nil
		case "down", "ctrl+n":
			if sw.sel < len(sw.view)-1 {
				sw.sel++
			}
			return true, nil
		case "enter":
			if sw.sel < len(sw.view) {
				m.useSelectedSkill(sw.view[sw.sel])
			}
			return true, nil
		case "tab", "right":
			if sw.sel < len(sw.view) {
				sw.detailScroll = 0
				sw.mode = skillModeDetail
			}
			return true, nil
		case "p":
			if sw.filter == "" && sw.sel < len(sw.view) {
				sw.detailScroll = 0
				sw.mode = skillModeDetail
				return true, nil
			}
			sw.filter += msg.Text
			m.filterSkillsWizard()
			return true, nil
		case "ctrl+i", "a":
			if sw.filter == "" || key == "ctrl+i" {
				sw.mode = skillModeInstall
				sw.sourceIn = ""
				sw.errMsg = ""
				sw.statusMsg = ""
				return true, nil
			}
			sw.filter += msg.Text
			m.filterSkillsWizard()
			return true, nil
		case "i":
			if sw.filter == "" {
				lines := m.importExternalSkills("all")
				m.reloadSkillsWizardList()
				if len(lines) > 1 {
					sw.statusMsg = strings.TrimSpace(stripAnsi(lines[1]))
				}
				return true, nil
			}
			sw.filter += msg.Text
			m.filterSkillsWizard()
			return true, nil
		case "backspace":
			sw.filter = trimLastRune(sw.filter)
			m.filterSkillsWizard()
			return true, nil
		default:
			if msg.Text != "" {
				sw.filter += msg.Text
				m.filterSkillsWizard()
			}
			return true, nil
		}

	case skillModeDetail:
		switch key {
		case "up", "ctrl+p":
			if sw.detailScroll > 0 {
				sw.detailScroll--
			}
			return true, nil
		case "down", "ctrl+n":
			sw.detailScroll++
			return true, nil
		case "pgup":
			sw.detailScroll -= 6
			if sw.detailScroll < 0 {
				sw.detailScroll = 0
			}
			return true, nil
		case "pgdown":
			sw.detailScroll += 6
			return true, nil
		case "enter":
			if sw.sel < len(sw.view) {
				m.useSelectedSkill(sw.view[sw.sel])
			}
			return true, nil
		case "u":
			if sw.sel < len(sw.view) {
				m.useSelectedSkill(sw.view[sw.sel])
			}
			return true, nil
		case "esc", "q", "left":
			sw.detailScroll = 0
			sw.mode = skillModeList
			return true, nil
		}
		return true, nil

	case skillModeInstall:
		switch key {
		case "esc":
			sw.mode = skillModeList
			return true, nil
		case "tab":
			if sw.scope == "workspace" {
				sw.scope = "global"
			} else {
				sw.scope = "workspace"
			}
			return true, nil
		case "enter":
			if sw.busy {
				return true, nil
			}
			if strings.TrimSpace(sw.sourceIn) == "" {
				sw.errMsg = "enter a GitHub URL, raw SKILL.md URL, or local path"
				return true, nil
			}
			sw.busy = true
			sw.errMsg = ""
			sw.statusMsg = "installing skill…"
			return true, m.installSkillCmd(sw.sourceIn, sw.scope)
		case "backspace":
			sw.sourceIn = trimLastRune(sw.sourceIn)
			sw.errMsg = ""
			return true, nil
		default:
			if msg.Text != "" {
				sw.sourceIn += msg.Text
				sw.errMsg = ""
			}
			return true, nil
		}
	}
	return true, nil
}

func (m *Model) useSelectedSkill(s skills.Skill) {
	m.skillsWiz.open = false
	m.skillsWiz.mode = skillModeClosed
	m.menuOpen = false
	token := "/skill:" + s.Name
	if strings.ContainsAny(s.Name, " \t") {
		token = fmt.Sprintf("/skill:%q", s.Name)
	}
	m.textarea.SetValue(token + " ")
	m.textarea.Focus()
	m.status = "skill ready: " + s.Name + " — type your prompt"
}

func (m Model) renderSkillsWizard() string {
	sw := m.skillsWiz
	if !sw.open {
		return ""
	}
	boxW := m.mainWidth() - 6
	if boxW < 48 {
		boxW = 48
	}
	if boxW > 112 {
		boxW = 112
	}

	var rows []string
	switch sw.mode {
	case skillModeList:
		title := fmt.Sprintf("skills (%d/%d)", len(sw.view), len(sw.all))
		if len(sw.view) > 0 {
			title = fmt.Sprintf("skills (%d/%d · %d/%d)", sw.sel+1, len(sw.view), len(sw.view), len(sw.all))
		}
		if sw.filter != "" {
			title += "  ·  filter: " + sw.filter
		}
		rows = append(rows, headerStyle.Render(title))
		if len(sw.view) == 0 {
			rows = append(rows, statusStyle.Render("  no matching skills — press 'a' to install or 'i' to import"))
		} else {
			maxShow := 10
			start := sw.sel - maxShow/2
			if start < 0 {
				start = 0
			}
			end := start + maxShow
			if end > len(sw.view) {
				end = len(sw.view)
				start = end - maxShow
				if start < 0 {
					start = 0
				}
			}
			if start > 0 {
				rows = append(rows, statusStyle.Render(fmt.Sprintf("  ↑ %d more", start)))
			}
			nameCol := 24
			scopeCol := 8 // e.g. "[global]"
			descW := boxW - nameCol - scopeCol - 6
			if descW < 16 {
				descW = 16
			}
			for i := start; i < end; i++ {
				s := sw.view[i]
				cursor, style := "  ", menuRowStyle
				if i == sw.sel {
					cursor, style = "❯ ", menuRowSelectedStyle
				}
				name := truncate(s.Name, nameCol)
				scopeTag := "global"
				if s.Scope == "workspace" {
					scopeTag = "local"
				}
				desc := truncate(oneLine(s.Description), descW)
				row := fmt.Sprintf("%s%-*s  %-6s  %s", cursor, nameCol, name, "["+scopeTag+"]", statusStyle.Render(desc))
				rows = append(rows, style.Render(row))
			}
			if end < len(sw.view) {
				rows = append(rows, statusStyle.Render(fmt.Sprintf("  ↓ %d more", len(sw.view)-end)))
			}
		}
		if sw.statusMsg != "" {
			rows = append(rows, toolDotOKStyle.Render("  "+truncate(sw.statusMsg, boxW-4)))
		}
		rows = append(rows, statusStyle.Render("↑/↓ select · enter use skill · p/tab preview · type filter · i import · a install · esc close"))

	case skillModeDetail:
		if sw.sel < len(sw.view) {
			s := sw.view[sw.sel]
			rows = append(rows, headerStyle.Render(fmt.Sprintf("skill: %s [%s]", s.Name, s.Scope)))
			if desc := oneLine(s.Description); desc != "" {
				for _, dl := range strings.Split(wrapPlainText(desc, boxW-4), "\n") {
					rows = append(rows, menuRowStyle.Render("  "+dl))
				}
			}
			if s.Path != "" {
				rows = append(rows, statusStyle.Render("  path: "+truncate(s.Path, boxW-10)))
			}
			if len(s.Scripts) > 0 {
				rows = append(rows, statusStyle.Render(fmt.Sprintf("  scripts: %d", len(s.Scripts))))
			}
			rendered := renderMarkdown(strings.TrimSpace(s.Body), boxW-6)
			bodyLines := strings.Split(strings.TrimRight(rendered, "\n"), "\n")
			maxBody := 12
			scroll := sw.detailScroll
			if maxScroll := len(bodyLines) - maxBody; maxScroll <= 0 {
				scroll = 0
			} else if scroll > maxScroll {
				scroll = maxScroll
			}
			if scroll < 0 {
				scroll = 0
			}
			end := scroll + maxBody
			if end > len(bodyLines) {
				end = len(bodyLines)
			}
			if scroll > 0 {
				rows = append(rows, statusStyle.Render(fmt.Sprintf("  ↑ %d lines above", scroll)))
			}
			for _, bl := range bodyLines[scroll:end] {
				rows = append(rows, "  "+bl)
			}
			if end < len(bodyLines) {
				rows = append(rows, statusStyle.Render(fmt.Sprintf("  ↓ %d more lines", len(bodyLines)-end)))
			}
		}
		rows = append(rows, statusStyle.Render("↑/↓ scroll · enter use skill · esc back"))

	case skillModeInstall:
		rows = append(rows, headerStyle.Render("install skill (URL / GitHub / local path)"))
		rows = append(rows, menuRowStyle.Render("  Scope (tab to switch): "+sw.scope))
		rows = append(rows, menuRowSelectedStyle.Render("  Source: "+truncate(sw.sourceIn, boxW-12)+"▌"))
		if sw.busy {
			rows = append(rows, statusStyle.Render("  ⏳ "+sw.statusMsg))
		}
		if sw.errMsg != "" {
			rows = append(rows, errorStyle.Render("  "+truncate(sw.errMsg, boxW-4)))
		}
		rows = append(rows, statusStyle.Render("paste GitHub tree/blob URL, raw SKILL.md URL, or local path · enter install · esc back"))
	}
	return menuStyle.MaxWidth(m.mainWidth() - 2).Render(strings.Join(rows, "\n"))
}
