package tui

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
)

// Calm, low-saturation dark palette inspired by OpenCode: deep obsidian
// canvas, subtle surface elevation, soft off-white typography, and muted accents.
var (
	colorHeaderBg  = lipgloss.Color("#0e1017") // Top title strip
	colorCanvas    = lipgloss.Color("#13161f") // Main chat canvas (left)
	colorSurface   = lipgloss.Color("#1b1f2c") // User prompt & input surface
	colorBorder    = lipgloss.Color("#2a2f42") // Subtle divider
	colorUserRail  = lipgloss.Color("#9bb8f5") // Soft periwinkle rail on user cards / input
	colorFocus     = lipgloss.Color("#b4bef7") // Soft lavender (cursor)
	colorAccent    = lipgloss.Color("#d8b48a") // Muted warm sand (mode, headings)
	colorTool      = lipgloss.Color("#7db8ae") // Calm sage-teal
	colorText      = lipgloss.Color("#e2e8f0") // Soft off-white (low glare)
	colorMuted     = lipgloss.Color("#6b728e") // Muted slate
	colorSuccess   = lipgloss.Color("#8fc48e") // Soft sage green
	colorWarn      = lipgloss.Color("#d9c28c") // Soft amber
	colorDanger    = lipgloss.Color("#d97c84") // Soft coral red
	colorKeyBg     = lipgloss.Color("#232838")
	colorHeaderBar = lipgloss.Color("#10131b") // Sidebar background (right)

	sidebarBoxStyle = lipgloss.NewStyle().
			Background(colorHeaderBar).
			Padding(1, 2)

	sidebarTitleStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorUserRail)

	sidebarSectionStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorAccent)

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

// fillBackground paints bg behind every cell of a pre-rendered block: inner
// styled spans end with an SGR reset which would otherwise punch holes in the
// panel colour. Each line is also padded to width.
func fillBackground(s string, bg color.Color, width int) string {
	r, g, b, _ := bg.RGBA()
	set := "\x1b[48;2;" + itoa(int(r>>8)) + ";" + itoa(int(g>>8)) + ";" + itoa(int(b>>8)) + "m"
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		ln = strings.ReplaceAll(ln, "\x1b[0m", "\x1b[0m"+set)
		ln = strings.ReplaceAll(ln, "\x1b[m", "\x1b[m"+set)
		ln = strings.ReplaceAll(ln, "\x1b[49m", set)
		if pad := width - lipgloss.Width(ln); pad > 0 {
			ln += strings.Repeat(" ", pad)
		}
		lines[i] = set + ln + "\x1b[0m"
	}
	return strings.Join(lines, "\n")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [4]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
