package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Haslab-dev/RakitKode/mcp"
)

type mcpWizardMode int

const (
	mcpModeClosed mcpWizardMode = iota
	mcpModeList
	mcpModeInput
	mcpModePreview
)

type mcpWizard struct {
	open bool
	mode mcpWizardMode

	servers []mcp.ServerConfig
	sel     int

	rawInput  string
	parsed    []mcp.ServerConfig
	parseErr  string
	busy      bool
	statusMsg string
}

type mcpSavedMsg struct {
	names      []string
	statusText string
	err        error
}

func (m *Model) openMCPWizard() {
	m.mcpWiz = mcpWizard{
		open: true,
		mode: mcpModeList,
	}
	m.reloadMCPWizardList()
}

func (m *Model) reloadMCPWizardList() {
	if m.eng != nil {
		m.mcpWiz.servers = m.eng.MCPStatus()
	}
	if m.mcpWiz.sel >= len(m.mcpWiz.servers) {
		m.mcpWiz.sel = len(m.mcpWiz.servers) - 1
	}
	if m.mcpWiz.sel < 0 {
		m.mcpWiz.sel = 0
	}
}

func (m *Model) saveAndConnectMCPCmd(servers []mcp.ServerConfig) tea.Cmd {
	eng := m.eng
	return func() tea.Msg {
		if eng == nil || eng.MCP() == nil {
			return mcpSavedMsg{err: fmt.Errorf("MCP manager unavailable")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var names []string
		for _, s := range servers {
			saved, err := eng.MCP().SaveServer(s)
			if err != nil {
				return mcpSavedMsg{err: fmt.Errorf("save %s: %w", s.Name, err)}
			}
			names = append(names, saved.Name)
		}
		eng.MCP().DisconnectAll()
		_ = eng.MCP().ConnectAll(ctx)
		eng.RegisterMCPTools()
		return mcpSavedMsg{names: names}
	}
}

func (m *Model) autoImportMCPCmd() tea.Cmd {
	eng := m.eng
	return func() tea.Msg {
		if eng == nil || eng.MCP() == nil {
			return mcpSavedMsg{err: fmt.Errorf("MCP manager unavailable")}
		}
		rep, err := eng.MCP().ImportFromExternalAgents(mcp.SourceAll, "", eng.Workspace())
		if err != nil {
			return mcpSavedMsg{err: err}
		}
		if len(rep.Imported) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			eng.MCP().DisconnectAll()
			_ = eng.MCP().ConnectAll(ctx)
			eng.RegisterMCPTools()
		}
		var parts []string
		if len(rep.Imported) > 0 {
			parts = append(parts, fmt.Sprintf("imported %d: %s", len(rep.Imported), strings.Join(rep.Imported, ", ")))
		} else {
			parts = append(parts, "no new MCP servers found")
		}
		if len(rep.Skipped) > 0 {
			parts = append(parts, fmt.Sprintf("skipped %d dup", len(rep.Skipped)))
		}
		return mcpSavedMsg{names: rep.Imported, statusText: strings.Join(parts, " · ")}
	}
}

func (m *Model) authMCPServerCmd(name string) tea.Cmd {
	eng := m.eng
	return func() tea.Msg {
		if eng == nil || eng.MCP() == nil {
			return mcpSavedMsg{err: fmt.Errorf("MCP manager unavailable")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		if err := eng.MCP().AuthenticateServer(ctx, name, nil); err != nil {
			return mcpSavedMsg{err: err}
		}
		eng.MCP().DisconnectAll()
		_ = eng.MCP().ConnectAll(ctx)
		eng.RegisterMCPTools()
		return mcpSavedMsg{names: []string{name}, statusText: "authenticated & connected: " + name}
	}
}

func (m *Model) toggleMCPServerCmd(s mcp.ServerConfig) tea.Cmd {
	eng := m.eng
	return func() tea.Msg {
		if eng == nil || eng.MCP() == nil {
			return mcpSavedMsg{err: fmt.Errorf("MCP manager unavailable")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		s.Enabled = !s.Enabled
		if _, err := eng.MCP().SaveServer(s); err != nil {
			return mcpSavedMsg{err: err}
		}
		eng.MCP().DisconnectAll()
		_ = eng.MCP().ConnectAll(ctx)
		eng.RegisterMCPTools()
		return mcpSavedMsg{names: []string{s.Name}}
	}
}

func (m *Model) reconnectMCPServerCmd(name string) tea.Cmd {
	eng := m.eng
	return func() tea.Msg {
		if eng == nil || eng.MCP() == nil {
			return mcpSavedMsg{err: fmt.Errorf("MCP manager unavailable")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		eng.MCP().DisconnectAll()
		if err := eng.MCP().ConnectAll(ctx); err != nil {
			return mcpSavedMsg{err: err}
		}
		eng.RegisterMCPTools()
		return mcpSavedMsg{names: []string{name}}
	}
}

func (m *Model) handleMCPWizardKey(msg tea.KeyPressMsg) (bool, tea.Cmd) {
	if !m.mcpWiz.open {
		return false, nil
	}
	key := msg.String()
	mw := &m.mcpWiz

	if key == "ctrl+c" || key == "ctrl+d" {
		return true, tea.Quit
	}

	switch mw.mode {
	case mcpModeList:
		switch key {
		case "esc", "q":
			mw.open = false
			mw.mode = mcpModeClosed
			return true, nil
		case "up", "k", "ctrl+p":
			if mw.sel > 0 {
				mw.sel--
			}
			return true, nil
		case "down", "j", "ctrl+n":
			if mw.sel < len(mw.servers)-1 {
				mw.sel++
			}
			return true, nil
		case "a":
			mw.mode = mcpModeInput
			mw.rawInput = ""
			mw.parsed = nil
			mw.parseErr = ""
			mw.statusMsg = ""
			return true, nil
		case "i":
			if !mw.busy {
				mw.busy = true
				mw.statusMsg = "auto-importing from Claude Code / OpenCode / Codex…"
				return true, m.autoImportMCPCmd()
			}
			return true, nil
		case "o":
			if mw.sel < len(mw.servers) && !mw.busy {
				s := mw.servers[mw.sel]
				if s.URL == "" {
					mw.statusMsg = s.Name + " is stdio (no OAuth needed)"
					return true, nil
				}
				mw.busy = true
				mw.statusMsg = "opening browser for " + s.Name + " OAuth login…"
				return true, m.authMCPServerCmd(s.Name)
			}
			return true, nil
		case " ", "e":
			if mw.sel < len(mw.servers) && !mw.busy {
				s := mw.servers[mw.sel]
				mw.busy = true
				mw.statusMsg = "toggling " + s.Name + "…"
				return true, m.toggleMCPServerCmd(s)
			}
			return true, nil
		case "r":
			if mw.sel < len(mw.servers) && !mw.busy {
				s := mw.servers[mw.sel]
				mw.busy = true
				mw.statusMsg = "reconnecting " + s.Name + "…"
				return true, m.reconnectMCPServerCmd(s.Name)
			}
			return true, nil
		case "d":
			if mw.sel < len(mw.servers) && m.eng != nil && m.eng.MCP() != nil {
				s := mw.servers[mw.sel]
				_ = m.eng.MCP().DeleteServer(s.Name)
				m.eng.RegisterMCPTools()
				m.refreshEnvCache()
				mw.statusMsg = "deleted " + s.Name
				m.reloadMCPWizardList()
			}
			return true, nil
		}
		return true, nil

	case mcpModeInput:
		switch key {
		case "esc":
			mw.mode = mcpModeList
			return true, nil
		case "ctrl+s":
			return m.tryParseMCPInput()
		case "enter":
			trimmed := strings.TrimSpace(mw.rawInput)
			// If user is typing multiline JSON that isn't complete yet, insert newline.
			if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && !isCompleteJSON(trimmed) {
				mw.rawInput += "\n"
				return true, nil
			}
			return m.tryParseMCPInput()
		case "backspace":
			mw.rawInput = trimLastRune(mw.rawInput)
			mw.parseErr = ""
			return true, nil
		default:
			if msg.Text != "" {
				mw.rawInput += msg.Text
				mw.parseErr = ""
			}
			return true, nil
		}

	case mcpModePreview:
		switch key {
		case "esc":
			mw.mode = mcpModeInput
			return true, nil
		case "enter":
			if mw.busy || len(mw.parsed) == 0 {
				return true, nil
			}
			mw.busy = true
			mw.statusMsg = "saving & connecting MCP…"
			return true, m.saveAndConnectMCPCmd(mw.parsed)
		}
		return true, nil
	}
	return true, nil
}

func (m *Model) tryParseMCPInput() (bool, tea.Cmd) {
	mw := &m.mcpWiz
	parsed, err := mcp.ParseMCPInput(mw.rawInput)
	if err != nil {
		mw.parseErr = err.Error()
		return true, nil
	}
	mw.parsed = parsed
	mw.parseErr = ""
	mw.mode = mcpModePreview
	return true, nil
}

func (m Model) renderMCPWizard() string {
	mw := m.mcpWiz
	if !mw.open {
		return ""
	}
	var rows []string
	switch mw.mode {
	case mcpModeList:
		rows = append(rows, headerStyle.Render(fmt.Sprintf("MCP servers (%d)", len(mw.servers))))
		if len(mw.servers) == 0 {
			rows = append(rows, statusStyle.Render("  no MCP servers configured — press 'a' to add/import"))
		} else {
			for i, s := range mw.servers {
				cursor, style := "  ", menuRowStyle
				if i == mw.sel {
					cursor, style = "❯ ", menuRowSelectedStyle
				}
				var badge string
				switch s.Status {
				case "connected":
					badge = toolDotOKStyle.Render(fmt.Sprintf("● up (%d)", s.ToolCount))
				case "disabled":
					badge = statusStyle.Render("○ off   ")
				default:
					badge = errorStyle.Render("✕ err   ")
				}
				tr := s.Type
				if tr == "" {
					if s.URL != "" {
						tr = "http"
					} else {
						tr = "stdio"
					}
				}
				target := s.URL
				if target == "" {
					target = strings.TrimSpace(s.Command + " " + strings.Join(s.Args, " "))
				}
				if len(target) > 48 {
					target = target[:45] + "…"
				}
				rows = append(rows, style.Render(fmt.Sprintf("%s%s  %-18s [%s]  %s",
					cursor, badge, s.Name, tr, statusStyle.Render(target))))
			}
		}
		if mw.statusMsg != "" {
			rows = append(rows, toolDotOKStyle.Render("  "+mw.statusMsg))
		}
		rows = append(rows, statusStyle.Render("↑/↓ move · space/e toggle · o oauth login · r reconnect · i auto-import · a add · d delete · esc close"))

	case mcpModeInput:
		rows = append(rows, headerStyle.Render("add / import MCP — paste CLI (claude/opencode/codex) or JSON"))
		rows = append(rows, statusStyle.Render("  examples: claude mcp add srv -e KEY=val -- npx -y pkg"))
		rows = append(rows, statusStyle.Render("            codex mcp add srv --url https://... --bearer-token-env-var TOKEN"))
		rows = append(rows, statusStyle.Render("            {\"mcpServers\": {\"srv\": {\"command\": \"npx\", \"args\": [...]}}}"))
		preview := mw.rawInput
		if len(preview) > 220 {
			preview = "…" + preview[len(preview)-217:]
		}
		rows = append(rows, menuRowSelectedStyle.Render("  > "+preview+"▌"))
		if mw.parseErr != "" {
			rows = append(rows, errorStyle.Render("  "+mw.parseErr))
		}
		rows = append(rows, statusStyle.Render("paste & press enter (or ctrl+s for multiline JSON) · esc back"))

	case mcpModePreview:
		rows = append(rows, headerStyle.Render(fmt.Sprintf("confirm MCP import (%d server)", len(mw.parsed))))
		for _, s := range mw.parsed {
			rows = append(rows, menuRowSelectedStyle.Render(fmt.Sprintf("  Name: %s  [%s]", s.Name, s.Type)))
			if s.URL != "" {
				rows = append(rows, menuRowStyle.Render("  URL : "+s.URL))
			} else {
				rows = append(rows, menuRowStyle.Render("  Cmd : "+s.Command+" "+strings.Join(s.Args, " ")))
			}
			if len(s.Env) > 0 {
				var keys []string
				for k := range s.Env {
					keys = append(keys, k+"=•••")
				}
				rows = append(rows, menuRowStyle.Render("  Env : "+strings.Join(keys, ", ")))
			}
			if len(s.Headers) > 0 {
				var hs []string
				for k, v := range s.Headers {
					if strings.EqualFold(k, "authorization") {
						hs = append(hs, k+": •••")
					} else {
						hs = append(hs, k+": "+v)
					}
				}
				rows = append(rows, menuRowStyle.Render("  Hdr : "+strings.Join(hs, ", ")))
			}
		}
		if mw.busy {
			rows = append(rows, statusStyle.Render("  ⏳ "+mw.statusMsg))
		}
		rows = append(rows, statusStyle.Render("enter save & connect · esc edit"))
	}
	return menuStyle.Render(strings.Join(rows, "\n"))
}

func isCompleteJSON(s string) bool {
	depth := 0
	inStr := false
	esc := false
	for _, r := range s {
		if esc {
			esc = false
			continue
		}
		if r == '\\' && inStr {
			esc = true
			continue
		}
		if r == '"' {
			inStr = !inStr
			continue
		}
		if inStr {
			continue
		}
		switch r {
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		}
	}
	return depth == 0 && len(s) > 1
}
