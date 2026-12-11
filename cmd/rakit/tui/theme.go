package tui

import "charm.land/lipgloss/v2"

// Cohesive dark-charcoal palette inspired by OpenCode's minimalist TUI.
var (
	colorSurface   = lipgloss.Color("#1E2028")
	colorBorder    = lipgloss.Color("#2A2C38")
	colorFocus     = lipgloss.Color("#8AADF4") // Soft Sky
	colorAccent    = lipgloss.Color("#F38BA8") // Coral Pink (OpenCode Build/User accent)
	colorTool      = lipgloss.Color("#8BD5CA") // Soft Teal
	colorText      = lipgloss.Color("#CAD3F5") // Soft White-Slate
	colorMuted     = lipgloss.Color("#6E738D") // Muted Slate
	colorSuccess   = lipgloss.Color("#A6DA95") // Soft Sage
	colorWarn      = lipgloss.Color("#EED49F") // Soft Amber
	colorDanger    = lipgloss.Color("#ED8796") // Soft Red
	colorKeyBg     = lipgloss.Color("#24273A")
	colorHeaderBar = lipgloss.Color("#16171E")

	sidebarBoxStyle = lipgloss.NewStyle().
			Border(lipgloss.NormalBorder(), false, false, false, true).
			BorderForeground(colorBorder).
			Background(colorHeaderBar).
			Padding(0, 1)

	sidebarTitleStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorText)

	sidebarSectionStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorMuted)

	sidebarLabelStyle = lipgloss.NewStyle().
				Foreground(colorMuted)

	sidebarValueStyle = lipgloss.NewStyle().
				Foreground(colorText)

	sidebarRuleStyle = lipgloss.NewStyle().
				Foreground(colorBorder)

	sidebarKeyStyle = lipgloss.NewStyle().
			Foreground(colorText).
			Background(colorKeyBg).
			Padding(0, 1)
)
