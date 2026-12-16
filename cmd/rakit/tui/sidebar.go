package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/Haslab-dev/RakitKode/llm"
)

const (
	sidebarWidth         = 32
	sidebarMinTotalWidth = 112
)

func (m Model) sidebarVisible() bool {
	return !m.sidebarHidden && m.width >= sidebarMinTotalWidth && m.height >= 16
}

func (m Model) mainWidth() int {
	if m.sidebarVisible() {
		w := m.width - sidebarWidth - 1
		if w >= 40 {
			return w
		}
	}
	return m.width
}

func fitSidebarText(s string, maxChars int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	if maxChars <= 1 {
		return "…"
	}
	return string(runes[:maxChars-1]) + "…"
}

// renderSidebar renders the right-hand session/context panel on wide terminals.
func (m Model) renderSidebar() string {
	innerW := sidebarWidth + 1 - 4 // padding
	if innerW < 18 {
		innerW = 18
	}
	rule := sidebarRuleStyle.Render(strings.Repeat("─", innerW))

	mode := "build"
	if m.eng != nil {
		mode = m.eng.PermissionModeFor(m.sessionID)
	}

	var lines []string
	lines = append(lines, sidebarTitleStyle.Render(fitSidebarText(m.workspaceLabel(), innerW)))
	lines = append(lines, sidebarSectionStyle.Render("SESSION"))
	lines = append(lines, fmt.Sprintf("%s %s",
		sidebarLabelStyle.Render("mode"),
		sidebarValueStyle.Render(strings.ToUpper(mode)),
	))
	if env := strings.TrimPrefix(m.envLabel(), "  ·  "); env != "" {
		lines = append(lines, sidebarLabelStyle.Render(fitSidebarText(env, innerW)))
	}

	lines = append(lines, "")
	lines = append(lines, sidebarSectionStyle.Render("MODEL & CONTEXT"))
	lines = append(lines, sidebarValueStyle.Render(fitSidebarText(m.modelLabel(), innerW)))
	lines = append(lines, fmt.Sprintf("%s %s  %s %s",
		sidebarLabelStyle.Render("↑"),
		sidebarValueStyle.Render(formatTokens(int64(m.tokensIn))),
		sidebarLabelStyle.Render("↓"),
		sidebarValueStyle.Render(formatTokens(int64(m.tokensOut))),
	))

	if m.contextTokens > 0 {
		window := llm.ContextWindowFor(m.modelName)
		if window > 0 {
			pct := float64(m.contextTokens) / float64(window) * 100
			lines = append(lines, sidebarValueStyle.Render(fmt.Sprintf("%s tokens", formatTokens(int64(m.contextTokens)))))
			lines = append(lines, sidebarLabelStyle.Render(fmt.Sprintf("%.0f%% used", pct)))
		} else {
			lines = append(lines, sidebarLabelStyle.Render(fmt.Sprintf("%s tokens", formatTokens(int64(m.contextTokens)))))
		}
	}
	if m.cacheHit > 0 {
		lines = append(lines, fmt.Sprintf("%s %.0f%%",
			sidebarLabelStyle.Render("cache"),
			m.cacheHit*100,
		))
	}
	if m.estimatedCost > 0 {
		lines = append(lines, fmt.Sprintf("%s %s",
			sidebarLabelStyle.Render("cost "),
			lipgloss.NewStyle().Foreground(colorSuccess).Render(llm.FormatCost(m.estimatedCost)),
		))
	}

	if m.mgr != nil {
		if sess, ok := m.mgr.GetSession(m.sessionID); ok && sess != nil && len(sess.Tasks) > 0 {
			lines = append(lines, rule)
			lines = append(lines, sidebarSectionStyle.Render("TASKS"))
			shown := 0
			for _, t := range sess.Tasks {
				if shown >= 5 {
					lines = append(lines, sidebarLabelStyle.Render(fmt.Sprintf("+%d more", len(sess.Tasks)-shown)))
					break
				}
				mark := "○"
				style := sidebarLabelStyle
				if t.Completed || t.Status == "completed" {
					mark = "✓"
					style = lipgloss.NewStyle().Foreground(colorSuccess)
				} else if t.Status == "in_progress" {
					mark = "▸"
					style = lipgloss.NewStyle().Foreground(colorFocus)
				}
				lines = append(lines, style.Render(fmt.Sprintf("%s %s", mark, fitSidebarText(t.Title, innerW-2))))
				shown++
			}
		}
	}

	_ = rule
	lines = append(lines, "")
	lines = append(lines, sidebarSectionStyle.Render("SHORTCUTS"))
	lines = append(lines, fmt.Sprintf("%s %s", sidebarValueStyle.Render("tab "), sidebarLabelStyle.Render("reasoning")))
	lines = append(lines, fmt.Sprintf("%s %s", sidebarValueStyle.Render("^o  "), sidebarLabelStyle.Render("tool output")))
	lines = append(lines, fmt.Sprintf("%s %s", sidebarValueStyle.Render("^y  "), sidebarLabelStyle.Render("copy reply")))
	lines = append(lines, fmt.Sprintf("%s %s", sidebarValueStyle.Render("f2  "), sidebarLabelStyle.Render("hide panel")))
	lines = append(lines, fmt.Sprintf("%s %s", sidebarValueStyle.Render("f3  "), sidebarLabelStyle.Render("wheel/select")))
	lines = append(lines, fmt.Sprintf("%s %s", sidebarValueStyle.Render("/   "), sidebarLabelStyle.Render("commands")))

	if petLines := m.renderPetCard(innerW); len(petLines) > 0 && m.height >= 26 {
		lines = append(lines, "")
		lines = append(lines, sidebarSectionStyle.Render("COMPANION"))
		lines = append(lines, petLines...)
	}

	targetH := m.height - lipgloss.Height(m.renderHeader())
	if targetH < 10 {
		targetH = 10
	}
	return sidebarBoxStyle.Width(sidebarWidth + 1).Height(targetH).Render(strings.Join(lines, "\n"))
}
