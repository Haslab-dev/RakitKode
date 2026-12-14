package tui

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/Haslab-dev/RakitKode/llm"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/glamour/styles"
)

var (
	titleStyle = lipgloss.NewStyle().
			Background(lipgloss.Color("62")).
			Foreground(lipgloss.Color("230")).
			Padding(0, 1)

	headerStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("81"))

	spinnerStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("212"))

	brandStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("212"))

	statusStyle = lipgloss.NewStyle().
			Foreground(colorMuted)

	userStyle = lipgloss.NewStyle().
			Foreground(colorAccent).
			Bold(true)

	userCardStyle = lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(colorUserRail).
			Background(colorSurface).
			Foreground(colorText).
			Padding(1, 2)

	reasoningStyle = lipgloss.NewStyle().
			Foreground(colorMuted).
			Italic(true)

	toolStyle = lipgloss.NewStyle().
			Foreground(colorAccent)

	toolErrStyle = lipgloss.NewStyle().
			Foreground(colorDanger)

	mcpStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#a89bd8"))

	errorStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#e78284")).
			Bold(true)

	borderStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("238"))

	permBoxStyle = lipgloss.NewStyle().
			Border(lipgloss.DoubleBorder()).
			BorderForeground(lipgloss.Color("214")).
			Padding(0, 1)

	askBoxStyle = lipgloss.NewStyle().
			Border(lipgloss.DoubleBorder()).
			BorderForeground(lipgloss.Color("39")).
			Padding(0, 1)

	menuStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("62")).
			Padding(0, 1)

	menuRowStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("250"))

	menuRowSelectedStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("230")).
				Background(lipgloss.Color("62"))

	// tool call rendering: ⏺ headline dot, tool name, dim args, ⎿ result mark
	toolDotRunStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	toolDotOKStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("71"))
	toolDotErrStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))

	toolNameStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("117"))

	resultMarkStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("240"))

	resultStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("245"))

	// codeBlockStyle renders expanded tool output like a compact code pane.
	codeBlockStyle = lipgloss.NewStyle().
			Background(lipgloss.Color("235")).
			Foreground(lipgloss.Color("252")).
			Padding(0, 1)

	// cache & context metrics styles
	cacheGreenStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("71")).Bold(true)
	cacheGoldStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	cacheDimStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	ctxHealthyStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("71"))
	ctxWarnStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	ctxCritStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("203")).Bold(true)

	// Modern Pill & Badge Styles (San & Maki parity)
	brandPillStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("230")).
			Background(lipgloss.Color("62")).
			Padding(0, 1)

	statusPillStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("71")).
			Background(lipgloss.Color("236")).
			Padding(0, 1)

	modelPillStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("117")).
			Background(lipgloss.Color("236")).
			Padding(0, 1)

	workspacePillStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("222")).
				Background(lipgloss.Color("236")).
				Padding(0, 1)

	mcpPillStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("176")).
			Background(lipgloss.Color("236")).
			Padding(0, 1)

	modeBuildPillStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("230")).
				Background(lipgloss.Color("28")).
				Padding(0, 1)

	modeEditPillStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("230")).
				Background(lipgloss.Color("24")).
				Padding(0, 1)

	modeYoloPillStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("230")).
				Background(lipgloss.Color("166")).
				Padding(0, 1)

	modePlanPillStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("230")).
				Background(lipgloss.Color("97")).
				Padding(0, 1)

	keyBadgeStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("250")).
			Bold(true)

	// Dynamic Stateful Input Border Styles
	borderFocusStyle = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(lipgloss.Color("62"))

	borderBusyStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("214"))

	borderCancelStyle = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(lipgloss.Color("203"))
)

// blockKind identifies a block kind in the transcript.
type blockKind int

const (
	// blockPlain is an immutable transcript line (header, user input, status
	// notes).
	blockPlain blockKind = iota
	blockLanding
	blockText
	blockReasoning
	blockTool
)

// maxToolVerbose caps the expanded tool output so a huge log cannot freeze
// the frame loop.
const maxToolVerbose = 20_000

// toolState is the lifecycle of a tool call block.
type toolState int

const (
	toolRunning toolState = iota
	toolOK
	toolErr
)

// toolInfo is the structured payload of a tool call block.
type toolInfo struct {
	name     string
	title    string // human label, e.g. "Bash", "Read", "server:tool"
	argsText string // "(ls -la)" — rendered dim after the title
	mcp      bool   // MCP-bridged tool (distinct color)
	callKind string // "tool" | "mcp" | "skill" | "subagent"
	state    toolState
	result   string
	diff     string
	isErr    bool
	expanded bool
	started  time.Time
	dur      time.Duration
}

// block is one replaceable line in the transcript (streamed content
// mutates in place instead of appending every delta).
type block struct {
	kind    blockKind
	content string
	// reasoningOpen tracks expanded state; reasoning starts expanded and
	// tab collapses it.
	reasoningOpen bool
	// sealed marks a stream that has finished; it separates the compact
	// streaming render of a reasoning block from the tab-expanded one.
	sealed bool
	// thinkingDur is how long the sealed reasoning block streamed.
	thinkingDur time.Duration
	// tool carries the structured tool call when kind == blockTool.
	tool *toolInfo
	// rendered caches the markdown rendering of a sealed text block
	// (invalidated on resize).
	rendered      string
	renderedWidth int
	renderedAt    time.Time
}

// appendBlock adds an immutable line to the transcript.
func (m *Model) appendBlock(content string) {
	m.transcript = append(m.transcript, block{kind: blockPlain, content: content})
	m.refreshViewport()
}

// ensureBlock appends a new block of the given kind and returns its index.
func (m *Model) ensureBlock(kind blockKind) int {
	m.transcript = append(m.transcript, block{kind: kind, reasoningOpen: kind == blockReasoning})
	return len(m.transcript) - 1
}

// streamText appends a text delta to the current streaming assistant block,
// opening a fresh block when no stream is open (turn start or post-tool).
func (m *Model) streamText(delta string) {
	if delta == "" {
		return
	}
	if !m.streamOpen {
		m.cur = streamBlocks{reasoning: -1, text: -1}
		m.streamOpen = true
		m.streamFirstToken = time.Now()
	}
	if m.cur.text < 0 {
		m.cur.text = m.ensureBlock(blockText)
	}
	m.transcript[m.cur.text].content += delta
}

// streamThinking appends a reasoning delta to the current thinking block and
// starts the "thought for Ns" clock.
func (m *Model) streamThinking(delta string) {
	if delta == "" {
		return
	}
	if !m.streamOpen {
		m.cur = streamBlocks{reasoning: -1, text: -1}
		m.streamOpen = true
		m.streamFirstToken = time.Now()
	}
	if m.cur.reasoning < 0 {
		m.cur.reasoning = m.ensureBlock(blockReasoning)
		m.thinkStart = time.Now()
	}
	m.transcript[m.cur.reasoning].content += delta
}

// closeStream seals the current streaming blocks: reasoning collapses (tab
// re-expands) with its duration, and the assistant text is rendered as
// markdown once.
func (m *Model) closeStream() {
	if !m.streamOpen {
		return
	}
	if !m.streamFirstToken.IsZero() {
		m.turnGenDuration += time.Since(m.streamFirstToken)
		m.streamFirstToken = time.Time{}
	}
	if m.cur.reasoning >= 0 && m.cur.reasoning < len(m.transcript) {
		b := &m.transcript[m.cur.reasoning]
		b.reasoningOpen = false
		b.sealed = true
		b.thinkingDur = time.Since(m.thinkStart).Truncate(time.Second)
	}
	if m.cur.text >= 0 && m.cur.text < len(m.transcript) {
		b := &m.transcript[m.cur.text]
		b.rendered = renderMarkdown(b.content, m.markdownWidth())
		b.renderedWidth = m.markdownWidth()
	}
	m.streamOpen = false
}

// markdownWidth is the wrap width for assistant markdown: the viewport
// width minus a small gutter, clamped to a readable minimum.
func (m *Model) markdownWidth() int {
	base := m.mainWidth()
	if base <= 0 {
		base = m.width
	}
	w := base - 6
	if w < 32 {
		w = 32
	}
	if w > 110 {
		w = 110
	}
	return w
}

// previewWidth is the wrap width for tool result previews and expanded
// output.
func (m *Model) previewWidth() int {
	w := m.width - 12
	if w < 40 {
		w = 40
	}
	if w > 140 {
		w = 140
	}
	return w
}

// invalidateRendered drops cached markdown renders after a resize so blocks
// re-wrap at the new width.
func (m *Model) invalidateRendered() {
	for i := range m.transcript {
		m.transcript[i].rendered = ""
	}
}

// mdRendererCache holds one shared glamour renderer per wrap width; creating
// a renderer parses style sheets, so it must not happen per frame.
var (
	mdMu             sync.Mutex
	mdWidth          int
	mdCachedRenderer *glamour.TermRenderer
)

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool  { return &b }

func mdRenderer(width int) (*glamour.TermRenderer, error) {
	mdMu.Lock()
	defer mdMu.Unlock()
	if mdCachedRenderer == nil || mdWidth != width {
		style := styles.DarkStyleConfig
		zero := uint(0)
		style.Document.Margin = &zero
		style.Document.BlockPrefix = ""
		style.Document.BlockSuffix = ""
		style.Document.Color = strPtr("#e2e8f0")

		style.H1.Color = strPtr("#d8b48a")
		style.H1.Bold = boolPtr(true)
		style.H2.Color = strPtr("#d8b48a")
		style.H2.Bold = boolPtr(true)
		style.H3.Color = strPtr("#9bb8f5")
		style.H3.Bold = boolPtr(true)
		style.H4.Color = strPtr("#9bb8f5")
		style.H4.Bold = boolPtr(true)
		style.Strong.Color = strPtr("#f8fafc")
		style.Strong.Bold = boolPtr(true)
		style.Emph.Color = strPtr("#cbd5e1")
		style.Emph.Italic = boolPtr(true)
		style.Code.Color = strPtr("#a5c3f7")
		style.Code.BackgroundColor = strPtr("#1c202d")
		style.Link.Color = strPtr("#8faee8")
		style.LinkText.Color = strPtr("#8faee8")
		style.BlockQuote.Color = strPtr("#94a3b8")

		r, err := glamour.NewTermRenderer(
			glamour.WithStyles(style),
			glamour.WithWordWrap(width),
			glamour.WithEmoji(),
		)
		if err != nil {
			return nil, err
		}
		mdCachedRenderer, mdWidth = r, width
	}
	return mdCachedRenderer, nil
}

// renderMarkdown renders assistant text with the shared renderer. Glamour is
// safe for sequential Renders; transcript refreshes happen on the UI
// goroutine only, so no extra locking around Render is needed.
func renderMarkdown(src string, width int) string {
	if strings.TrimSpace(src) == "" {
		return src
	}
	r, err := mdRenderer(width)
	if err != nil {
		return src
	}
	out, err := r.Render(src)
	if err != nil {
		return src
	}
	// Collapse excessive vertical gaps so hierarchical summaries stay compact.
	lines := strings.Split(strings.Trim(out, "\n"), "\n")
	compact := make([]string, 0, len(lines))
	blankRun := 0
	for _, ln := range lines {
		if strings.TrimSpace(ln) == "" {
			blankRun++
			if blankRun <= 1 {
				compact = append(compact, "")
			}
			continue
		}
		blankRun = 0
		compact = append(compact, strings.TrimRight(ln, " "))
	}
	return strings.Join(compact, "\n")
}

// refreshViewport re-renders all blocks and syncs the scroll area. Scrolling
// sticks to the bottom until the user deliberately scrolls up (pgup / wheel
// up) and resumes once they return to the bottom — the widget's own AtBottom
// answer is not trusted, since soft-wrap accounting can leave it off by a
// wrapped sliver row.
func (m *Model) refreshViewport() {
	var sb strings.Builder
	for i := range m.transcript {
		rendered := m.renderBlock(i)
		if rendered == "" {
			continue
		}
		if sb.Len() > 0 {
			sb.WriteString("\n\n")
		}
		sb.WriteString(rendered)
	}
	content := sb.String()
	if content == m.lastViewportContent {
		// Identical content: skip re-splitting and re-measuring. Pinning is
		// still re-applied because a resize changes the height without
		// changing the text, and GotoBottom is idempotent when the text is
		// unchanged, so this cannot make the view creep.
		if m.stuckBottom {
			m.viewport.GotoBottom()
		}
		return
	}
	oldOffset := m.viewport.YOffset()
	m.lastViewportContent = content
	m.viewportLines = strings.Split(content, "\n")
	m.viewport.SetContent(content)
	if m.stuckBottom {
		m.viewport.GotoBottom()
		return
	}
	m.viewport.SetYOffset(oldOffset)
}

// hasViewportAnimation reports whether a block currently inside the viewport
// embeds the tick-driven spinner, and therefore needs the transcript rebuilt on
// every tick. When nothing inside the viewport animates, a tick only moves
// header chrome that View() re-renders anyway, so rebuilding the whole
// transcript per tick was wasted work that dropped frames.
func (m *Model) hasViewportAnimation() bool {
	if !m.busy {
		return false
	}
	for i := range m.transcript {
		b := &m.transcript[i]
		if b.kind == blockTool && b.tool != nil && b.tool.state == toolRunning {
			return true
		}
		if b.kind == blockReasoning && !b.sealed {
			return true
		}
	}
	return false
}

func formatTurnDuration(d time.Duration) string {
	if d >= time.Second {
		return d.Round(100 * time.Millisecond).String()
	}
	return d.Round(time.Millisecond).String()
}

// activityLine is the single activity indicator shown just above the input,
// CommandCode-style. Keeping it out of the header avoids duplicate "thinking"
// labels.
func (m Model) activityLine() string {
	eff, think := m.effortAndThinkingLabel()
	effBadge := ""
	if eff != "" {
		effBadge = " · " + eff + " · " + think
	}
	if !m.busy {
		stats := ""
		if m.lastTurnDuration > 0 {
			stats = " · ✓ " + formatTurnDuration(m.lastTurnDuration)
			if m.lastTurnTPS > 0 {
				stats += fmt.Sprintf(" · %.1f tok/s", m.lastTurnTPS)
			}
			stats += fmt.Sprintf(" · %d tools", m.lastTurnTools)
		}
		miniPet := ""
		if !m.sidebarVisible() {
			if mp := m.renderMiniPet(); mp != "" {
				miniPet = "  " + mp
			}
		}
		return statusStyle.Render("● ready"+stats+effBadge) + miniPet
	}
	elapsed := ""
	if !m.turnStart.IsZero() {
		d := time.Since(m.turnStart)
		if d >= time.Second {
			elapsed = " · " + d.Truncate(time.Second).String()
		}
	}
	toolBadge := ""
	if m.turnToolCount > 0 {
		toolBadge = fmt.Sprintf(" · %d tools", m.turnToolCount)
	}
	phase := m.verb() + "…"
	if rt := m.runningToolSummary(); rt != "" {
		phase = "running " + rt + "…"
	} else if m.cur.reasoning >= 0 && m.cur.text < 0 {
		phase = "thinking…"
	} else if m.cur.text >= 0 {
		phase = "writing…"
	}
	miniPet := ""
	if !m.sidebarVisible() {
		if mp := m.renderMiniPet(); mp != "" {
			miniPet = "  " + mp
		}
	}
	return m.spinner.View() + " " + m.renderProgressWave() + statusStyle.Render(fmt.Sprintf(
		" %s  esc to interrupt%s%s · ↓ %s%s", phase, elapsed, toolBadge, formatTokens(int64(m.tokensOut)), effBadge)) + miniPet
}

func (m Model) runningToolSummary() string {
	for i := len(m.transcript) - 1; i >= 0; i-- {
		b := m.transcript[i]
		if b.kind == blockTool && b.tool != nil && b.tool.state == toolRunning {
			if b.tool.callKind == "subagent" {
				return "subagent " + b.tool.title
			}
			if b.tool.mcp {
				return "mcp " + b.tool.title
			}
			return strings.ToUpper(b.tool.title)
		}
	}
	return ""
}

func (m Model) effortAndThinkingLabel() (effort string, thinking string) {
	eff := m.effortSet
	if eff == "" && m.eng != nil && m.eng.LLM() != nil {
		eff = m.eng.LLM().ActiveReasoningEffort()
	}
	if eff == "" {
		eff = "auto"
	}
	think := "think:on"
	if strings.EqualFold(eff, "off") || strings.EqualFold(eff, "none") {
		think = "think:off"
	} else if m.eng != nil && m.eng.LLM() != nil {
		if cap := m.eng.LLM().ReasoningCapabilityForActive(); cap.Style == "none" {
			think = "think:n/a"
		}
	}
	return "effort:" + eff, think
}

// renderBlock renders one transcript entry.
func (m *Model) renderBlock(i int) string {
	b := &m.transcript[i]
	switch b.kind {
	case blockLanding:
		return m.renderLandingPage()
	case blockReasoning:
		return m.renderReasoningBlock(i)
	case blockText:
		w := m.markdownWidth()
		if m.streamOpen && i == m.cur.text {
			if strings.TrimSpace(b.content) != "" && (b.rendered == "" || b.renderedWidth != w || time.Since(b.renderedAt) >= 100*time.Millisecond) {
				b.rendered = renderMarkdown(b.content, w)
				b.renderedWidth = w
				b.renderedAt = time.Now()
			}
			if b.rendered != "" {
				return b.rendered + " ▋"
			}
			return m.plainWrap(b.content) + "▋"
		}
		if b.rendered != "" {
			return b.rendered
		}
		if b.renderedWidth != w && strings.TrimSpace(b.content) != "" {
			b.rendered = renderMarkdown(b.content, w)
			b.renderedWidth = w
			return b.rendered
		}
		return m.plainWrap(b.content)
	case blockTool:
		return m.renderToolBlock(i)
	case blockPlain:
		w := m.markdownWidth()
		if b.rendered != "" && b.renderedWidth == w {
			return b.rendered
		}
		b.rendered = wrapPlainText(b.content, w)
		b.renderedWidth = w
		return b.rendered
	default:
		return b.content
	}
}

func renderUserMessage(text string, width int) string {
	if idx := strings.Index(text, "\n\n<goal_directive>"); idx != -1 {
		text = strings.TrimSpace(text[:idx])
	} else if idx := strings.Index(text, "<goal_directive>"); idx != -1 {
		text = strings.TrimSpace(text[:idx])
	}
	if idx := strings.Index(text, "\n\nReferenced context:\n"); idx != -1 {
		prompt := strings.TrimSpace(text[:idx])
		rest := text[idx+len("\n\nReferenced context:\n"):]
		var paths []string
		for _, line := range strings.Split(rest, "\n") {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "@") && strings.HasSuffix(t, ":") {
				paths = append(paths, strings.TrimSuffix(t, ":"))
			}
		}
		if len(paths) > 0 {
			text = prompt + "\n\n" + lipgloss.NewStyle().Foreground(colorMuted).Render("📎 "+strings.Join(paths, ", "))
		} else {
			text = prompt
		}
	}
	w := width - 2
	if w < 20 {
		w = 20
	}
	return userCardStyle.Width(w).Render(strings.TrimSpace(text))
}

// reasoningTailLines is how many lines of a streaming reasoning block render
// below the header. Keeping the block compact means the ✻ header stays on
// screen next to the action instead of scrolling away above a wall of text.
const reasoningTailLines = 3

// renderReasoningBlock renders the thinking block in one of three states:
//
//	streaming   ⏺ Thinking… + the last few reasoning lines (compact)
//	collapsed   ⏺ Thought for 3s · preview (ctrl+o expands)
//	expanded    ⏺ Thought for 3s (ctrl+o collapses) + the full body
func (m *Model) renderReasoningBlock(i int) string {
	b := &m.transcript[i]

	if b.reasoningOpen && !b.sealed {
		if strings.TrimSpace(b.content) == "" {
			return reasoningStyle.Render("⏺ Thinking…")
		}
		lines := nonEmptyLines(b.content)
		header := "⏺ Thinking…"
		if len(lines) > reasoningTailLines {
			header += fmt.Sprintf(" (%d lines)", len(lines))
		}
		header += "  (ctrl+o)"
		tail := lines
		if len(tail) > reasoningTailLines {
			tail = tail[len(tail)-reasoningTailLines:]
		}
		return reasoningStyle.Render(header) + "\n" + reasoningStyle.Render(indent(strings.Join(tail, "\n"), "│ "))
	}

	if !b.sealed && m.busy && m.cur.reasoning == i {
		header := m.spinner.View() + " " + reasoningStyle.Render("Thinking…")
		if b.content != "" {
			body := reasoningStyle.Render(indent(strings.TrimRight(b.content, "\n"), "│ "))
			return header + "\n" + body
		}
		return header
	}
	if b.reasoningOpen {
		header := "⏺ Thought"
		if b.thinkingDur > 0 {
			header += " for " + b.thinkingDur.String()
		}
		body := reasoningStyle.Render(indent(strings.TrimRight(b.content, "\n"), "│ "))
		return reasoningStyle.Render(header+"  (ctrl+o to collapse)") + "\n" + body
	}

	dur := ""
	if b.thinkingDur > 0 {
		dur = fmt.Sprintf(" for %s", b.thinkingDur)
	}
	preview := oneLine(b.content)
	runes := []rune(preview)
	max := 72
	if len(runes) > max {
		preview = string(runes[:max]) + "…"
	}
	if preview == "" {
		return reasoningStyle.Render(fmt.Sprintf("⏺ Thought%s (ctrl+o to expand)", dur))
	}
	return reasoningStyle.Render(fmt.Sprintf("⏺ Thought%s · %s… (ctrl+o to expand)", dur, preview))
}

// renderToolBlock renders a tool call Claude-Code style: a ⏺ headline with
// the tool label and arguments, then a ⎿ result block (3-line preview, full
// output when expanded, duration once finished).
func (m *Model) renderToolBlock(i int) string {
	t := m.transcript[i].tool
	if t == nil {
		return ""
	}

	dotStyle := toolDotOKStyle
	switch t.state {
	case toolRunning:
		dotStyle = toolDotRunStyle
	case toolErr:
		dotStyle = toolDotErrStyle
	}

	dot := dotStyle.Render("⏺")
	if t.state == toolRunning {
		dot = m.animatedToolDot()
	}
	if t.state == toolRunning {
		dot = m.spinner.View()
	}

	head := t.title
	if !t.mcp && t.callKind != "subagent" && t.callKind != "skill" {
		head = strings.ToUpper(head)
	}
	if t.state == toolRunning {
		head += "…"
	}
	nameStyle := toolNameStyle
	switch t.callKind {
	case "mcp":
		nameStyle = mcpStyle
	case "skill":
		nameStyle = brandStyle
	case "subagent":
		nameStyle = headerStyle
	default:
		if t.mcp {
			nameStyle = mcpStyle
		}
	}
	line := dot + " " + nameStyle.Render(head) + statusStyle.Render(m.truncateWidth(t.argsText))
	if t.dur > 0 {
		line += statusStyle.Render(" (" + t.dur.String() + ")")
	}

	// Running calls have no result yet.
	if t.state == toolRunning {
		return line
	}

	body := strings.TrimSpace(t.result)
	if t.isErr {
		if body == "" {
			body = "failed"
		}
		return line + "\n" + toolErrStyle.Render("  ✗ "+m.truncateWidth(oneLine(body)))
	}

	// Edit/write results carry a unified diff; render it with added/removed
	// coloring instead of a plain preview.
	if t.diff != "" {
		return line + "\n" + m.renderDiff(t.diff, t.expanded)
	}

	if t.expanded {
		if body == "" {
			body = "(no output)"
		} else {
			body = t.result
		}
		if len(body) > maxToolVerbose {
			body = body[:maxToolVerbose] + "\n… output truncated"
		}
		return line + "\n" + m.renderCodeBlock(body, 2000)
	}

	// Agy CLI style: compact 1-line preview when collapsed.
	lines := nonEmptyLines(body)
	if len(lines) > 0 {
		preview := m.truncateWidth(lines[0])
		if extra := len(lines) - 1; extra > 0 {
			line += "\n" + resultMarkStyle.Render("  ⎿ ") + resultStyle.Render(preview) + statusStyle.Render(fmt.Sprintf("  … + %d more (ctrl+o to expand)", extra))
		} else {
			line += "\n" + resultMarkStyle.Render("  ⎿ ") + resultStyle.Render(preview)
		}
	}
	return line
}

// renderCodeBlock renders expanded tool output with line numbers and a subtle
// background, similar to CommandCode's inline code pane.
func (m Model) renderCodeBlock(text string, maxLines int) string {
	text = strings.TrimRight(text, "\n")
	if strings.TrimSpace(text) == "" {
		return codeBlockStyle.Render("(no output)")
	}
	lines := strings.Split(text, "\n")
	truncated := false
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[:maxLines]
		truncated = true
	}
	width := len(strconv.Itoa(len(lines)))
	rows := make([]string, 0, len(lines)+1)
	for i, ln := range lines {
		num := statusStyle.Render(fmt.Sprintf("%*d ", width, i+1))
		rows = append(rows, num+resultStyle.Render(m.truncateWidth(ln)))
	}
	if truncated {
		rows = append(rows, statusStyle.Render("  … output truncated"))
	}
	return codeBlockStyle.Render(strings.Join(rows, "\n"))
}

// plainWrap hard-wraps plain streamed text to the viewport width so long
// tokens don't overflow the frame.
func (m *Model) plainWrap(s string) string {
	w := m.markdownWidth()
	var out []string
	for _, line := range strings.Split(s, "\n") {
		for len([]rune(line)) > w {
			out = append(out, string([]rune(line)[:w]))
			line = string([]rune(line)[w:])
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// sanitizeUserText normalizes line endings, expands tabs, and strips raw ANSI
// sequences so pasted terminal text cannot corrupt transcript layout or bleed
// background styles into the sidebar.
func sanitizeUserText(s string) string {
	if s == "" {
		return ""
	}
	s = stripAnsi(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\t", "  ")
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		lines[i] = strings.TrimRight(ln, " ")
	}
	return strings.Join(lines, "\n")
}

// wrapPlainText wraps plain or ANSI-prefixed transcript lines at word
// boundaries to fit within width without adding trailing spaces or breaking
// mid-word unless a single token exceeds width.
func wrapPlainText(s string, width int) string {
	if width <= 0 || s == "" {
		return s
	}
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimRight(line, " ")
		if lipgloss.Width(line) <= width {
			out = append(out, line)
			continue
		}
		words := strings.Split(line, " ")
		cur := ""
		curW := 0
		for _, word := range words {
			ww := lipgloss.Width(word)
			if cur == "" {
				if ww <= width {
					cur = word
					curW = ww
					continue
				}
				// Hard-split a single oversized plain token.
				if !strings.Contains(word, "\x1b") {
					runes := []rune(word)
					for len(runes) > width {
						out = append(out, string(runes[:width]))
						runes = runes[width:]
					}
					cur = string(runes)
					curW = lipgloss.Width(cur)
					continue
				}
				cur = word
				curW = ww
				continue
			}
			if curW+1+ww <= width {
				cur += " " + word
				curW += 1 + ww
			} else {
				out = append(out, cur)
				if ww <= width || strings.Contains(word, "\x1b") {
					cur = word
					curW = ww
				} else {
					runes := []rune(word)
					for len(runes) > width {
						out = append(out, string(runes[:width]))
						runes = runes[width:]
					}
					cur = string(runes)
					curW = lipgloss.Width(cur)
				}
			}
		}
		if cur != "" {
			out = append(out, cur)
		}
	}
	return strings.Join(out, "\n")
}

// truncateWidth clips one line to the preview width.
func (m *Model) truncateWidth(s string) string {
	runes := []rune(s)
	w := m.previewWidth()
	if len(runes) <= w {
		return s
	}
	return string(runes[:w]) + "…"
}

// renderDiff renders a unified diff with added/removed coloring. Collapsed
// mode shows the first 12 lines plus a summary.
func (m *Model) renderDiff(diff string, expanded bool) string {
	lines := strings.Split(strings.TrimRight(diff, "\n"), "\n")
	limit := len(lines)
	if !expanded && limit > 12 {
		limit = 12
	}
	var sb strings.Builder
	added, removed := 0, 0
	for i, ln := range lines {
		switch {
		case strings.HasPrefix(ln, "+++"), strings.HasPrefix(ln, "---"):
			continue
		case strings.HasPrefix(ln, "+"):
			added++
		case strings.HasPrefix(ln, "-"):
			removed++
		}
		if i >= limit {
			continue
		}
		style := resultStyle
		switch {
		case strings.HasPrefix(ln, "+"):
			style = toolDotOKStyle
		case strings.HasPrefix(ln, "-"):
			style = toolDotErrStyle
		case strings.HasPrefix(ln, "@@"):
			style = statusStyle
		}
		mark := "     "
		if i == 0 {
			mark = "  ⎿  "
		}
		sb.WriteString("\n" + resultMarkStyle.Render(mark) + style.Render(m.truncateWidth(ln)))
	}
	if !expanded && len(lines) > limit {
		sb.WriteString(statusStyle.Render(fmt.Sprintf("\n     … + %d more (ctrl+o to expand)", len(lines)-limit)))
	}
	sb.WriteString(statusStyle.Render(fmt.Sprintf("\n     +%d −%d", added, removed)))
	return sb.String()
}

// setToolDiff attaches a unified diff to a tool block.
func (m *Model) setToolDiff(id, diff string) {
	idx, ok := m.toolLines[id]
	if !ok || idx >= len(m.transcript) || m.transcript[idx].tool == nil {
		return
	}
	m.transcript[idx].tool.diff = diff
	m.refreshViewport()
}

// hydrateTranscript rebuilds the transcript from the session's stored
// messages so --continue / --session shows the real history.
func (m *Model) hydrateTranscript() {
	if m.mgr == nil {
		return
	}
	sess, ok := m.mgr.GetSession(m.sessionID)
	if !ok {
		return
	}
	for _, msg := range sess.Messages {
		switch msg.Role {
		case "user":
			for _, b := range msg.Content {
				if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
					m.appendBlock(renderUserMessage(sanitizeUserText(b.Text), m.markdownWidth()+2))
				}
			}
		case "assistant":
			for _, b := range msg.Content {
				switch b.Type {
				case "text":
					if strings.TrimSpace(b.Text) == "" {
						continue
					}
					idx := m.ensureBlock(blockText)
					m.transcript[idx].content = b.Text
					m.transcript[idx].sealed = true
					m.transcript[idx].rendered = renderMarkdown(b.Text, m.markdownWidth())
					m.transcript[idx].renderedWidth = m.markdownWidth()
				case "reasoning", "thinking":
					if strings.TrimSpace(b.Text) == "" {
						continue
					}
					idx := m.ensureBlock(blockReasoning)
					m.transcript[idx].content = b.Text
					m.transcript[idx].reasoningOpen = false
					m.transcript[idx].sealed = true
				case "tool_use", "tool_call":
					info := newToolInfo(b.Name, b.Arguments)
					info.state = toolOK
					idx := m.ensureBlock(blockTool)
					m.transcript[idx].tool = info
					if b.ToolCallID != "" {
						m.toolLines[b.ToolCallID] = idx
					}
				}
			}
		case "tool":
			for _, b := range msg.Content {
				if b.Type != "tool_result" {
					continue
				}
				idx, ok := m.toolLines[b.ToolCallID]
				if !ok || idx >= len(m.transcript) || m.transcript[idx].tool == nil {
					continue
				}
				t := m.transcript[idx].tool
				t.result = b.Text
				t.isErr = b.IsError
				if b.IsError {
					t.state = toolErr
				} else {
					t.state = toolOK
				}
			}
		}
	}
	m.refreshViewport()
}

// moveBlockCursor moves the selection to the previous/next expandable block.
func (m *Model) moveBlockCursor(dir int) {
	if len(m.transcript) == 0 {
		return
	}
	start := len(m.transcript)
	if m.blockCursorActive && m.blockCursor >= 0 && m.blockCursor < len(m.transcript) {
		start = m.blockCursor
	}
	for i := start + dir; i >= 0 && i < len(m.transcript); i += dir {
		b := m.transcript[i]
		if b.kind == blockReasoning || (b.kind == blockTool && b.tool != nil) {
			m.blockCursor = i
			m.blockCursorActive = true
			m.status = fmt.Sprintf("block %d/%d", i+1, len(m.transcript))
			m.refreshViewport()
			return
		}
	}
}

// toggleReasoning toggles the selected reasoning block, else the newest one.
func (m *Model) toggleReasoning() {
	if m.blockCursorActive && m.blockCursor >= 0 && m.blockCursor < len(m.transcript) {
		if b := &m.transcript[m.blockCursor]; b.kind == blockReasoning {
			b.reasoningOpen = !b.reasoningOpen
			m.refreshViewport()
			return
		}
	}
	for i := len(m.transcript) - 1; i >= 0; i-- {
		if m.transcript[i].kind == blockReasoning {
			m.transcript[i].reasoningOpen = !m.transcript[i].reasoningOpen
			m.refreshViewport()
			return
		}
	}
}

// toggleToolOutput toggles the selected expandable block (tool output or
// reasoning), else the newest finished tool or reasoning block (ctrl+o).
func (m *Model) toggleToolOutput() {
	if m.blockCursorActive && m.blockCursor >= 0 && m.blockCursor < len(m.transcript) {
		b := &m.transcript[m.blockCursor]
		if b.kind == blockTool && b.tool != nil && b.tool.state != toolRunning {
			b.tool.expanded = !b.tool.expanded
			m.refreshViewport()
			return
		}
		if b.kind == blockReasoning {
			b.reasoningOpen = !b.reasoningOpen
			m.refreshViewport()
			return
		}
	}
	for i := len(m.transcript) - 1; i >= 0; i-- {
		b := &m.transcript[i]
		if b.kind == blockTool && b.tool != nil && b.tool.state != toolRunning {
			b.tool.expanded = !b.tool.expanded
			m.refreshViewport()
			return
		}
		if b.kind == blockReasoning {
			b.reasoningOpen = !b.reasoningOpen
			m.refreshViewport()
			return
		}
	}
}

// setToolRunning adds or updates the structured block of a running tool call.
func (m *Model) setToolRunning(id, name string, args map[string]any) {
	if id == "" {
		return
	}
	info := newToolInfo(name, args)
	m.setToolLine(id, block{kind: blockTool, tool: info})
}

// setToolResult updates the originating tool block with the outcome.
func (m *Model) setToolResult(id, name, result string, isErr bool) {
	if id == "" {
		return
	}
	if idx, ok := m.toolLines[id]; ok && idx < len(m.transcript) && m.transcript[idx].tool != nil {
		t := m.transcript[idx].tool
		t.result = result
		t.isErr = isErr
		if isErr {
			t.state = toolErr
		} else {
			t.state = toolOK
		}
		if !t.started.IsZero() {
			t.dur = time.Since(t.started).Truncate(100 * time.Millisecond)
		}
		return
	}
	// Result arrived without a tracked start (resumed session, dropped
	// event): render a finished block directly.
	info := newToolInfo(name, nil)
	info.result = result
	info.isErr = isErr
	if isErr {
		info.state = toolErr
	} else {
		info.state = toolOK
	}
	m.setToolLine(id, block{kind: blockTool, tool: info})
}

// setToolLine adds or replaces the transcript block keyed by a tool call id.
func (m *Model) setToolLine(id string, b block) {
	if idx, ok := m.toolLines[id]; ok && idx < len(m.transcript) {
		// Preserve the expand toggle across updates.
		if m.transcript[idx].tool != nil && b.tool != nil {
			b.tool.expanded = m.transcript[idx].tool.expanded
		}
		m.transcript[idx] = b
		return
	}
	m.transcript = append(m.transcript, b)
	m.toolLines[id] = len(m.transcript) - 1
}

// toolTitles maps canonical tool names to display labels.
var toolTitles = map[string]string{
	"bash":             "Bash",
	"read":             "Read",
	"read_multiple":    "Read",
	"write":            "Write",
	"edit":             "Edit",
	"search":           "Search",
	"find":             "Find",
	"glob":             "Glob",
	"git_status":       "GitStatus",
	"todo":             "Todo",
	"update_tasks":     "Tasks",
	"ask":              "Ask",
	"load_skill":       "Skill",
	"create_skill":     "CreateSkill",
	"list_skills":      "ListSkills",
	"create_plugin":    "CreatePlugin",
	"list_plugins":     "ListPlugins",
	"toggle_plugin":    "TogglePlugin",
	"learn_memory":     "Learn",
	"recall_memory":    "Recall",
	"invoke_subagent":  "Subagent",
	"manage_subagents": "Subagents",
	"swarm":            "Swarm",
	"index":            "Index",
}

// toolArgKeys lists, per tool, the argument keys worth echoing in the
// headline (first match wins).
var toolArgKeys = map[string][]string{
	"bash":            {"command", "cmd"},
	"read":            {"file_path", "path", "file"},
	"read_multiple":   {"paths", "file_paths"},
	"write":           {"file_path", "path", "target_file"},
	"edit":            {"file_path", "path", "target_file"},
	"search":          {"pattern", "query"},
	"find":            {"pattern", "query"},
	"glob":            {"pattern"},
	"load_skill":      {"name", "skill"},
	"create_skill":    {"name"},
	"invoke_subagent": {"role", "description", "task"},
	"swarm":           {"name", "action", "brief"},
	"recall_memory":   {"query"},
	"learn_memory":    {"content", "text"},
}

// newToolInfo builds the structured rendering payload for a tool call.
func newToolInfo(name string, args map[string]any) *toolInfo {
	info := &toolInfo{name: name, callKind: "tool", state: toolRunning, started: time.Now()}
	if server, tool, ok := splitMCPName(name); ok {
		info.mcp = true
		info.callKind = "mcp"
		info.title = server + ":" + tool
		info.argsText = "  " + firstStringArg(args)
		return info
	}
	switch name {
	case "load_skill", "create_skill", "list_skills":
		info.callKind = "skill"
	case "invoke_subagent", "manage_subagents", "swarm":
		info.callKind = "subagent"
	}
	title, ok := toolTitles[name]
	if !ok {
		title = name
	}
	info.title = title
	if keys, ok := toolArgKeys[name]; ok {
		if a := firstStringArg(args, keys...); a != "" {
			info.argsText = "(" + a + ")"
		}
	} else {
		if a := firstStringArg(args); a != "" {
			info.argsText = "  " + a
		}
	}
	return info
}

// splitMCPName recognizes MCP-bridged tool names in either registered form:
// "server/tool" or the alias "mcp__server__tool".
func splitMCPName(name string) (server, tool string, ok bool) {
	if strings.Contains(name, "/") {
		parts := strings.SplitN(name, "/", 2)
		if parts[0] != "" && parts[1] != "" {
			return parts[0], parts[1], true
		}
		return "", "", false
	}
	if strings.HasPrefix(name, "mcp__") {
		parts := strings.SplitN(strings.TrimPrefix(name, "mcp__"), "__", 2)
		if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
			return parts[0], parts[1], true
		}
	}
	return "", "", false
}

// firstStringArg returns the first present string argument, trying keys in
// order and falling back to the first string value in the map.
func firstStringArg(args map[string]any, keys ...string) string {
	if args == nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := args[k].(string); ok && v != "" {
			return oneLine(v)
		}
	}
	// Deterministic fallback: alphabetical key order.
	names := make([]string, 0, len(args))
	for k := range args {
		names = append(names, k)
	}
	sortStrings(names)
	for _, k := range names {
		if v, ok := args[k].(string); ok && v != "" {
			return oneLine(v)
		}
	}
	return ""
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// nonEmptyLines returns the trimmed, non-empty lines of s.
func nonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimRight(line, " \t\r"); strings.TrimSpace(t) != "" {
			out = append(out, t)
		}
	}
	return out
}

// argsPreview renders a compact argument preview from the call's arguments
// (used by the approval box; the transcript uses structured headlines).
func argsPreview(args map[string]any) string {
	var parts []string
	for _, k := range []string{"command", "file_path", "pattern", "path", "description"} {
		if v, ok := args[k].(string); ok {
			preview := oneLine(v)
			if len([]rune(preview)) > 48 {
				preview = string([]rune(preview)[:48]) + "…"
			}
			parts = append(parts, preview)
		}
	}
	return strings.Join(parts, " · ")
}

// appendSessionHeader is the landing banner shown on start and after /new or /clear.
func (m *Model) appendSessionHeader() {
	m.transcript = append(m.transcript, block{
		kind:    blockLanding,
		content: m.landingText(),
	})
}

// renderApprovalBox builds the inline tool-approval prompt.
func (m Model) renderApprovalBox() string {
	rows := []string{headerStyle.Render("tool approval")}
	for i, tc := range m.pendingApproval {
		num := fmt.Sprintf("  %d) ", i+1)
		if len(m.pendingApproval) == 1 {
			num = "  "
		}
		rows = append(rows, toolStyle.Render(num+"⚙ "+tc.Name)+
			statusStyle.Render("  "+argsPreview(tc.Arguments)))
	}
	rows = append(rows, statusStyle.Render("[y] grant · [a] grant always · [n] deny"))
	return permBoxStyle.Render(strings.Join(rows, "\n"))
}

// renderAskBox builds the inline question prompt for the current question.
func (m Model) renderAskBox() string {
	a := m.pendingAsk
	if a == nil || a.qi >= len(a.questions) {
		return ""
	}
	q := a.questions[a.qi]
	title := fmt.Sprintf("question %d/%d", a.qi+1, len(a.questions))
	if q.Header != "" {
		title += " — " + q.Header
	}
	rows := []string{headerStyle.Render(title), q.Question}
	picked := map[string]bool{}
	for _, o := range a.picks[q.ID] {
		picked[o] = true
	}
	for i, opt := range q.Options {
		marker := " "
		switch {
		case picked[opt]:
			marker = "●"
		case i == q.Recommended:
			marker = "•"
		}
		rows = append(rows, fmt.Sprintf("  %s %d) %s", marker, i+1, opt))
	}
	if len(q.Options) > 0 && len(q.Options) < 9 {
		rows = append(rows, statusStyle.Render(fmt.Sprintf("    %d) Other (write custom answer)", len(q.Options)+1)))
	} else if len(q.Options) >= 9 {
		rows = append(rows, statusStyle.Render("    c) Other (write custom answer)"))
	}
	if a.writing || len(q.Options) == 0 {
		rows = append(rows, menuRowSelectedStyle.Render("  Custom answer: "+a.customText+"▌"))
		rows = append(rows, statusStyle.Render("type answer · enter submit · esc back"))
		return askBoxStyle.Render(strings.Join(rows, "\n"))
	}
	hint := "1-9 answer · c/0 write custom · enter confirm"
	if q.Multi {
		hint = "1-9 toggle · c/0 write custom · enter confirm"
	}
	rows = append(rows, statusStyle.Render(hint))
	return askBoxStyle.Render(strings.Join(rows, "\n"))
}

// renderContextBar builds a compact 8-cell visual bar showing context window fill.
func renderContextBar(used, limit int) string {
	if limit <= 0 {
		return ""
	}
	pct := float64(used) / float64(limit)
	if pct < 0 {
		pct = 0
	} else if pct > 1.0 {
		pct = 1.0
	}
	const barWidth = 8
	filled := int(pct*float64(barWidth) + 0.5)
	if filled > barWidth {
		filled = barWidth
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", barWidth-filled)
	pctVal := pct * 100
	var style lipgloss.Style
	switch {
	case pctVal >= 80:
		style = ctxCritStyle
	case pctVal >= 50:
		style = ctxWarnStyle
	default:
		style = ctxHealthyStyle
	}
	return style.Render(fmt.Sprintf("[%s] %.0f%%", bar, pctVal))
}

// renderStatusBar builds the hints + usage footer line with active model info.
// Hints degrade gracefully on narrow terminals: the model pill and usage
// counters on the sides always win, and the longest hint set that fits is
// shown in between.
func (m Model) renderStatusBar() string {
	scroll := ""
	if !m.viewport.AtTop() {
		scroll += "↑"
	}
	if !m.stuckBottom {
		scroll += "↓"
	}

	modelPill := modelPillStyle.Render("⬡ " + m.modelLabel())

	mw := m.mainWidth()
	if mw <= 0 {
		mw = m.width
	}
	right := fmt.Sprintf("↑ %s  ↓ %s", formatTokens(int64(m.tokensIn)), formatTokens(int64(m.tokensOut)))
	if m.contextTokens > 0 {
		window := llm.ContextWindowFor(m.modelName)
		if window > 0 {
			cBar := renderContextBar(m.contextTokens, window)
			if cBar != "" && mw >= 100 {
				right += fmt.Sprintf("  ctx %s (%s/%s)", cBar, formatTokens(int64(m.contextTokens)), formatTokens(int64(window)))
			} else {
				pct := float64(m.contextTokens) / float64(window) * 100
				right += fmt.Sprintf("  ctx %.0f%% (%s/%s)", pct, formatTokens(int64(m.contextTokens)), formatTokens(int64(window)))
			}
		} else {
			right += fmt.Sprintf("  ctx %s", formatTokens(int64(m.contextTokens)))
		}
	}
	if m.cacheHit > 0 {
		pct := m.cacheHit * 100
		var cStyle lipgloss.Style
		switch {
		case pct >= 95:
			cStyle = cacheGreenStyle
		case pct >= 75:
			cStyle = cacheGoldStyle
		default:
			cStyle = cacheDimStyle
		}
		right += fmt.Sprintf("  cache %s", cStyle.Render(fmt.Sprintf("%.0f%%", pct)))
	}
	if m.zaiQuota.Available {
		right += fmt.Sprintf("  zai 5h:%.0f%% wk:%.0f%%", m.zaiQuota.FiveHourPct, m.zaiQuota.WeeklyPct)
	}
	if m.estimatedCost > 0 {
		costStr := llm.FormatCost(m.estimatedCost)
		if m.savingsPct >= 10 && m.costSavings > 0 {
			right += fmt.Sprintf("  %s (%s)", brandStyle.Render(costStr), toolDotOKStyle.Render(fmt.Sprintf("-%.0f%%", m.savingsPct)))
		} else {
			right += fmt.Sprintf("  %s", brandStyle.Render(costStr))
		}
	}

	left := modelPill
	if !m.stuckBottom {
		left = statusStyle.Render(scroll+" scroll · esc bottom · ") + left
	} else if scroll != "" {
		left = statusStyle.Render(scroll+" pgup/wheel scroll · ") + left
	}

	selectHint := "F3 wheel"
	if !m.mouseSelectMode {
		selectHint = "F3 select (WHEEL ON)"
	}
	used := len([]rune(stripAnsi(left))) + len([]rune(stripAnsi(right)))
	hints := []string{
		"shift+tab effort · " + selectHint + " · ^Y copy · /help",
		"shift+tab effort · " + selectHint + " · /help",
		"/help commands · /new fresh",
		"? help",
		"",
	}
	for _, candidate := range hints {
		if len([]rune(candidate))+used+3 <= mw {
			if candidate != "" {
				left += "  " + statusStyle.Render(candidate)
			}
			break
		}
	}

	gap := mw - len([]rune(stripAnsi(left))) - len([]rune(stripAnsi(right)))
	if gap < 1 {
		gap = 1
	}
	return left + strings.Repeat(" ", gap) + statusStyle.Render(right)
}

// formatTokens renders token counts in k format.
func formatTokens(n int64) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%d", n)
}

// indent prefixes every non-empty line of s.
func indent(s, prefix string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := range lines {
		if lines[i] != "" {
			lines[i] = prefix + lines[i]
		}
	}
	return strings.Join(lines, "\n")
}

// oneLine flattens a string to its first non-empty line.
func oneLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
}

// stripAnsi is a rough ANSI escape stripper for width math.
func stripAnsi(s string) string {
	var sb strings.Builder
	inEscape := false
	for _, r := range s {
		if inEscape {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				inEscape = false
			}
			continue
		}
		if r == '\033' {
			inEscape = true
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}
