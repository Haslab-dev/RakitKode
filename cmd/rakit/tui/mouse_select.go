package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

func (m *Model) viewportOriginY() int {
	return lipgloss.Height(m.renderHeader())
}

func (m *Model) handleMouseClick(msg tea.MouseClickMsg) {
	if msg.Button != tea.MouseLeft {
		return
	}
	top := m.viewportOriginY()
	vh := m.viewport.Height()
	vw := m.viewport.Width()
	if msg.Y < top || msg.Y >= top+vh || msg.X < 0 || msg.X >= vw {
		m.selActive = false
		m.selHas = false
		return
	}
	row := m.viewport.YOffset() + (msg.Y - top)
	m.selActive = true
	m.selHas = false
	m.selStartX, m.selStartY = msg.X, row
	m.selEndX, m.selEndY = msg.X, row
}

func (m *Model) handleMouseMotion(msg tea.MouseMotionMsg) {
	if !m.selActive {
		return
	}
	top := m.viewportOriginY()
	vh := m.viewport.Height()
	vw := m.viewport.Width()

	// Auto-scroll when dragging above or below the viewport.
	if msg.Y < top {
		m.viewport.ScrollUp(1)
		m.stuckBottom = false
	} else if msg.Y >= top+vh {
		m.viewport.ScrollDown(1)
		if m.viewport.AtBottom() {
			m.stuckBottom = true
		}
	}

	relY := msg.Y - top
	if relY < 0 {
		relY = 0
	}
	if vh > 0 && relY >= vh {
		relY = vh - 1
	}
	col := msg.X
	if col < 0 {
		col = 0
	}
	if vw > 0 && col >= vw {
		col = vw - 1
	}
	m.selEndX = col
	m.selEndY = m.viewport.YOffset() + relY
	m.selHas = m.selStartX != m.selEndX || m.selStartY != m.selEndY
}

func (m *Model) handleMouseRelease(msg tea.MouseReleaseMsg) {
	if !m.selActive {
		return
	}
	m.selActive = false
	if !m.selHas {
		return
	}
	text := m.extractSelectedText()
	if strings.TrimSpace(text) != "" {
		if err := copyToClipboard(text); err != nil {
			m.status = "copy: " + err.Error()
		} else {
			m.status = "✓ copied selection"
		}
	}
	m.selHas = false
}

func (m Model) normalizedSelection() (sy, sx, ey, ex int) {
	sy, sx = m.selStartY, m.selStartX
	ey, ex = m.selEndY, m.selEndX
	if sy > ey || (sy == ey && sx > ex) {
		sy, ey = ey, sy
		sx, ex = ex, sx
	}
	return sy, sx, ey, ex
}

func (m Model) extractSelectedText() string {
	if !m.selHas || len(m.viewportLines) == 0 {
		return ""
	}
	sy, sx, ey, ex := m.normalizedSelection()
	if sy < 0 {
		sy = 0
	}
	if ey >= len(m.viewportLines) {
		ey = len(m.viewportLines) - 1
	}
	if sy > ey {
		return ""
	}
	var out []string
	for y := sy; y <= ey; y++ {
		plain := []rune(stripAnsi(m.viewportLines[y]))
		from, to := 0, len(plain)
		if y == sy {
			from = sx
		}
		if y == ey {
			to = ex + 1
		}
		if from < 0 {
			from = 0
		}
		if from > len(plain) {
			from = len(plain)
		}
		if to < from {
			to = from
		}
		if to > len(plain) {
			to = len(plain)
		}
		out = append(out, strings.TrimRight(string(plain[from:to]), " "))
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func (m Model) highlightSelection(view string) string {
	if !m.selHas {
		return view
	}
	sy, sx, ey, ex := m.normalizedSelection()
	yOff := m.viewport.YOffset()
	lines := strings.Split(view, "\n")
	for i, ln := range lines {
		absY := yOff + i
		if absY < sy || absY > ey {
			continue
		}
		plain := []rune(stripAnsi(ln))
		from, to := 0, len(plain)
		if absY == sy {
			from = sx
		}
		if absY == ey {
			to = ex + 1
		}
		if from < 0 {
			from = 0
		}
		if from > len(plain) {
			from = len(plain)
		}
		if to < from {
			to = from
		}
		if to > len(plain) {
			to = len(plain)
		}
		if from == to {
			continue
		}
		lines[i] = string(plain[:from]) + "\x1b[7m" + string(plain[from:to]) + "\x1b[27m" + string(plain[to:])
	}
	return strings.Join(lines, "\n")
}
