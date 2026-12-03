package tui

import "charm.land/lipgloss/v2"

// Cohesive dark-slate palette inspired by modern terminal coding harnesses.
var (
	colorSurface   = lipgloss.Color("#1E1E28")
	colorBorder    = lipgloss.Color("#2D2D3D")
	colorFocus     = lipgloss.Color("#38BDF8") // Sky 400
	colorAccent    = lipgloss.Color("#A78BFA") // Violet 400
	colorTool      = lipgloss.Color("#5EEAD4") // Teal 300
	colorText      = lipgloss.Color("#E5E7EB") // Gray 200
	colorMuted     = lipgloss.Color("#6B7280") // Gray 500
	colorSuccess   = lipgloss.Color("#4ADE80") // Green 400
	colorWarn      = lipgloss.Color("#FBBF24") // Amber 400
	colorDanger    = lipgloss.Color("#F87171") // Red 400
	colorKeyBg     = lipgloss.Color("#27273A")
	colorHeaderBar = lipgloss.Color("#181822")

	sidebarBoxStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorBorder).
			Background(colorHeaderBar).
			Padding(0, 1)

	sidebarTitleStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorAccent)

	sidebarSectionStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorFocus)

	sidebarLabelStyle = lipgloss.NewStyle().
				Foreground(colorMuted)

	sidebarValueStyle = lipgloss.NewStyle().
				Foreground(colorText)

	sidebarRuleStyle = lipgloss.NewStyle().
				Foreground(colorBorder)

	sidebarKeyStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorText).
			Background(colorKeyBg).
			Padding(0, 1)
)
