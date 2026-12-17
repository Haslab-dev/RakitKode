package tui

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/Haslab-dev/RakitKode/agent"
	"github.com/Haslab-dev/RakitKode/agentconfig"
	"github.com/Haslab-dev/RakitKode/llm"
	"github.com/Haslab-dev/RakitKode/mcp"
)

// command is one slash command.
type command struct {
	name        string
	description string
	// action runs when the command executes. It returns transcript lines and
	// an optional async command (long work like /mcp reconnect or /compact
	// runs in a goroutine and reports back via noticeMsg).
	action func(m *Model) ([]string, tea.Cmd)
}

// slashCommands is the registry shown by the "/" menu.
var slashCommands = []command{
	{
		name:        "/attach",
		description: "attach an image or file: /attach <path>",
		action:      actionAttach,
	},
	{
		name:        "/clear",
		description: "clear the screen (history is kept)",
		action:      actionClear,
	},
	{
		name:        "/compact",
		description: "summarize this session's history to free context",
		action:      actionCompact,
	},
	{
		name:        "/copy",
		description: "copy the last assistant response to clipboard",
		action:      actionCopy,
	},
	{
		name:        "/context",
		description: "context window visual allocation & prompt cache breakdown",
		action:      actionContext,
	},
	{
		name:        "/cost",
		description: "token metrics and estimated cost ($)",
		action:      actionCost,
	},
	{
		name:        "/diff",
		description: "view uncommitted workspace changes",
		action:      actionDiff,
	},
	{
		name:        "/effort",
		description: "reasoning effort: /effort low|medium|high|off",
		action:      actionEffort,
	},
	{
		name:        "/exit",
		description: "exit rakit",
		action:      actionQuit,
	},
	{
		name:        "/goal",
		description: "autonomous goal: /goal [objective | clear | from-chat]",
		action:      actionGoal,
	},
	{
		name:        "/help",
		description: "list commands",
		// action is nil (listing the registry from its own initializer
		// would be an initialization cycle); handleSlashInput special-cases it.
		action: nil,
	},
	{
		name:        "/mcp",
		description: "MCP servers: interactive manager, or /mcp [add|import|on|off|reconnect|list]",
		action:      actionMCP,
	},
	{
		name:        "/mode",
		description: "permission mode: /mode plan|build|edit|yolo|auto",
		action:      actionMode,
	},
	{
		name:        "/new",
		description: "start a brand new conversation session",
		action:      actionNew,
	},
	{
		name:        "/pet",
		description: "companion pet: /pet cat|fox|bot|on|off",
		action:      actionPet,
	},
	{
		name:        "/plugins",
		description: "list plugins; /plugins install <marketplace> <id> | uninstall <id>",
		action:      actionPlugins,
	},
	{
		name:        "/config",
		description: "import providers/models from other agents: /config import [codex|opencode|claude|agy|all]",
		action:      actionConfig,
	},
	{
		name:        "/provider",
		description: "manage LLM providers: add, change API key (k), change URL (u), fetch models, enable/disable",
		action:      actionProvider,
	},
	{
		name:        "/apikey",
		description: "update API key for the active provider (or open provider key editor)",
		action:      actionAPIKey,
	},
	{
		name:        "/queue",
		description: "queue a steering instruction for the running turn",
		action:      actionQueue,
	},
	{
		name:        "/resume",
		description: "open a session from history",
		action:      actionResume,
	},
	{
		name:        "/resume-turn",
		description: "resume the interrupted turn in this session",
		action:      actionResumeTurn,
	},
	{
		name:        "/select",
		description: "toggle native terminal mouse drag-to-select & copy (F3)",
		action:      actionSelectMode,
	},
	{
		name:        "/undo",
		description: "restore files from the last mutating batch",
		action:      actionUndo,
	},
	{
		name:        "/usage",
		description: "global & per-session token usage by model and provider: /usage [session|global|providers|models]",
		action:      actionUsage,
	},
	{
		name:        "/model",
		description: "pick the model for this session (interactive)",
		action:      nil, // special-cased in handleSlashInput: opens the picker
	},
	{
		name:        "/quit",
		description: "exit rakit",
		action:      actionQuit,
	},
	{
		name:        "/sessions",
		description: "list agent sessions",
		action:      actionShowSessions,
	},
	{
		name:        "/skills",
		description: "skills browser & installer: /skills [install <url|path>|import [source]|<name>]",
		action:      actionSkills,
	},
	{
		name:        "/status",
		description: "session status: model, tokens, tools, mcp, skills",
		action:      actionStatus,
	},
	{
		name:        "/tasks",
		description: "background tasks, sub-agents and the task ledger; /tasks stop <id>",
		action:      actionTasks,
	},
	{
		name:        "/tools",
		description: "list registered tools (core + MCP)",
		action:      actionTools,
	},
	{
		name:        "/yolo",
		description: "toggle tool-call auto-approval",
		action:      actionToggleYolo,
	},
}

// slashItem is one row in the slash menu.
type slashItem struct {
	text  string
	desc  string
	index int
}

// openSlashMenu activates the "/" popup filtered by query.
func (m *Model) openSlashMenu(query string) {
	m.menuItems = m.filterCommands(query)
	m.menuSelected = 0
	m.menuNavigated = false
	m.menuOpen = len(m.menuItems) > 0
}

// filterCommands matches the query against the registry: prefix matches
// first, then substring matches.
func (m *Model) filterCommands(query string) []slashItem {
	items := make([]slashItem, 0, len(slashCommands))
	for i, c := range slashCommands {
		items = append(items, slashItem{text: c.name, desc: c.description, index: i})
	}
	if query == "" {
		return items
	}
	q := strings.ToLower(query)
	var prefix, substring, descMatch []slashItem
	for _, it := range items {
		name := strings.TrimPrefix(it.text, "/")
		switch {
		case strings.HasPrefix(name, q):
			prefix = append(prefix, it)
		case strings.Contains(name, q):
			substring = append(substring, it)
		case strings.Contains(strings.ToLower(it.desc), q):
			descMatch = append(descMatch, it)
		}
	}
	out := append(prefix, substring...)
	if len(out) == 0 {
		out = append(out, descMatch...)
	}
	return out
}

// moveMenuSelection moves the highlight by delta, clamping.
func (m *Model) moveMenuSelection(delta int) {
	if !m.menuOpen || len(m.menuItems) == 0 {
		return
	}
	m.menuNavigated = true
	m.menuSelected += delta
	if m.menuSelected < 0 {
		m.menuSelected = 0
	}
	if m.menuSelected >= len(m.menuItems) {
		m.menuSelected = len(m.menuItems) - 1
	}
}

// menuEnter applies enter/tab on the open menu. Tab completes the highlighted
// command into the input; enter executes the highlighted command (or the typed
// command+args when the user did not arrow-navigate away).
func (m *Model) menuEnter(key string) tea.Cmd {
	value := m.textarea.Value()
	m.textarea.Reset()
	chosen := ""
	if m.menuSelected >= 0 && m.menuSelected < len(m.menuItems) {
		chosen = m.menuItems[m.menuSelected].text
	}
	navigated := m.menuNavigated
	m.menuOpen = false
	m.menuNavigated = false

	if key == "tab" {
		if chosen != "" {
			m.textarea.SetValue(chosen + " ")
			if chosen == "/model" {
				m.openModelPicker("")
				m.syncLayout()
			}
		}
		return nil
	}

	typed := strings.TrimSpace(value)
	fields := strings.Fields(typed)
	exact := false
	if len(fields) > 0 {
		for _, c := range slashCommands {
			if fields[0] == c.name {
				exact = true
				break
			}
		}
	}

	cmdToRun := chosen
	if !navigated && exact && len(fields) > 1 {
		cmdToRun = typed
	} else if !navigated && exact && chosen == "" {
		cmdToRun = typed
	}
	if cmdToRun == "" {
		return nil
	}
	if cmdToRun == "/model" {
		m.textarea.SetValue("/model ")
		m.openModelPicker("")
		m.syncLayout()
		return nil
	}
	m.appendBlock(userStyle.Render("❯ ") + cmdToRun)
	return m.runSlashInput(cmdToRun)
}

// handleSlashInput interprets a "/..." submission. It returns transcript
// lines plus an optional async command whose noticeMsg lands later.
func (m *Model) handleSlashInput(value string) ([]string, tea.Cmd) {
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return nil, nil
	}
	// /model takes an argument before the generic registry dispatch.
	if fields[0] == "/model" {
		if len(fields) > 1 {
			return m.resolveModelSwitch(fields[1]), nil
		}
		m.openModelPicker("")
		m.pickerOpen = true
		return nil, nil
	}
	for _, c := range slashCommands {
		if fields[0] == c.name {
			m.pendingSlashArgs = fields[1:]
			var lines []string
			var cmd tea.Cmd
			if c.action == nil {
				lines, cmd = actionHelp(m)
			} else {
				lines, cmd = c.action(m)
			}
			m.pendingSlashArgs = nil
			return lines, cmd
		}
	}
	var names []string
	for _, c := range slashCommands {
		names = append(names, c.name)
	}
	return []string{errorStyle.Render("unknown command " + fields[0] + " — available: " + strings.Join(names, " "))}, nil
}

// resolveModelSwitch applies a typed "/model provider/model" argument to the
// current session (and the engine default).
func (m *Model) resolveModelSwitch(arg string) []string {
	return m.applyModelSwitch(arg)
}

// actionHelp lists the command registry.
func actionHelp(m *Model) ([]string, tea.Cmd) {
	out := []string{headerStyle.Render("commands")}
	for _, c := range slashCommands {
		out = append(out, fmt.Sprintf("  %s  %s", padRight(c.name, 12), statusStyle.Render(c.description)))
	}
	return out, nil
}

// actionMode shows or sets the session's permission mode.
func actionMode(m *Model) ([]string, tea.Cmd) {
	if m.eng == nil {
		return []string{errorStyle.Render("no engine attached")}, nil
	}
	if len(m.pendingSlashArgs) == 0 {
		return []string{statusStyle.Render("permission mode: " + m.eng.PermissionModeFor(m.sessionID))}, nil
	}
	mode := strings.ToLower(m.pendingSlashArgs[0])
	switch mode {
	case "plan", "build", "edit", "yolo", "auto":
	default:
		return []string{errorStyle.Render("mode must be plan|build|edit|yolo|auto")}, nil
	}
	if err := m.eng.SetPermissionMode(m.sessionID, mode); err != nil {
		return []string{errorStyle.Render("failed: " + err.Error())}, nil
	}
	return []string{toolDotOKStyle.Render("✓ permission mode: " + mode)}, nil
}

// actionPlugins lists plugins and installs/uninstalls marketplace entries.
func actionPlugins(m *Model) ([]string, tea.Cmd) {
	if m.eng == nil {
		return []string{errorStyle.Render("no engine attached")}, nil
	}
	pm := m.eng.Plugins()
	args := m.pendingSlashArgs
	if len(args) >= 3 && args[0] == "install" {
		p, err := pm.InstallPlugin(args[1], args[2])
		if err != nil {
			return []string{errorStyle.Render("install failed: " + err.Error())}, nil
		}
		m.eng.ReloadPlugins(m.sessionID)
		return []string{toolDotOKStyle.Render("✓ installed " + p.ID + " (" + p.Version + ")")}, nil
	}
	if len(args) >= 2 && args[0] == "uninstall" {
		if err := pm.UninstallPlugin(args[1]); err != nil {
			return []string{errorStyle.Render("uninstall failed: " + err.Error())}, nil
		}
		m.eng.ReloadPlugins(m.sessionID)
		return []string{toolDotOKStyle.Render("✓ uninstalled " + args[1])}, nil
	}

	out := []string{headerStyle.Render("plugins")}
	plugins := pm.List()
	sort.Slice(plugins, func(i, j int) bool { return plugins[i].ID < plugins[j].ID })
	for _, p := range plugins {
		state := "off"
		if p.Enabled {
			state = "on"
		}
		out = append(out, fmt.Sprintf("  %-3s %-24s %-8s %s", state, truncate(p.ID, 24), p.Version, truncate(p.Description, 44)))
	}
	markets := pm.ListMarketplaces()
	if len(markets) > 0 {
		out = append(out, statusStyle.Render("  marketplaces"))
		for _, mp := range markets {
			out = append(out, fmt.Sprintf("    %-20s %s", mp.ID, mp.Source.Source))
		}
	}
	return out, nil
}

// actionQueue queues a steering instruction without interrupting the turn.
func actionQueue(m *Model) ([]string, tea.Cmd) {
	if m.mgr == nil {
		return []string{errorStyle.Render("no engine attached")}, nil
	}
	text := strings.TrimSpace(strings.Join(m.pendingSlashArgs, " "))
	if text == "" {
		return []string{statusStyle.Render("usage: /queue <instruction>")}, nil
	}
	if err := m.mgr.SteerMessageQueued(m.sessionID, text); err != nil {
		return []string{errorStyle.Render("queue failed: " + err.Error())}, nil
	}
	return []string{toolDotOKStyle.Render("✓ queued steering instruction")}, nil
}

// actionGoal manages thread-scoped autonomous goals (/goal).
func actionGoal(m *Model) ([]string, tea.Cmd) {
	if m.mgr == nil {
		return []string{errorStyle.Render("no engine attached")}, nil
	}

	args := strings.TrimSpace(strings.Join(m.pendingSlashArgs, " "))
	if args == "" {
		goal, ok := m.mgr.GetGoal(m.sessionID)
		if !ok || goal.Status != "active" {
			return []string{
				headerStyle.Render("goal status"),
				statusStyle.Render("  no active goal set for this session"),
				statusStyle.Render("  set one with: /goal <completion condition>"),
			}, nil
		}
		out := []string{
			headerStyle.Render("active goal"),
			fmt.Sprintf("  Objective:   %s", goal.Objective),
			fmt.Sprintf("  Status:      %s", goal.Status),
			fmt.Sprintf("  Steps:       %d / %d", goal.ContinuationCount, goal.MaxContinuations),
			fmt.Sprintf("  No-progress: %d / %d", goal.NoProgressCount, goal.MaxNoProgressContinuations),
			fmt.Sprintf("  Started:     %s", goal.CreatedAt.Format("15:04:05")),
		}
		if goal.LastEvaluation != nil {
			out = append(out, fmt.Sprintf("  Last check:  satisfied=%v blocker=%s", goal.LastEvaluation.Satisfied, goal.LastEvaluation.Blocker))
			if goal.LastEvaluation.Reason != "" {
				out = append(out, fmt.Sprintf("  Reason:      %s", goal.LastEvaluation.Reason))
			}
		}
		return out, nil
	}

	lower := strings.ToLower(args)
	if lower == "clear" || lower == "reset" || lower == "off" {
		if m.mgr.ClearGoal(m.sessionID) {
			return []string{toolDotOKStyle.Render("✓ active goal cleared")}, nil
		}
		return []string{statusStyle.Render("no active goal was set")}, nil
	}

	prompt := "/goal " + args
	return nil, func() tea.Msg {
		if err := m.mgr.SendMessage(context.Background(), m.sessionID, prompt, nil); err != nil {
			return noticeMsg{lines: []string{errorStyle.Render("failed to start goal: " + err.Error())}}
		}
		return nil
	}
}

// actionTasks lists background tasks, sub-agents and the task ledger, and can
// stop a background task with "/tasks stop <id>".
func actionTasks(m *Model) ([]string, tea.Cmd) {
	if m.mgr == nil {
		return []string{errorStyle.Render("no engine attached")}, nil
	}
	if len(m.pendingSlashArgs) >= 2 && m.pendingSlashArgs[0] == "stop" {
		id := m.pendingSlashArgs[1]
		if m.mgr.StopBackgroundTask(id) {
			return []string{toolDotOKStyle.Render("✓ stopping task " + id)}, nil
		}
		return []string{errorStyle.Render("task not running: " + id)}, nil
	}

	out := []string{headerStyle.Render("tasks")}

	out = append(out, statusStyle.Render("  background"))
	tasks := m.mgr.BackgroundTasks(m.sessionID)
	if len(tasks) == 0 {
		out = append(out, statusStyle.Render("    none"))
	}
	for _, t := range tasks {
		line := fmt.Sprintf("    [%s] %-9s %s", t.ID, t.Status, truncate(oneLine(t.Command), 48))
		if t.Status != "running" && t.OutputTail != "" {
			line += statusStyle.Render(" · " + truncate(oneLine(t.OutputTail), 32))
		}
		out = append(out, line)
	}

	out = append(out, statusStyle.Render("  sub-agents"))
	subs := m.mgr.GetSubagents(m.sessionID)
	if len(subs) == 0 {
		out = append(out, statusStyle.Render("    none"))
	}
	for _, s := range subs {
		id := s.ID
		if len(id) > 8 {
			id = id[:8]
		}
		out = append(out, fmt.Sprintf("    [%s] %-14s %-9s %s", id, truncate(s.Name, 14), s.State, truncate(s.Model, 22)))
	}

	if sess, ok := m.mgr.GetSession(m.sessionID); ok && len(sess.Tasks) > 0 {
		out = append(out, statusStyle.Render("  task ledger"))
		for _, t := range sess.Tasks {
			mark := "○"
			switch t.Status {
			case "completed":
				mark = "✓"
			case "in_progress":
				mark = "◐"
			}
			out = append(out, fmt.Sprintf("    %s %s", mark, truncate(t.Title, 64)))
		}
	}
	return out, nil
}

// actionUndo restores files from the last mutating batch.
func actionUndo(m *Model) ([]string, tea.Cmd) {
	if m.eng == nil {
		return []string{errorStyle.Render("no engine attached")}, nil
	}
	if err := m.eng.UndoLast(m.sessionID); err != nil {
		return []string{errorStyle.Render("undo failed: " + err.Error())}, nil
	}
	return []string{toolDotOKStyle.Render("✓ restored the last checkpoint")}, nil
}

// actionResume opens the session history picker.
func actionResume(m *Model) ([]string, tea.Cmd) {
	m.openSessionPicker()
	return nil, nil
}

// actionResumeTurn resumes an interrupted turn recovered from the journal.
func actionResumeTurn(m *Model) ([]string, tea.Cmd) {
	if m.eng == nil {
		return []string{errorStyle.Render("no engine attached")}, nil
	}
	if err := m.eng.ResumeTurn(m.sessionID); err != nil {
		return []string{errorStyle.Render("resume failed: " + err.Error())}, nil
	}
	return []string{toolDotOKStyle.Render("✓ resumed turn")}, nil
}

// actionToggleYolo flips the session's auto-approval flag.
func actionToggleYolo(m *Model) ([]string, tea.Cmd) {
	if m.mgr == nil {
		return []string{errorStyle.Render("no engine attached")}, nil
	}
	sess, ok := m.mgr.GetSession(m.sessionID)
	if !ok {
		return []string{errorStyle.Render("session not found")}, nil
	}
	next := !sess.AutoApprove
	if err := m.mgr.SetAutoApprove(m.sessionID, next); err != nil {
		return []string{errorStyle.Render("failed: " + err.Error())}, nil
	}
	if next {
		return []string{toolDotOKStyle.Render("✓ yolo on — mutating tool calls run without asking")}, nil
	}
	return []string{statusStyle.Render("yolo off — mutating tool calls ask for approval")}, nil
}

// actionShowSessions lists the manager's sessions, marking the current one.
// actionShowSessions lists sessions newest-first and opens the interactive
// session picker so the user can move up/down and press enter to switch.
func actionShowSessions(m *Model) ([]string, tea.Cmd) {
	out := []string{headerStyle.Render("sessions")}
	if m.mgr == nil {
		return append(out, statusStyle.Render("  no engine attached")), nil
	}
	sessions := m.mgr.ListSessions()
	if len(sessions) == 0 {
		return append(out, statusStyle.Render("  none saved")), nil
	}
	sort.SliceStable(sessions, func(i, j int) bool {
		if !sessions[i].UpdatedAt.Equal(sessions[j].UpdatedAt) {
			return sessions[i].UpdatedAt.After(sessions[j].UpdatedAt)
		}
		return sessions[i].ID < sessions[j].ID
	})
	for _, s := range sessions {
		marker := " "
		if s.ID == m.sessionID {
			marker = "●"
		}
		id := s.ID
		if len(id) > 8 {
			id = id[:8]
		}
		out = append(out, fmt.Sprintf(" %s [%s] %-24s %-10s %d msgs",
			marker, id, truncate(s.Name, 24), s.State, len(s.Messages)))
	}
	m.openSessionPicker()
	return out, nil
}

// actionStatus renders a one-glance session panel: model, usage, tools,
// MCP servers, skills, approvals.
func actionStatus(m *Model) ([]string, tea.Cmd) {
	out := []string{headerStyle.Render("status")}
	if m.mgr == nil {
		return append(out, statusStyle.Render("  no engine attached")), nil
	}
	if sess, ok := m.mgr.GetSession(m.sessionID); ok {
		id := sess.ID
		if len(id) > 8 {
			id = id[:8]
		}
		out = append(out, fmt.Sprintf("  %-9s %s · %s", "session", id, sess.State))
	}
	out = append(out, fmt.Sprintf("  %-9s %s", "model", m.modelLabel()))
	eff, think := m.effortAndThinkingLabel()
	out = append(out, fmt.Sprintf("  %-9s %s · %s", "thinking", eff, think))
	if m.zaiQuota.Available {
		out = append(out, fmt.Sprintf("  %-9s %s (5h: %.0f%% · weekly: %.0f%%)",
			"z.ai", m.zaiQuota.Level, m.zaiQuota.FiveHourPct, m.zaiQuota.WeeklyPct))
	}
	usage := fmt.Sprintf("↑ %s  ↓ %s", formatTokens(int64(m.tokensIn)), formatTokens(int64(m.tokensOut)))
	if m.contextTokens > 0 {
		usage += fmt.Sprintf(" · ctx %s", formatTokens(int64(m.contextTokens)))
	}
	if m.cacheHit > 0 {
		usage += fmt.Sprintf(" · cache %.0f%%", m.cacheHit*100)
	}
	out = append(out, fmt.Sprintf("  %-9s %s", "tokens", usage))
	cost := llm.EstimateCost(m.modelName, m.tokensIn, m.tokensOut, m.tokensCached)
	costStr := llm.FormatCost(cost)
	if m.costSavings > 0 && m.savingsPct >= 5 {
		costStr += fmt.Sprintf(" (saved %s / %.0f%%)", llm.FormatCost(m.costSavings), m.savingsPct)
	}
	out = append(out, fmt.Sprintf("  %-9s %s", "cost", costStr))
	if m.eng != nil {
		out = append(out, fmt.Sprintf("  %-9s %d core + %d mcp", "tools", len(coreToolNames(m)), m.mcpTools))
		out = append(out, fmt.Sprintf("  %-9s %d/%d servers connected · %d skills", "env", m.mcpUp, m.mcpTotal, m.skillCnt))
	}
	yolo := "off"
	if sess, ok := m.mgr.GetSession(m.sessionID); ok && sess.AutoApprove {
		yolo = "on"
	}
	out = append(out, fmt.Sprintf("  %-9s %s", "yolo", yolo))
	if m.eng != nil {
		out = append(out, fmt.Sprintf("  %-9s %s", "mode", m.eng.PermissionModeFor(m.sessionID)))
	}
	return out, nil
}

// actionContext renders a breakdown of the context window allocation and prefix cache alignment,
// inspired by san's /context visual breakdown.
func actionContext(m *Model) ([]string, tea.Cmd) {
	out := []string{headerStyle.Render("context window & prompt cache allocation")}
	window := llm.ContextWindowFor(m.modelName)
	if window <= 0 {
		window = 200000 // default fallback
	}

	modelLabel := m.modelLabel()
	out = append(out, fmt.Sprintf("  %-14s %s", "model", toolStyle.Render(modelLabel)))

	// Context Window & Budget
	var pct float64
	if m.contextTokens > 0 {
		pct = float64(m.contextTokens) / float64(window) * 100
		if pct > 100 {
			pct = 100
		}
	}

	// Visual stacked bar (36 cells)
	const barWidth = 36
	fillCells := int((pct/100)*float64(barWidth) + 0.5)
	if fillCells > barWidth {
		fillCells = barWidth
	}
	emptyCells := barWidth - fillCells

	var fillStyle lipgloss.Style
	switch {
	case pct >= 80:
		fillStyle = ctxCritStyle
	case pct >= 50:
		fillStyle = ctxWarnStyle
	default:
		fillStyle = ctxHealthyStyle
	}

	barStr := fillStyle.Render(strings.Repeat("█", fillCells)) + statusStyle.Render(strings.Repeat("░", emptyCells))
	out = append(out, fmt.Sprintf("  [%s] %.1f%% (%s / %s)", barStr, pct, formatTokens(int64(m.contextTokens)), formatTokens(int64(window))))
	out = append(out, "")

	// Breakdown sections
	out = append(out, toolNameStyle.Render("  PROMPT CACHE PREFIX (shared across turns)"))
	out = append(out, fmt.Sprintf("    %-20s %s", "System Prompt", statusStyle.Render("identity, developer instructions, conventions")))
	toolsCount := len(coreToolNames(m))
	out = append(out, fmt.Sprintf("    %-20s %d core tools registered (sorted schemas)", "Core Tools", toolsCount))
	if m.mcpTools > 0 {
		out = append(out, fmt.Sprintf("    %-20s %d tools across %d/%d servers", "MCP Tools", m.mcpTools, m.mcpUp, m.mcpTotal))
	}
	out = append(out, "")

	out = append(out, brandStyle.Render("  DYNAMIC CONVERSATION (grows per turn)"))
	if m.skillCnt > 0 {
		out = append(out, fmt.Sprintf("    %-20s %d skills available on-demand", "Skills", m.skillCnt))
	}
	msgCount := 0
	if m.mgr != nil {
		if sess, _ := m.mgr.GetSession(m.sessionID); sess != nil {
			msgCount = len(sess.Messages)
		}
	}
	out = append(out, fmt.Sprintf("    %-20s %d messages in transcript", "Messages", msgCount))
	if m.contextTokens > 0 {
		out = append(out, fmt.Sprintf("    %-20s ~%s tokens", "Last Turn Volume", formatTokens(int64(m.contextTokens))))
	}
	if m.cacheHit > 0 {
		out = append(out, fmt.Sprintf("    %-20s %s", "Prefix Hit Rate", cacheGreenStyle.Render(fmt.Sprintf("%.1f%%", m.cacheHit*100))))
	}
	out = append(out, "")
	out = append(out, renderTelemetrySummaryLines(m.telemetry)...)

	// Compaction thresholds / watermarks note
	out = append(out, statusStyle.Render("  Watermarks: Tier 1 Snip (truncate oversized tool logs) · Tier 2 Prune (clear older thinking) · Tier 3 Compact (summary)"))
	return out, nil
}

// renderTelemetrySummaryLines renders the compact TelemetrySummary digest shown
// by /context: the fast-vs-reasoning tier mix, cumulative prefix cache busts,
// and the HTTP 400 count. It stays silent until the session has completed at
// least one turn so early sessions keep /context focused on allocation only.
func renderTelemetrySummaryLines(t agent.TelemetrySnapshot) []string {
	if t.Turns == 0 {
		return nil
	}
	out := []string{toolNameStyle.Render("  TELEMETRY SUMMARY (session accumulated)")}

	tier := fmt.Sprintf("fast %d vs reasoning %d", t.FastTurns, t.ReasoningTurns)
	if t.Escalations > 0 {
		tier += fmt.Sprintf(" (%d escalated)", t.Escalations)
	}
	out = append(out, fmt.Sprintf("    %-20s %s across %d turn(s)", "Tier Mix", tier, t.Turns))

	bustStyle := cacheGreenStyle
	bustLabel := "clean"
	if t.CacheBusts > 0 {
		bustStyle = cacheGoldStyle
		bustLabel = "busted"
	}
	out = append(out, fmt.Sprintf("    %-20s %s on %d turn(s) · %s", "Cache Busts",
		bustStyle.Render(fmt.Sprintf("%d", t.CacheBusts)), t.BustyTurns, bustLabel))

	if t.HTTP400Count > 0 {
		out = append(out, fmt.Sprintf("    %-20s %s", "HTTP 400",
			errorStyle.Render(fmt.Sprintf("%d (tool-loop invariant violated)", t.HTTP400Count))))
	} else {
		out = append(out, fmt.Sprintf("    %-20s %s", "HTTP 400",
			toolDotOKStyle.Render("0 · tool-loop invariant held")))
	}
	out = append(out, "")
	return out
}

// actionCost renders session token metrics and estimated cost breakdown with cache economics.
func actionCost(m *Model) ([]string, tea.Cmd) {
	out := []string{headerStyle.Render("session cost & tokens")}
	out = append(out, fmt.Sprintf("  %-14s %s", "model", toolStyle.Render(m.modelLabel())))
	out = append(out, fmt.Sprintf("  %-14s %s tokens", "prompt total", formatTokens(int64(m.tokensIn))))
	if m.tokensCached > 0 {
		out = append(out, fmt.Sprintf("    ├ %-10s %s tokens (cache read discount applied)", "cached", formatTokens(int64(m.tokensCached))))
		out = append(out, fmt.Sprintf("    └ %-10s %s tokens (standard rate)", "uncached", formatTokens(int64(m.tokensMiss))))
	}
	if m.cacheHit > 0 {
		pct := m.cacheHit * 100
		var rating string
		var style lipgloss.Style
		switch {
		case pct >= 95:
			rating = "hot · optimal cache hits"
			style = cacheGreenStyle
		case pct >= 75:
			rating = "warm · good prefix reuse"
			style = cacheGoldStyle
		default:
			rating = "cold · low prefix alignment"
			style = cacheDimStyle
		}
		out = append(out, fmt.Sprintf("  %-14s %s (%s)", "cache hit rate", style.Render(fmt.Sprintf("%.1f%%", pct)), rating))
	}
	out = append(out, fmt.Sprintf("  %-14s %s tokens", "completion", formatTokens(int64(m.tokensOut))))
	if m.contextTokens > 0 {
		window := llm.ContextWindowFor(m.modelName)
		if window > 0 {
			pct := float64(m.contextTokens) / float64(window) * 100
			out = append(out, fmt.Sprintf("  %-14s %s / %s tokens (%.0f%% fill)", "context (last)",
				formatTokens(int64(m.contextTokens)), formatTokens(int64(window)), pct))
		} else {
			out = append(out, fmt.Sprintf("  %-14s %s tokens (last turn)", "context (last)", formatTokens(int64(m.contextTokens))))
		}
	}
	netCost := llm.EstimateCost(m.modelName, m.tokensIn, m.tokensOut, m.tokensCached)
	grossCost := llm.EstimateCost(m.modelName, m.tokensIn, m.tokensOut, 0)
	out = append(out, fmt.Sprintf("  %-14s %s", "net cost", brandStyle.Render(llm.FormatCost(netCost))))
	if m.costSavings > 0 {
		out = append(out, fmt.Sprintf("  %-14s %s (gross without cache: %s)", "cache savings",
			toolDotOKStyle.Render(fmt.Sprintf("%s (%.1f%% saved)", llm.FormatCost(m.costSavings), m.savingsPct)),
			statusStyle.Render(llm.FormatCost(grossCost))))
	}
	out = append(out, renderTelemetryLines(m.telemetry)...)
	return out, nil
}

// renderTelemetryLines formats the per-session tiering / KV-cache / latency
// telemetry block shown by /cost. It returns nothing until the session has
// completed at least one turn, so early sessions stay uncluttered.
func renderTelemetryLines(t agent.TelemetrySnapshot) []string {
	if t.Turns == 0 {
		return nil
	}
	out := []string{"", headerStyle.Render("routing & cache telemetry")}

	tier := fmt.Sprintf("fast %d · reasoning %d", t.FastTurns, t.ReasoningTurns)
	if t.Escalations > 0 {
		tier += fmt.Sprintf(" · %d escalated", t.Escalations)
	}
	out = append(out, fmt.Sprintf("  %-14s %s across %d turn(s)", "tier mix", tier, t.Turns))

	if t.HasLast && t.Last.Tier != "" {
		effort := t.Last.Effort
		if effort == "" {
			effort = "provider default"
		}
		out = append(out, fmt.Sprintf("  %-14s %s · effort %s", "last turn", t.Last.Tier, effort))
	}

	bustStyle := cacheGreenStyle
	if t.CacheBusts > 0 {
		bustStyle = cacheGoldStyle
	}
	out = append(out, fmt.Sprintf("  %-14s %s across %d turn(s)", "prefix busts",
		bustStyle.Render(fmt.Sprintf("%d", t.CacheBusts)), t.BustyTurns))

	latency := ""
	if t.TTFTAvgMs > 0 {
		latency = fmt.Sprintf("ttft avg %.0fms · max %.0fms", t.TTFTAvgMs, t.TTFTMaxMs)
	} else {
		latency = "ttft n/a (no streamed token)"
	}
	if t.TurnAvgMs > 0 {
		latency += fmt.Sprintf(" · turn avg %.0fms", t.TurnAvgMs)
	}
	out = append(out, fmt.Sprintf("  %-14s %s", "latency", latency))

	if t.HTTP400Count > 0 {
		out = append(out, fmt.Sprintf("  %-14s %s", "http 400",
			errorStyle.Render(fmt.Sprintf("%d (tool-loop invariant violated)", t.HTTP400Count))))
	} else {
		out = append(out, fmt.Sprintf("  %-14s %s", "http 400",
			toolDotOKStyle.Render("0 · tool-loop invariant held")))
	}
	return out
}

// actionDiff shows uncommitted git modifications in the active workspace.
func actionDiff(m *Model) ([]string, tea.Cmd) {
	if m.eng == nil || m.eng.Workspace() == "" {
		return []string{statusStyle.Render("no workspace attached")}, nil
	}
	ws := m.eng.Workspace()
	cmd := exec.Command("git", "status", "--short")
	cmd.Dir = ws
	output, err := cmd.Output()
	if err != nil {
		return []string{errorStyle.Render("git status: " + err.Error())}, nil
	}
	outText := strings.TrimSpace(string(output))
	if outText == "" {
		return []string{toolDotOKStyle.Render("✓ working tree clean — no uncommitted changes")}, nil
	}
	lines := []string{headerStyle.Render("workspace changes (" + m.workspaceLabel() + "):")}
	for _, l := range strings.Split(outText, "\n") {
		lines = append(lines, "  "+l)
	}
	return lines, nil
}

// actionTools lists the registered tools: core set first, then MCP tools
// grouped by server.
func actionTools(m *Model) ([]string, tea.Cmd) {
	if m.eng == nil {
		return []string{headerStyle.Render("tools"), statusStyle.Render("  no engine attached")}, nil
	}
	core := coreToolNames(m)

	byServer := map[string][]string{}
	var servers []string
	for _, t := range m.eng.MCP().ListConnectedTools() {
		if _, seen := byServer[t.ServerName]; !seen {
			servers = append(servers, t.ServerName)
		}
		byServer[t.ServerName] = append(byServer[t.ServerName], t.Name)
	}
	sort.Strings(servers)
	total := 0
	for _, s := range servers {
		total += len(byServer[s])
	}

	out := []string{headerStyle.Render("tools")}
	if len(servers) == 0 {
		out = append(out, fmt.Sprintf("  core (%d)", len(core)))
	} else {
		out = append(out, fmt.Sprintf("  core (%d) · mcp (%d across %d servers)", len(core), total, len(servers)))
	}
	out = append(out, statusStyle.Render("    "+wrapNames(core, m.width, 4)))

	for _, s := range servers {
		out = append(out, fmt.Sprintf("  %s (%d)", mcpStyle.Render(s), len(byServer[s])))
		out = append(out, statusStyle.Render("    "+wrapNames(byServer[s], m.width, 4)))
	}
	return out, nil
}

// coreToolNames lists non-MCP tool names from the registry, sorted.
func coreToolNames(m *Model) []string {
	if m == nil || m.eng == nil || m.eng.Tools() == nil {
		return nil
	}
	var names []string
	for _, def := range m.eng.Tools().Definitions() {
		if strings.HasPrefix(def.Function.Name, "mcp__") {
			continue
		}
		names = append(names, def.Function.Name)
	}
	sort.Strings(names)
	return names
}

// wrapNames renders names joined by " · ", hard-wrapped at the given width
// with indent spaces on continuation lines.
func wrapNames(names []string, width, indentSpaces int) string {
	if len(names) == 0 {
		return "(none)"
	}
	var b strings.Builder
	col := 0
	for i, n := range names {
		item := n
		if i > 0 {
			item = " · " + n
		}
		if col > 0 && col+len([]rune(item)) > width-8 {
			b.WriteString("\n" + strings.Repeat(" ", indentSpaces))
			item = n
			col = 0
		}
		b.WriteString(item)
		col += len([]rune(item))
	}
	return b.String()
}

// actionProvider opens the interactive provider manager (/provider), or handles
// /provider add | enable <id> | disable <id> | fetch <id>.
func actionProvider(m *Model) ([]string, tea.Cmd) {
	if m.eng == nil || m.eng.LLM() == nil {
		return []string{headerStyle.Render("providers"), statusStyle.Render("  no engine attached")}, nil
	}
	args := m.slashArgs()
	if len(args) == 0 {
		m.openProviderWizard()
		return nil, nil
	}
	switch strings.ToLower(args[0]) {
	case "add":
		m.openProviderWizard()
		m.providerWiz.mode = provModeType
		return nil, nil
	case "enable", "disable":
		if len(args) < 2 {
			return []string{errorStyle.Render("usage: /provider " + args[0] + " <id>")}, nil
		}
		enable := strings.ToLower(args[0]) == "enable"
		p, err := m.eng.LLM().SetProviderEnabled(args[1], enable)
		if err != nil {
			return []string{errorStyle.Render("error: " + err.Error())}, nil
		}
		return []string{toolDotOKStyle.Render(fmt.Sprintf("✓ provider %s (%s) enabled=%v", p.Name, p.ID, p.Enabled))}, nil
	case "fetch":
		if len(args) < 2 {
			return []string{errorStyle.Render("usage: /provider fetch <id>")}, nil
		}
		id := args[1]
		return []string{statusStyle.Render("fetching latest models for " + id + "…")}, m.fetchProviderModelsCmd(id, "", "", "", false)
	case "key":
		if len(args) < 2 {
			return []string{errorStyle.Render("usage: /provider key <id> [new_api_key]")}, nil
		}
		id := args[1]
		if len(args) == 2 {
			m.openProviderWizard()
			m.providerWiz.editingID = id
			m.providerWiz.editingName = id
			m.providerWiz.keyInput = ""
			m.providerWiz.mode = provModeEditKey
			return nil, nil
		}
		if err := m.eng.LLM().UpdateProviderKey(id, args[2]); err != nil {
			return []string{errorStyle.Render("error: " + err.Error())}, nil
		}
		return []string{toolDotOKStyle.Render("✓ updated API key for " + id)}, nil
	default:
		m.openProviderWizard()
		return nil, nil
	}
}

func actionAPIKey(m *Model) ([]string, tea.Cmd) {
	if m.eng == nil || m.eng.LLM() == nil {
		return []string{headerStyle.Render("apikey"), statusStyle.Render("  no engine attached")}, nil
	}
	args := m.slashArgs()
	cfg := m.eng.LLM().GetConfig()
	if len(args) == 0 {
		m.openProviderWizard()
		if cfg.ProviderID != "" {
			m.providerWiz.editingID = cfg.ProviderID
			m.providerWiz.editingName = cfg.ProviderID
			m.providerWiz.keyInput = ""
			m.providerWiz.mode = provModeEditKey
		}
		return nil, nil
	}
	if cfg.ProviderID == "" {
		return []string{errorStyle.Render("no active provider selected; use /provider")}, nil
	}
	if err := m.eng.LLM().UpdateProviderKey(cfg.ProviderID, args[0]); err != nil {
		return []string{errorStyle.Render("error: " + err.Error())}, nil
	}
	return []string{toolDotOKStyle.Render("✓ updated API key for " + cfg.ProviderID)}, nil
}

// actionConfig imports providers/models (and optionally MCP servers) from the
// native configuration of another agent (/config import [codex|opencode|claude|agy|all]).
func actionConfig(m *Model) ([]string, tea.Cmd) {
	args := m.slashArgs()
	if len(args) == 0 || args[0] != "import" {
		return []string{statusStyle.Render("usage: /config import [codex|opencode|claude|agy|all]")}, nil
	}
	if m.eng == nil || m.eng.LLM() == nil {
		return []string{errorStyle.Render("no engine attached")}, nil
	}
	userHome, _ := os.UserHomeDir()
	targets := []string{agentconfig.TargetCodex, agentconfig.TargetOpenCode, agentconfig.TargetClaude, agentconfig.TargetAGY}
	if len(args) > 1 {
		t := strings.ToLower(strings.TrimSpace(args[1]))
		if t == "antigravity" {
			t = agentconfig.TargetAGY
		}
		if t != "all" {
			switch t {
			case agentconfig.TargetCodex, agentconfig.TargetOpenCode, agentconfig.TargetClaude, agentconfig.TargetAGY:
				targets = []string{t}
			default:
				return []string{errorStyle.Render("unknown target " + args[1] + " — use codex|opencode|claude|agy|all")}, nil
			}
		}
	}

	out := []string{headerStyle.Render("config import")}
	imported, skipped := 0, 0
	importedIDs := []string{}
	for _, t := range targets {
		cfg, notes, err := agentconfig.ParseTarget(t, userHome)
		if err != nil {
			out = append(out, statusStyle.Render("  • "+t+": "+err.Error()))
			continue
		}
		profiles := m.eng.LLM().GetProviderProfiles()
		existing := map[string]bool{}
		for _, p := range profiles {
			existing[p.ID] = true
		}
		for id, p := range cfg.Providers {
			if existing[id] {
				skipped++
				continue
			}
			key := p.APIKey
			if key == "" && p.APIKeyEnv != "" {
				key = os.Getenv(p.APIKeyEnv)
			}
			apiType := "openai"
			if p.Protocol == agentconfig.ProtocolAnthropicMessages {
				apiType = "anthropic"
			}
			prof := llm.ProviderProfile{
				ID:      id,
				Name:    p.Name,
				APIType: apiType,
				APIKey:  key,
				BaseURL: p.BaseURL,
				Enabled: key != "",
			}
			for _, mdl := range cfg.Models {
				if mdl.Provider == id {
					prof.AvailableModels = append(prof.AvailableModels, mdl.ID)
				}
			}
			prof.SelectedModels = prof.AvailableModels
			if _, err := m.eng.LLM().UpsertProviderProfile(prof); err != nil {
				out = append(out, errorStyle.Render("  ✗ "+t+"/"+id+": "+err.Error()))
				continue
			}
			imported++
			importedIDs = append(importedIDs, t+"/"+id)
		}
		for _, n := range notes {
			out = append(out, statusStyle.Render("  • "+t+": "+n))
		}
	}
	if imported == 0 && skipped == 0 {
		out = append(out, statusStyle.Render("  no providers found in codex/opencode/claude/agy configs"))
	} else {
		if imported > 0 {
			out = append(out, toolDotOKStyle.Render(fmt.Sprintf("  ✓ imported %d provider(s): %s", imported, strings.Join(importedIDs, ", "))))
		}
		if skipped > 0 {
			out = append(out, statusStyle.Render(fmt.Sprintf("  • skipped %d existing provider(s)", skipped)))
		}
	}
	return out, nil
}

// actionSkills opens the interactive skills browser/installer (/skills),
// installs from URL/path (/skills install <src>), or shows one skill (/skills <name>).
func actionSkills(m *Model) ([]string, tea.Cmd) {
	args := m.slashArgs()
	if len(args) == 0 {
		if m.eng != nil {
			m.openSkillsWizard()
			return nil, nil
		}
		return skillLines(m, ""), nil
	}
	if strings.ToLower(args[0]) == "import" {
		srcFilter := "all"
		if len(args) > 1 {
			srcFilter = strings.ToLower(strings.TrimSpace(args[1]))
		}
		return m.importExternalSkills(srcFilter), nil
	}
	if strings.ToLower(args[0]) == "install" {
		if len(args) < 2 {
			m.openSkillsWizard()
			m.skillsWiz.mode = skillModeInstall
			return nil, nil
		}
		src := strings.Join(args[1:], " ")
		scope := "workspace"
		if m.eng == nil || m.eng.Workspace() == "" {
			scope = "global"
		}
		m.openSkillsWizard()
		m.skillsWiz.mode = skillModeInstall
		m.skillsWiz.sourceIn = src
		m.skillsWiz.busy = true
		m.skillsWiz.statusMsg = "installing skill…"
		return []string{statusStyle.Render("installing skill from " + src + "…")}, m.installSkillCmd(src, scope)
	}
	return skillLines(m, args[0]), nil
}

// skillLines renders the /skills listing or one skill's detail. arg selects
// a single skill by name.
func skillLines(m *Model, arg string) []string {
	out := []string{headerStyle.Render("skills")}
	if m.eng == nil {
		return append(out, statusStyle.Render("  no engine attached"))
	}
	list := m.eng.Skills()
	if len(list) == 0 {
		return append(out, statusStyle.Render("  none discovered (workspace .claude/skills, ~/.rakit/skills, plugins)"))
	}
	if arg != "" {
		for _, s := range list {
			if s.Name == arg {
				out = append(out,
					fmt.Sprintf("  %s  (%s)", toolStyle.Render(s.Name), s.Scope),
					statusStyle.Render("    path  "+s.Path),
				)
				if s.Description != "" {
					out = append(out, statusStyle.Render("    desc  "+truncate(oneLine(s.Description), 100)))
				}
				if len(s.Scripts) > 0 {
					out = append(out, statusStyle.Render("    scripts  "+strings.Join(s.Scripts, ", ")))
				}
				return out
			}
		}
		return append(out, errorStyle.Render("skill not found: "+arg))
	}
	// Adaptive name column: wide enough for the longest name (capped).
	nameW := 0
	for _, s := range list {
		if l := len([]rune(s.Name)); l > nameW && l <= 28 {
			nameW = l
		}
	}
	// Keep the whole row inside the transcript width so soft wrap never
	// leaves a one-character sliver row below the fold.
	descBudget := m.width - nameW - 10
	if descBudget < 16 {
		descBudget = 16
	}
	for _, s := range list {
		out = append(out, fmt.Sprintf("  ● %s  %s",
			toolStyle.Render(padRight(s.Name, nameW)), statusStyle.Render(truncate(oneLine(s.Description), descBudget))))
	}
	return out
}

// actionMCP opens the interactive MCP manager (/mcp), or applies subcommands:
// /mcp add [<cli|json>], /mcp on|off <name>, /mcp reconnect, /mcp list.
func actionMCP(m *Model) ([]string, tea.Cmd) {
	if m.eng == nil {
		return []string{headerStyle.Render("mcp"), statusStyle.Render("  no engine attached")}, nil
	}
	args := m.slashArgs()
	if len(args) == 0 {
		m.openMCPWizard()
		return m.mcpTable(), nil
	}
	switch {
	case args[0] == "list":
		return m.mcpTable(), nil
	case args[0] == "add":
		if len(args) == 1 {
			m.openMCPWizard()
			m.mcpWiz.mode = mcpModeInput
			return nil, nil
		}
		raw := strings.Join(args[1:], " ")
		parsed, err := mcp.ParseMCPInput(raw)
		if err != nil {
			return []string{errorStyle.Render("parse MCP failed: " + err.Error())}, nil
		}
		m.openMCPWizard()
		m.mcpWiz.parsed = parsed
		m.mcpWiz.mode = mcpModePreview
		return nil, nil
	case args[0] == "import":
		if m.eng.MCP() == nil {
			return []string{errorStyle.Render("MCP manager unavailable")}, nil
		}
		src := mcp.SourceAll
		if len(args) > 1 {
			switch strings.ToLower(strings.TrimSpace(args[1])) {
			case "claude":
				src = mcp.SourceClaude
			case "opencode":
				src = mcp.SourceOpenCode
			case "codex":
				src = mcp.SourceCodex
			case "agy", "antigravity":
				src = mcp.SourceAGY
			case "all":
				src = mcp.SourceAll
			default:
				return []string{errorStyle.Render("unknown source " + args[1] + " — use claude|opencode|codex|agy|all")}, nil
			}
		}
		rep, err := m.eng.MCP().ImportFromExternalAgents(src, "", m.eng.Workspace())
		if err != nil {
			return []string{errorStyle.Render("import MCP failed: " + err.Error())}, nil
		}
		out := []string{headerStyle.Render("mcp import (" + string(src) + ")")}
		if len(rep.Imported) == 0 && len(rep.Skipped) == 0 {
			return append(out, statusStyle.Render("  no external MCP servers found in Claude Code / OpenCode / Codex / AGY CLI")), nil
		}
		if len(rep.Imported) > 0 {
			out = append(out, toolDotOKStyle.Render(fmt.Sprintf("  ✓ imported %d: %s", len(rep.Imported), strings.Join(rep.Imported, ", "))))
		}
		if len(rep.Skipped) > 0 {
			out = append(out, statusStyle.Render(fmt.Sprintf("  • skipped %d duplicate(s): %s", len(rep.Skipped), strings.Join(rep.Skipped, ", "))))
		}
		if len(rep.Imported) > 0 {
			return out, m.mcpReconnectCmd()
		}
		return out, nil
	case args[0] == "auth":
		if len(args) < 2 {
			return []string{errorStyle.Render("usage: /mcp auth <server_name>")}, nil
		}
		name := args[1]
		return []string{statusStyle.Render("opening browser for " + name + " OAuth 2.1 login…")}, m.authMCPServerCmd(name)
	case len(args) >= 1 && args[0] == "reconnect":
		return []string{statusStyle.Render("reconnecting mcp servers…")}, m.mcpReconnectCmd()
	case len(args) >= 2 && (args[0] == "on" || args[0] == "off"):
		return m.mcpToggle(args[0] == "on", args[1])
	}
	return m.mcpTable(), nil
}

// slashArgs returns the argument words of the slash input that triggered the
// current action (the input is reset by the time actions run, so callers
// pass it through handleSlashInput; the picker path is unaffected).
func (m *Model) slashArgs() []string {
	return m.pendingSlashArgs
}

// mcpTable renders server rows with status dots, type, and tool counts.
func (m *Model) mcpTable() []string {
	out := []string{headerStyle.Render("mcp servers")}
	servers := m.eng.MCPStatus()
	if len(servers) == 0 {
		return append(out,
			statusStyle.Render("  none configured"),
			statusStyle.Render("  add one under "+m.eng.Home()+"/mcp_servers.json, then /mcp reconnect"),
		)
	}
	for _, s := range servers {
		mark, style := "●", toolDotOKStyle
		detail := fmt.Sprintf("%d tools", s.ToolCount)
		switch {
		case s.Status == "error":
			mark, style = "✗", toolDotErrStyle
			detail = oneLine(truncate(s.LastError, 60))
		case s.Status != "connected":
			mark, style = "○", statusStyle
			detail = "disabled"
		}
		target := s.Command
		if s.Type == "remote" || s.URL != "" {
			target = s.URL
		}
		out = append(out, fmt.Sprintf("  %s %-18s %s",
			style.Render(mark), toolStyle.Render(s.Name), statusStyle.Render(detail)))
		if target != "" && s.Status != "error" {
			out = append(out, statusStyle.Render("    "+truncate(target, m.width-8)))
		}
	}
	out = append(out, statusStyle.Render("  /mcp reconnect · /mcp on|off <name>"))
	return out
}

// actionUsage renders global and per-session token usage aggregated by model and provider.
func actionUsage(m *Model) ([]string, tea.Cmd) {
	if m.eng == nil {
		return []string{headerStyle.Render("usage"), statusStyle.Render("  no engine attached")}, nil
	}
	filter := ""
	if args := m.slashArgs(); len(args) > 0 {
		filter = strings.ToLower(args[0])
	}

	summary := m.eng.UsageSummary()
	out := []string{headerStyle.Render("usage & token statistics")}

	// 1. Current session
	if filter == "" || filter == "session" || filter == "sessions" {
		window := llm.ContextWindowFor(m.modelName)
		ctxPct := 0.0
		if window > 0 && m.contextTokens > 0 {
			ctxPct = float64(m.contextTokens) / float64(window) * 100
		}
		out = append(out,
			"",
			brandStyle.Render("  Current Session"),
			fmt.Sprintf("    %-14s %s", statusStyle.Render("model"), m.modelLabel()),
			fmt.Sprintf("    %-14s %s in (%s cached) · %s out · %s ctx / %s (%.0f%%)",
				statusStyle.Render("tokens"),
				formatTokens(int64(m.tokensIn)),
				formatTokens(int64(m.tokensCached)),
				formatTokens(int64(m.tokensOut)),
				formatTokens(int64(m.contextTokens)),
				formatTokens(int64(window)),
				ctxPct,
			),
		)
		if m.estimatedCost > 0 {
			out = append(out, fmt.Sprintf("    %-14s %s", statusStyle.Render("cost"), llm.FormatCost(m.estimatedCost)))
		}
		if m.zaiQuota.Available {
			out = append(out, fmt.Sprintf("    %-14s %s (5h: %.0f%% · weekly: %.0f%%)",
				statusStyle.Render("z.ai quota"), m.zaiQuota.Level, m.zaiQuota.FiveHourPct, m.zaiQuota.WeeklyPct))
		}
	}

	// 2. Global totals
	if filter == "" || filter == "global" {
		if totals, ok := summary["totals"].(map[string]interface{}); ok {
			totTok := intVal(totals["total_tokens"])
			pTok := intVal(totals["prompt_tokens"])
			cTok := intVal(totals["completion_tokens"])
			cached := intVal(totals["cached_tokens"])
			sc := intVal(totals["session_count"])
			tc := intVal(totals["turn_count"])
			out = append(out,
				"",
				brandStyle.Render("  Global Totals"),
				fmt.Sprintf("    %-14s %d sessions · %d turns", statusStyle.Render("activity"), sc, tc),
				fmt.Sprintf("    %-14s %s total (%s in · %s cached · %s out)",
					statusStyle.Render("tokens"),
					formatTokens(int64(totTok)),
					formatTokens(int64(pTok)),
					formatTokens(int64(cached)),
					formatTokens(int64(cTok)),
				),
			)
		}
	}

	// 3. By Provider
	if filter == "" || filter == "provider" || filter == "providers" {
		if byProv, ok := summary["by_provider"].([]map[string]interface{}); ok && len(byProv) > 0 {
			sort.Slice(byProv, func(i, j int) bool {
				return intVal(byProv[i]["total_tokens"]) > intVal(byProv[j]["total_tokens"])
			})
			out = append(out, "", brandStyle.Render("  By Provider"))
			for _, p := range byProv {
				name, _ := p["provider"].(string)
				tot := intVal(p["total_tokens"])
				cached := intVal(p["cached_tokens"])
				sc := intVal(p["sessions"])
				out = append(out, fmt.Sprintf("    ● %-20s %8s total  (%s cached · %d sess)",
					toolStyle.Render(truncate(name, 20)),
					formatTokens(int64(tot)),
					formatTokens(int64(cached)),
					sc,
				))
			}
		}
	}

	// 4. By Model
	if filter == "" || filter == "model" || filter == "models" {
		if byMod, ok := summary["by_model"].([]map[string]interface{}); ok && len(byMod) > 0 {
			sort.Slice(byMod, func(i, j int) bool {
				return intVal(byMod[i]["total_tokens"]) > intVal(byMod[j]["total_tokens"])
			})
			out = append(out, "", brandStyle.Render("  By Model"))
			for _, mod := range byMod {
				name, _ := mod["model"].(string)
				prov, _ := mod["provider"].(string)
				tot := intVal(mod["total_tokens"])
				turns := intVal(mod["turns"])
				sc := intVal(mod["sessions"])
				out = append(out, fmt.Sprintf("    ⬡ %-26s %8s total  (%d turns · %d sess · %s)",
					toolNameStyle.Render(truncate(name, 26)),
					formatTokens(int64(tot)),
					turns,
					sc,
					statusStyle.Render(prov),
				))
			}
		}
	}

	// 5. Per-session breakdown (top 8 most active)
	if filter == "" || filter == "session" || filter == "sessions" {
		if bySess, ok := summary["by_session"].([]map[string]interface{}); ok && len(bySess) > 0 {
			sort.Slice(bySess, func(i, j int) bool {
				return intVal(bySess[i]["total_tokens"]) > intVal(bySess[j]["total_tokens"])
			})
			limit := len(bySess)
			if limit > 8 && filter == "" {
				limit = 8
			}
			out = append(out, "", brandStyle.Render("  Per Session"))
			for _, s := range bySess[:limit] {
				id, _ := s["id"].(string)
				name, _ := s["name"].(string)
				if name == "" {
					name = truncate(id, 14)
				}
				mod, _ := s["model"].(string)
				tot := intVal(s["total_tokens"])
				turns := intVal(s["turns"])
				mark := "  "
				if id == m.sessionID {
					mark = "❯ "
				}
				out = append(out, fmt.Sprintf("    %s%-18s %8s total  (%d turns · %s)",
					mark,
					truncate(name, 18),
					formatTokens(int64(tot)),
					turns,
					statusStyle.Render(truncate(mod, 24)),
				))
			}
		}
	}

	return out, nil
}

func intVal(v interface{}) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	default:
		return 0
	}
}

// mcpToggle enables or disables one server and reconnects in the background.
func (m *Model) mcpToggle(enable bool, name string) ([]string, tea.Cmd) {
	for _, s := range m.eng.MCPStatus() {
		if s.Name != name {
			continue
		}
		if s.Enabled == enable {
			state := "disabled"
			if enable {
				state = "enabled"
			}
			return []string{statusStyle.Render(fmt.Sprintf("%s is already %s", name, state))}, nil
		}
		s.Enabled = enable
		// Don't persist a stale connection status across the toggle; the
		// reconnect below refreshes it for enabled servers.
		s.Status = ""
		if !enable {
			s.Status = "disabled"
		}
		s.ToolCount = 0
		if _, err := m.eng.MCP().SaveServer(s); err != nil {
			return []string{errorStyle.Render("failed: " + err.Error())}, nil
		}
		verb := "disabled"
		if enable {
			verb = "enabled"
		}
		return []string{statusStyle.Render(name + " " + verb + " — reconnecting…")}, m.mcpReconnectCmd()
	}
	return []string{errorStyle.Render("no mcp server named " + name)}, nil
}

// mcpReconnectCmd reconnects every configured server off the UI goroutine
// and reports the resulting table via noticeMsg.
func (m *Model) mcpReconnectCmd() tea.Cmd {
	eng := m.eng
	return func() tea.Msg {
		eng.MCP().DisconnectAll()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := eng.MCP().ConnectAll(ctx); err != nil {
			return noticeMsg{lines: []string{errorStyle.Render("mcp reconnect: " + err.Error())}}
		}
		eng.RegisterMCPTools()
		var lines []string
		up := 0
		servers := eng.MCPStatus()
		for _, s := range servers {
			switch s.Status {
			case "connected":
				up++
				lines = append(lines, toolDotOKStyle.Render(fmt.Sprintf("  ● %s — %d tools", s.Name, s.ToolCount)))
			case "error":
				lines = append(lines, toolDotErrStyle.Render("  ✗ "+s.Name+" — "+oneLine(truncate(s.LastError, 64))))
			default:
				lines = append(lines, statusStyle.Render("  ○ "+s.Name+" — disabled"))
			}
		}
		head := fmt.Sprintf("mcp reconnect: %d/%d servers connected", up, len(servers))
		return noticeMsg{lines: append([]string{headerStyle.Render(head)}, lines...)}
	}
}

// actionCompact compacts the session history in the background.
func actionCompact(m *Model) ([]string, tea.Cmd) {
	if m.mgr == nil {
		return []string{errorStyle.Render("no engine attached")}, nil
	}
	if m.busy {
		return []string{errorStyle.Render("finish the current turn first")}, nil
	}
	eng, sid := m.eng, m.sessionID
	return []string{statusStyle.Render("compacting session history…")}, func() tea.Msg {
		if err := eng.Compact(sid); err != nil {
			return noticeMsg{lines: []string{errorStyle.Render("compact failed: " + err.Error())}}
		}
		return noticeMsg{lines: []string{toolDotOKStyle.Render("✓ history compacted — context freed")}}
	}
}

// actionEffort shows or sets the reasoning-effort hint.
func actionEffort(m *Model) ([]string, tea.Cmd) {
	args := m.slashArgs()
	// Validate before the engine guard so typos surface regardless.
	if len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "low", "medium", "high", "off", "none":
		default:
			return []string{errorStyle.Render("unknown effort " + args[0] + " — use low|medium|high|off")}, nil
		}
	}
	if m.eng == nil {
		return []string{errorStyle.Render("no engine attached")}, nil
	}
	if len(args) == 0 {
		if m.effortSet == "" {
			return []string{statusStyle.Render("effort: engine default — set with /effort low|medium|high|off")}, nil
		}
		return []string{statusStyle.Render("effort: " + m.effortSet)}, nil
	}
	value := strings.ToLower(args[0])
	switch value {
	case "low", "medium", "high":
	case "off", "none":
		value = "off"
	}
	m.eng.ReasoningEffort(value)
	if value == "off" {
		m.effortSet = ""
		return []string{statusStyle.Render("✓ reasoning effort off (provider default)")}, nil
	}
	m.effortSet = value
	return []string{toolDotOKStyle.Render("✓ reasoning effort → " + value)}, nil
}

// actionPet toggles or switches the animated TUI companion pet.
func actionPet(m *Model) ([]string, tea.Cmd) {
	args := m.slashArgs()
	if len(args) == 0 {
		m.petHidden = !m.petHidden
		if m.petHidden {
			return []string{statusStyle.Render("companion pet hidden (/pet on to restore)")}, nil
		}
		return []string{toolDotOKStyle.Render("✓ companion pet active (" + m.petSpeciesName() + ") " + m.renderMiniPet())}, nil
	}
	switch strings.ToLower(strings.TrimSpace(args[0])) {
	case "on", "show":
		m.petHidden = false
		return []string{toolDotOKStyle.Render("✓ companion pet active (" + m.petSpeciesName() + ") " + m.renderMiniPet())}, nil
	case "off", "hide":
		m.petHidden = true
		return []string{statusStyle.Render("companion pet hidden")}, nil
	case "cat", "fox", "bot":
		m.petHidden = false
		m.petSpecies = strings.ToLower(strings.TrimSpace(args[0]))
		return []string{toolDotOKStyle.Render("✓ companion switched to " + m.petSpecies + " " + m.renderMiniPet())}, nil
	default:
		return []string{errorStyle.Render("unknown pet option " + args[0] + " — use cat|fox|bot|on|off")}, nil
	}
}

func actionCopy(m *Model) ([]string, tea.Cmd) {
	text, label := m.selectedOrLastText()
	if err := copyToClipboard(text); err != nil {
		return []string{errorStyle.Render("copy failed: " + err.Error())}, nil
	}
	return []string{toolDotOKStyle.Render("✓ copied " + label + " to clipboard")}, nil
}

func actionSelectMode(m *Model) ([]string, tea.Cmd) {
	m.mouseSelectMode = !m.mouseSelectMode
	if m.mouseSelectMode {
		m.status = "select mode ON (drag to copy · F3 scroll)"
		return []string{toolDotOKStyle.Render("✓ terminal drag-select ON (drag text & Cmd+C to copy; press F3 or /select to restore wheel scroll)")}, nil
	}
	m.status = "ready"
	return []string{statusStyle.Render("✓ mouse wheel scroll restored")}, nil
}

func actionAttach(m *Model) ([]string, tea.Cmd) {
	args := m.slashArgs()
	if len(args) == 0 {
		return []string{errorStyle.Render("usage: /attach <image-or-file-path> (or drag & drop directly into the input)")}, nil
	}
	raw := strings.Join(args, " ")
	imgs, files := extractDroppedPaths(raw)
	if len(imgs) == 0 && len(files) == 0 {
		return []string{errorStyle.Render("file not found: " + raw)}, nil
	}
	for _, img := range imgs {
		m.addImageAttachment(img)
	}
	if len(files) > 0 {
		for _, f := range files {
			m.textarea.InsertString("@" + f + " ")
		}
	}
	m.syncLayout()
	return []string{toolDotOKStyle.Render(fmt.Sprintf("✓ attached %d image(s), %d file(s)", len(imgs), len(files)))}, nil
}

// actionNew starts a brand new conversation session, resetting the transcript
// and generating a fresh session ID in the engine.
func actionNew(m *Model) ([]string, tea.Cmd) {
	if m.mgr != nil {
		if m.busy {
			m.mgr.StopTurn(m.sessionID)
		}
		if m.eng != nil {
			sess, err := m.mgr.CreateSession("New session", agent.RoleCoding, m.eng.Workspace())
			if err != nil {
				return []string{errorStyle.Render("Failed to create new session: " + err.Error())}, nil
			}
			m.switchSession(sess.ID)
			return nil, nil
		}
	}
	m.closeStream()
	m.transcript = nil
	m.toolLines = map[string]int{}
	m.cur = streamBlocks{reasoning: -1, text: -1}
	m.streamOpen = false
	m.busy = false
	m.cancelRequested = false
	m.status = "ready"
	m.tokensIn = 0
	m.tokensOut = 0
	m.estimatedCost = 0
	m.contextTokens = 0
	m.appendSessionHeader()
	m.refreshViewport()
	return nil, nil
}

// actionClear resets the transcript; session history on disk is kept.
func actionClear(m *Model) ([]string, tea.Cmd) {
	m.transcript = nil
	m.toolLines = map[string]int{}
	m.cur = streamBlocks{reasoning: -1, text: -1}
	m.streamOpen = false
	m.appendSessionHeader()
	return nil, nil
}

// actionQuit requests program exit.
func actionQuit(m *Model) ([]string, tea.Cmd) {
	m.quitRequested = true
	return nil, nil
}

// menuMaxRows caps the slash menu height; the list windows around the
// selection so a long registry stays inside the footer.
const menuMaxRows = 8

// renderSlashMenu builds the popup rows above the input: a windowed list
// around the selection, plus the navigation hint.
func (m Model) renderSlashMenu() string {
	if !m.menuOpen || len(m.menuItems) == 0 {
		return ""
	}
	start := m.menuSelected - menuMaxRows/2
	if start < 0 {
		start = 0
	}
	end := start + menuMaxRows
	if end > len(m.menuItems) {
		end = len(m.menuItems)
		start = end - menuMaxRows
		if start < 0 {
			start = 0
		}
	}

	var rows []string
	for i := start; i < end; i++ {
		item := m.menuItems[i]
		cursor, style := "  ", menuRowStyle
		if i == m.menuSelected {
			cursor, style = "❯ ", menuRowSelectedStyle
		}
		rows = append(rows, style.Render(cursor+padRight(item.text, 11)+item.desc))
	}
	hint := fmt.Sprintf("  ↑/↓ navigate · enter select · tab complete · esc close  %d/%d",
		m.menuSelected+1, len(m.menuItems))
	rows = append(rows, statusStyle.Render(hint))
	return menuStyle.Render(strings.Join(rows, "\n"))
}

func padRight(s string, n int) string {
	for len(s) < n {
		s += " "
	}
	return s
}

func truncate(s string, n int) string {
	runes := []rune(s)
	if len(runes) > n {
		return string(runes[:n]) + "…"
	}
	return s
}

func (m *Model) importExternalSkills(source string) []string {
	if m.eng == nil {
		return []string{errorStyle.Render("no engine attached")}
	}
	userHome, _ := os.UserHomeDir()
	ws := m.eng.Workspace()
	var dirs []string
	if source == "" || source == "all" || source == "claude" {
		dirs = append(dirs, filepath.Join(userHome, ".claude", "skills"))
		if ws != "" {
			dirs = append(dirs, filepath.Join(ws, ".claude", "skills"))
		}
	}
	if source == "" || source == "all" || source == "opencode" {
		dirs = append(dirs, filepath.Join(userHome, ".config", "opencode", "skills"), filepath.Join(userHome, ".opencode", "skills"))
		if ws != "" {
			dirs = append(dirs, filepath.Join(ws, ".opencode", "skills"))
		}
	}
	if source == "" || source == "all" || source == "codex" {
		dirs = append(dirs, filepath.Join(userHome, ".codex", "skills"))
		if ws != "" {
			dirs = append(dirs, filepath.Join(ws, ".codex", "skills"))
		}
	}

	dstRoot := filepath.Join(m.eng.Home(), "skills")
	_ = os.MkdirAll(dstRoot, 0o755)
	existing := map[string]bool{}
	for _, s := range m.eng.Skills() {
		existing[strings.ToLower(strings.TrimSpace(s.Name))] = true
	}
	if entries, err := os.ReadDir(dstRoot); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				existing[strings.ToLower(e.Name())] = true
			}
		}
	}

	var imported, skipped []string
	for _, srcDir := range dirs {
		entries, err := os.ReadDir(srcDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			name := e.Name()
			skillMD := filepath.Join(srcDir, name, "SKILL.md")
			if _, err := os.Stat(skillMD); err != nil {
				continue
			}
			key := strings.ToLower(name)
			if existing[key] {
				skipped = append(skipped, name)
				continue
			}
			if err := copySkillTree(filepath.Join(srcDir, name), filepath.Join(dstRoot, name)); err != nil {
				continue
			}
			existing[key] = true
			imported = append(imported, name)
		}
	}

	out := []string{headerStyle.Render("skills import (" + source + ")")}
	if len(imported) == 0 && len(skipped) == 0 {
		return append(out, statusStyle.Render("  no external skills found in Claude Code / OpenCode / Codex"))
	}
	if len(imported) > 0 {
		m.refreshEnvCache()
		out = append(out, toolDotOKStyle.Render(fmt.Sprintf("  ✓ imported %d: %s", len(imported), strings.Join(imported, ", "))))
	}
	if len(skipped) > 0 {
		out = append(out, statusStyle.Render(fmt.Sprintf("  • skipped %d duplicate(s): %s", len(skipped), strings.Join(skipped, ", "))))
	}
	return out
}

func copySkillTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
}
