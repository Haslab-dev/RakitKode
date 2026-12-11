package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Haslab-dev/RakitKode/brain"
	"github.com/Haslab-dev/RakitKode/checkpoint"
	"github.com/Haslab-dev/RakitKode/decisions"
	"github.com/Haslab-dev/RakitKode/events"
	"github.com/Haslab-dev/RakitKode/hooks"
	"github.com/Haslab-dev/RakitKode/llm"
	"github.com/Haslab-dev/RakitKode/mcp"
	"github.com/Haslab-dev/RakitKode/memory"
	"github.com/Haslab-dev/RakitKode/permission"
	"github.com/Haslab-dev/RakitKode/plugins"
	"github.com/Haslab-dev/RakitKode/sandbox"
	"github.com/Haslab-dev/RakitKode/skills"
	"github.com/Haslab-dev/RakitKode/tools"
	"github.com/Haslab-dev/RakitKode/worktree"
	"github.com/google/uuid"
)

type RoleFilter string

const (
	RoleOrchestrator RoleFilter = "orchestrator"
	RoleCoding       RoleFilter = "coding"
	RolePlanning     RoleFilter = "planning"
	RoleResearch     RoleFilter = "research"
	RoleReviewer     RoleFilter = "reviewer"
	RoleTesting      RoleFilter = "testing"
	RoleCustom       RoleFilter = "custom"
)

type TaskStatus string

const (
	TaskPending    TaskStatus = "pending"
	TaskInProgress TaskStatus = "in_progress"
	TaskCompleted  TaskStatus = "completed"
)

type TaskItem struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Status     TaskStatus `json:"status,omitempty"`
	ActiveForm string     `json:"active_form,omitempty"`
	Completed  bool       `json:"completed"`
}

// SessionProgress is durable, compact execution state (goal, done, todos) —
// injected into the system prompt each iteration so the model always knows its
// current objective instead of inferring it from a long transcript.
type SessionProgress struct {
	CurrentGoal    string   `json:"current_goal,omitempty"`
	CompletedSteps []string `json:"completed_steps,omitempty"`
	ActiveTodos    []string `json:"active_todos,omitempty"`
}

type SessionState string

const (
	StateIdle          SessionState = "idle"
	StateThinking      SessionState = "thinking"
	StateExecuting     SessionState = "executing"
	StateAwaiting      SessionState = "awaiting_approval"
	StateAwaitingInput SessionState = "awaiting_input"
	// StateUnavailable marks a sub-agent whose turn could not run because its
	// model or provider is unusable (unknown model, bad key, no route). It is
	// a failure, never a completion.
	StateUnavailable SessionState = "unavailable"
)

// IsProviderUnavailableError reports whether err means the model/provider
// itself is unusable, as opposed to the task failing on its own merits.
func IsProviderUnavailableError(err string) bool {
	e := strings.ToLower(err)
	if e == "" {
		return false
	}
	switch {
	case strings.Contains(e, "status 401"), strings.Contains(e, "status 403"),
		strings.Contains(e, "authentication_error"), strings.Contains(e, "invalid api key"),
		strings.Contains(e, "invalid anthropic api key"), strings.Contains(e, "insufficient_quota"),
		// Billing exhaustion is as fatal to a sub-agent as a bad key: the
		// provider refused the request outright, so no work was done.
		strings.Contains(e, "insufficient_balance"), strings.Contains(e, "status 402"), strings.Contains(e, "billing"),
		strings.Contains(e, "no provider configured"), strings.Contains(e, "no llm provider"),
		strings.Contains(e, "model not found"), strings.Contains(e, "unknown model"),
		strings.Contains(e, `"code":"1211"`), strings.Contains(e, "code 1211"),
		strings.Contains(e, "model_not_found"), strings.Contains(e, "does not exist"),
		strings.Contains(e, "is not available"), strings.Contains(e, "not supported for model"),
		strings.Contains(e, "status 404"):
		return true
	}
	return false
}

type Session struct {
	ID         string       `json:"id"`
	Name       string       `json:"name"`
	RoleFilter RoleFilter   `json:"role_filter"`
	State      SessionState `json:"state"`
	// TurnError holds the provider/model error of a turn that ended in
	// StateUnavailable, so waiters can explain why the sub-agent did no work.
	TurnError       string          `json:"turn_error,omitempty"`
	Folder          string          `json:"folder"`
	ProjectName     string          `json:"project_name,omitempty"`
	Model           string          `json:"model,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	AllowBash       bool            `json:"allow_bash,omitempty"`
	ReadOnly        bool            `json:"read_only,omitempty"`
	Tools           []string        `json:"tools,omitempty"`
	MCPServers      []string        `json:"mcp_servers,omitempty"`
	Skills          []string        `json:"skills,omitempty"`
	ParentSessionID string          `json:"parent_session_id,omitempty"`
	SubagentIDs     []string        `json:"subagent_ids,omitempty"`
	WorktreePath    string          `json:"worktree_path,omitempty"`
	WorktreeBranch  string          `json:"worktree_branch,omitempty"`
	Messages        []AgentMessage  `json:"messages"`
	Tasks           []TaskItem      `json:"tasks"`
	Progress        SessionProgress `json:"progress,omitempty"`
	Goal            *GoalState      `json:"goal,omitempty"`
	// MaxSteps bounds the reasoning steps (LLM calls) per turn.
	// 0 uses DefaultMaxReasoningSteps (or unbounded if Goal/Long Horizon is active);
	// -1 or RAKIT_MAX_STEPS=0 means explicitly unlimited (matching Claude Code & Codex).
	MaxSteps    int            `json:"max_steps,omitempty"`
	TokenUsage  llm.TokenStats `json:"token_usage"`
	AutoApprove bool           `json:"auto_approve"`
	// PermissionMode overrides the workspace mode for this session
	// (plan|build|edit|yolo|auto). Empty falls back to the settings file.
	PermissionMode string `json:"permission_mode,omitempty"`
	// Interrupted marks a turn recovered from the journal after a crash/quit.
	Interrupted bool `json:"interrupted,omitempty"`
	// SessionAllow holds "always allow" rules added during this session.
	SessionAllow          []permission.Rule    `json:"permission_allow,omitempty"`
	PendingTools          []ContentBlock       `json:"pending_tools,omitempty"`
	PendingQuestions      []tools.AskQuestion  `json:"pending_questions,omitempty"`
	Dialect               string               `json:"dialect,omitempty"` // "" = native tool calling, "xml" = in-band
	PinnedTools           []llm.ToolDefinition `json:"-"`                 // sticky per-session tools for KV-cache prefix stability
	PinnedTier            string               `json:"-"`
	LastPrefixFingerprint string               `json:"-"`
	// ContextTokens is the provider-reported prompt size of the last request
	// (real context window usage; 0 until the first model call of a session).
	ContextTokens int `json:"contextTokens,omitempty"`
	// CacheHitRate is the session-average prompt-cache hit rate:
	// (cumulative cached tokens) / (cumulative prompt tokens), combining
	// Anthropic-style CachedTokens and DeepSeek-style PromptCacheHitTokens.
	CacheHitRate float64 `json:"cacheHitRate,omitempty"`
	// EstimatedCost is the cumulative estimated cost in USD for the session.
	EstimatedCost float64   `json:"estimated_cost,omitempty"`
	SystemPrompt  string    `json:"system_prompt,omitempty"`
	CustomPrompt  string    `json:"custom_prompt,omitempty"`
	CustomRules   string    `json:"custom_rules,omitempty"`
	CreatedAt     time.Time `json:"created_at,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
	// Telemetry aggregates per-turn tiering, KV-cache and latency metrics.
	// In-memory only: it is rebuilt as turns run, so it is never persisted.
	Telemetry *TelemetrySummary `json:"-"`
}

type Manager struct {
	mu              sync.RWMutex
	sessions        map[string]*Session
	definitions     map[string]AgentDefinition
	llmClient       *llm.LLMClient
	toolReg         *tools.Registry
	skillMgr        *skills.Manager
	pluginMgr       *plugins.Manager
	memoryMgr       *memory.Manager
	brainMgr        *brain.Brain
	mcpMgr          *mcp.Manager
	termMgr         ShellManager
	jevRouter       *decisions.Router
	decAdapter      *decisions.FileAdapter
	routingGoals    map[string]string                  // session id → last routed prompt (feedback)
	usedToolsTurn   map[string][]string                // session id → tools executed this turn
	shells          map[string]string                  // agent session id → persistent shell id
	fileStates      map[string]*tools.FileStateTracker // session id → read-state tracker
	bus             *events.Bus
	cancelFuncs     map[string]context.CancelFunc
	stepCancelFuncs map[string]context.CancelFunc // session id -> active step cancel func for mid-turn steering preemption
	runningTurns    map[string]bool
	loopDetectors   map[string]*LoopDetector
	// turnTelemetry holds in-flight turn accumulators so finishTurn can fold a
	// turn's metrics into the session *before* the session flips to idle.
	// Without this, a consumer polling on idle (the TUI's /cost) could read
	// telemetry that had not been recorded yet.
	turnTelemetry   map[string]*turnTelemetryAccumulator
	thrashMu        sync.Mutex
	thrashStates    map[string]*thrashState // session id -> thrash-alarm state
	steerChannels   map[string]chan string  // session id -> channel for mid-turn user steering prompts
	subagentNotesMu sync.Mutex
	subagentNotes   map[string][]SubagentNotification // parent session id → queued subagent notifications
	schedulesMu     sync.Mutex
	schedules       map[string]*AgentSchedule
	storePath       string
	permSettings    permission.Settings
	hookRunner      *hooks.Runner

	// Sub-agent pool controls & orchestration configuration (defaults: 4 concurrent, depth 3).
	semMu            sync.Mutex
	semInUse         int
	semMax           int
	semNotify        chan struct{}
	maxSubagentDepth int
	toolBudget       int // per-turn budget points; <=0 = unlimited
	orchConfig       OrchestrationConfig

	// defaultFolder is the workspace root the app is currently serving.
	// Sessions created without an explicit folder are scoped to it — never to
	// the process working directory, which is "/" for a Finder-launched app.
	defaultFolder atomic.Value // string

	// memoryWorkspace tracks the workspace the memory manager is currently
	// scoped to, so SetWorkspace (which reloads from disk) runs only when the
	// session's folder actually changes.
	memoryWorkspace atomic.Value // string

	// Coalesced persistence — a turn can do dozens of tool calls; rewriting
	// the whole sessions JSON on every one is wasteful.
	persistMu    sync.Mutex
	persistTimer *time.Timer
	persistDirty bool
}

type SubagentNotification struct {
	ID        string
	Name      string
	Role      string
	Output    string
	Completed time.Time
	// Status is "completed" or "unavailable"; Error holds the provider error
	// for the latter so the UI can show why instead of a success notice.
	Status string
	Error  string
}

type AgentSchedule struct {
	ID        string        `json:"id"`
	SessionID string        `json:"session_id"`
	Prompt    string        `json:"prompt"`
	TaskID    string        `json:"task_id,omitempty"`
	Duration  time.Duration `json:"duration,omitempty"`
	CronExpr  string        `json:"cron_expr,omitempty"`
	CreatedAt time.Time     `json:"created_at"`
	NextRun   time.Time     `json:"next_run"`
	Active    bool          `json:"active"`
	armed     bool
	cancel    context.CancelFunc
}

func (s *AgentSchedule) ToSnapshot() map[string]any {
	return map[string]any{
		"id":               s.ID,
		"session_id":       s.SessionID,
		"prompt":           s.Prompt,
		"task_id":          s.TaskID,
		"duration_seconds": int(s.Duration.Seconds()),
		"cron_expression":  s.CronExpr,
		"created_at":       s.CreatedAt.Format(time.RFC3339),
		"next_run":         s.NextRun.Format(time.RFC3339),
		"active":           s.Active,
	}
}

// ShellSession is the minimal handle the engine needs from a created shell.
type ShellSession interface{ GetID() string }

// ShellManager is the persistent-shell provider used for bash sessions.
// The desktop app supplies its PTY terminal manager; nil makes shell tools
// fall back to one-shot subprocesses.
type ShellManager interface {
	CreateShell(name, folder string) (ShellSession, error)
	Write(id string, data []byte) (int, error)
	Resize(id string, rows, cols uint16) error
	Exec(id, command string, timeout time.Duration) (string, int, error)
	ExecContext(ctx context.Context, id, command string, timeout time.Duration) (string, int, error)
}

// ManagerOptions composes an agent Manager. It is the stable constructor
// surface (CONTRACT.md): new harness capabilities land as new optional
// fields, so hosts that construct with options never break.
type ManagerOptions struct {
	// LLMClient, ToolRegistry, Skills, Plugins and MCP are required; hosts
	// typically build them via the engine facade, which handles defaults.
	LLMClient    *llm.LLMClient
	ToolRegistry *tools.Registry
	Skills       *skills.Manager
	Plugins      *plugins.Manager
	MCP          *mcp.Manager

	// Shell optionally supplies persistent PTY shells; nil makes shell tools
	// fall back to one-shot subprocesses.
	Shell ShellManager
	// Bus is the shared event bus the Manager publishes agent:* events on.
	Bus *events.Bus
	// DataDir roots session persistence (agent_sessions.json) and the
	// default memory manager.
	DataDir string
	// Memory optionally overrides the default memory manager (which is
	// rooted at DataDir).
	Memory *memory.Manager
	// Brain optionally attaches the living-memory store (facts, notes,
	// digests). nil (the default) disables brain tools and injection; hosts
	// construct it with brain.Open(workspace) and can share one instance
	// across sessions of the same project.
	Brain *brain.Brain
	// Permissions optionally seeds the permission pipeline (mode + rules).
	Permissions permission.Settings
	// Hooks optionally supplies a lifecycle hook runner. nil disables hooks.
	Hooks *hooks.Runner
	// Workspace is the project root used for hook execution and checkpoints.
	// Empty falls back to SetDefaultFolder.
	Workspace string
	// MaxSubagents caps concurrent child agents (default 4; env
	// RAKIT_MAX_SUBAGENTS).
	MaxSubagents int
	// MaxSubagentDepth caps delegation depth (default 3; env
	// RAKIT_MAX_SUBAGENT_DEPTH).
	MaxSubagentDepth int
	// ToolBudget is the per-turn tool budget in points (cheap=1, medium=3,
	// high=10) surfaced to the model as steering guidance. A value <= 0
	// disables budgeting entirely (unlimited) so long-horizon tasks are
	// never cut off mid-verify loop. Defaults to unlimited when unset;
	// hosts can opt back into budgeting by setting a positive value (env
	// RAKIT_TOOL_BUDGET also respected when the option is absent).
	ToolBudget int
}

// NewManagerWithOptions builds the Manager from explicit options. See
// ManagerOptions for the field contract.
func NewManagerWithOptions(opts ManagerOptions) *Manager {
	dataDir := opts.DataDir
	storePath := filepath.Join(dataDir, "agent_sessions.json")
	defaultMemory := memory.New(dataDir)
	defaultMemory.SetGlobalDir(dataDir)
	memoryMgr := defaultMemory
	if opts.Memory != nil {
		memoryMgr = opts.Memory
	}

	router := decisions.NewRouter("", dataDir)
	router.EnableFeedback(dataDir) // routing feedback JSONL for RL-style retraining
	decPath := ""
	if dataDir != "" {
		decPath = filepath.Join(dataDir, "decisions.json")
	}
	decAdapter := decisions.NewFileAdapter(decPath, router)

	m := &Manager{
		sessions:         make(map[string]*Session),
		definitions:      make(map[string]AgentDefinition),
		routingGoals:     make(map[string]string),
		usedToolsTurn:    make(map[string][]string),
		llmClient:        opts.LLMClient,
		toolReg:          opts.ToolRegistry,
		skillMgr:         opts.Skills,
		pluginMgr:        opts.Plugins,
		memoryMgr:        memoryMgr,
		brainMgr:         opts.Brain,
		mcpMgr:           opts.MCP,
		termMgr:          opts.Shell,
		jevRouter:        router,
		decAdapter:       decAdapter,
		shells:           make(map[string]string),
		bus:              opts.Bus,
		cancelFuncs:      make(map[string]context.CancelFunc),
		stepCancelFuncs:  make(map[string]context.CancelFunc),
		runningTurns:     make(map[string]bool),
		loopDetectors:    make(map[string]*LoopDetector),
		turnTelemetry:    make(map[string]*turnTelemetryAccumulator),
		thrashStates:     make(map[string]*thrashState),
		steerChannels:    make(map[string]chan string),
		subagentNotes:    make(map[string][]SubagentNotification),
		schedules:        make(map[string]*AgentSchedule),
		storePath:        storePath,
		permSettings:     opts.Permissions,
		hookRunner:       opts.Hooks,
		maxSubagentDepth: opts.MaxSubagentDepth,
		toolBudget:       opts.ToolBudget,
	}
	if m.maxSubagentDepth <= 0 {
		m.maxSubagentDepth = envInt("RAKIT_MAX_SUBAGENT_DEPTH", 3)
	}
	if m.toolBudget == 0 {
		m.toolBudget = envInt("RAKIT_TOOL_BUDGET", 0) // 0 = unlimited by default
	}
	maxSubs := opts.MaxSubagents
	if maxSubs <= 0 {
		maxSubs = envInt("RAKIT_MAX_SUBAGENTS", 4)
	}
	m.semMax = maxSubs
	m.semNotify = make(chan struct{})
	m.orchConfig = DefaultOrchestrationConfig()
	if opts.Workspace != "" {
		m.defaultFolder.Store(opts.Workspace)
	}
	m.loadSessions()
	m.loadDefinitions()
	m.loadOrchestrationConfig()
	m.syncPlugins("")
	if m.mcpMgr != nil && m.toolReg != nil {
		if len(m.mcpMgr.ListConnectedTools()) > 0 {
			m.syncMCPTools(context.Background())
		} else if len(m.mcpMgr.ListServers()) > 0 {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
				defer cancel()
				m.syncMCPTools(ctx)
			}()
		}
	}

	// Stream background-task lifecycle (bash run_in_background) to the UI and
	// queue completion notifications for the owning session's next model step.
	m.toolReg.SetTaskUpdateHandler(func(task *tools.BackgroundTask) {
		data := map[string]interface{}{
			"id":          task.ID,
			"task_id":     task.ID,
			"command":     task.Command,
			"cwd":         task.Cwd,
			"status":      string(task.Status),
			"session_id":  task.SessionID,
			"started_at":  task.StartedAt.Format(time.RFC3339),
			"output_tail": task.OutputTail,
			"output_file": task.OutputFile,
		}
		if task.Status != tools.TaskRunning {
			data["exit_code"] = task.ExitCode
			if task.Finished != nil {
				data["finished_at"] = task.Finished.Format(time.RFC3339)
			}
		}
		m.emitAgentEvent(events.AgentTaskUpdate, task.SessionID, data)
	})

	m.toolReg.SetSessionFolderResolver(func(sessionID string) string {
		return m.getFolder(sessionID)
	})
	if dataDir != "" {
		m.toolReg.SetBackgroundStore(filepath.Join(dataDir, "background_tasks.json"))
	}
	m.loadSchedules()

	return m
}

// NewManager is the v0.1.x positional constructor.
//
// Deprecated: use NewManagerWithOptions; the positional signature is frozen
// and gains no new capabilities.
func NewManager(llmClient *llm.LLMClient, toolReg *tools.Registry, skillMgr *skills.Manager, pluginMgr *plugins.Manager, mcpMgr *mcp.Manager, termMgr ShellManager, bus *events.Bus, dataDir string) *Manager {
	return NewManagerWithOptions(ManagerOptions{
		LLMClient:    llmClient,
		ToolRegistry: toolReg,
		Skills:       skillMgr,
		Plugins:      pluginMgr,
		MCP:          mcpMgr,
		Shell:        termMgr,
		Bus:          bus,
		DataDir:      dataDir,
	})
}

func (m *Manager) SetJevRouter(r *decisions.Router) {
	m.mu.Lock()
	m.jevRouter = r
	if r != nil && m.decAdapter == nil {
		m.decAdapter = decisions.NewFileAdapter("", r)
	}
	m.mu.Unlock()
}

func (m *Manager) GetJevRouter() *decisions.Router {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.jevRouter
}

// SetDecisionAdapter configures the unified decisions file adapter.
func (m *Manager) SetDecisionAdapter(adapter *decisions.FileAdapter) {
	m.mu.Lock()
	m.decAdapter = adapter
	if adapter != nil {
		m.jevRouter = adapter.Router()
	}
	m.mu.Unlock()
}

// GetDecisionAdapter returns the configured decisions file adapter.
func (m *Manager) GetDecisionAdapter() *decisions.FileAdapter {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.decAdapter
}

// DecideSubagentRole evaluates a task prompt using Jev/Local to select the optimal sub-agent role.
func (m *Manager) DecideSubagentRole(task string) *decisions.RoleDecision {
	defs := m.ListAgentDefinitions()
	var roleIDs []string
	for _, d := range defs {
		roleIDs = append(roleIDs, d.ID, string(d.Role))
	}
	m.mu.RLock()
	router := m.jevRouter
	m.mu.RUnlock()
	if router == nil {
		return decisions.HeuristicRoleDecision(task, roleIDs)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	return router.DecideAgentRole(ctx, task, roleIDs)
}

// DecideSubagentForTask uses Jev/Local to select the ideal subagent definition for a task.
func (m *Manager) DecideSubagentForTask(task string) (AgentDefinition, *decisions.SubagentDecision) {
	defs := m.ListAgentDefinitions()
	var candidates []decisions.SubagentCandidate
	for _, d := range defs {
		// Never auto-delegate sub-tasks back to the top-level orchestrator persona.
		if d.Role == RoleOrchestrator || strings.EqualFold(d.ID, "orchestrator") {
			continue
		}
		candidates = append(candidates, decisions.SubagentCandidate{
			ID:          d.ID,
			Name:        d.Name,
			Role:        string(d.Role),
			Description: d.Description,
		})
	}

	m.mu.RLock()
	router := m.jevRouter
	m.mu.RUnlock()

	var dec *decisions.SubagentDecision
	if router != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		dec = router.DecideSubagent(ctx, task, candidates)
	} else {
		dec = decisions.HeuristicSubagentDecision(task, candidates)
	}

	if dec != nil {
		if def, ok := m.FindDefinition(dec.SelectedID); ok {
			return def, dec
		}
		if def, ok := m.FindDefinition(dec.Role); ok {
			return def, dec
		}
	}

	// Fallback to coding definition
	if def, ok := m.FindDefinition("coding"); ok {
		return def, dec
	}
	return AgentDefinition{
		ID:   "coding",
		Name: "Coding Agent",
		Role: RoleCoding,
	}, dec
}

func (m *Manager) SetMemoryManager(memMgr *memory.Manager) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.memoryMgr = memMgr
	// Force a re-scope on the next turn: the replacement manager may point at
	// a different workspace store than the one we cached.
	m.memoryWorkspace = atomic.Value{}
}

func (m *Manager) MemoryManager() *memory.Manager {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.memoryMgr
}

// SetPermissionSettings replaces the workspace permission settings.
func (m *Manager) SetPermissionSettings(s permission.Settings) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.permSettings = s
}

// SetHookRunner installs the lifecycle hook runner.
func (m *Manager) SetHookRunner(r *hooks.Runner) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hookRunner = r
}

// hooksSnapshot returns the current hook runner without holding the lock.
func (m *Manager) hooksSnapshot() *hooks.Runner {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.hookRunner
}

// hookRunnerLocked returns the hook runner for callers that already hold
// m.mu (hooksSnapshot would self-deadlock there).
func (m *Manager) hookRunnerLocked() *hooks.Runner {
	return m.hookRunner
}

// SetPermissionMode overrides the collaboration mode for one session.
func (m *Manager) SetPermissionMode(sessionID, mode string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		return fmt.Errorf("session %s not found", sessionID)
	}
	sess.PermissionMode = mode
	m.saveSessionLocked(sessionID)
	return nil
}

// SetMaxSteps overrides the maximum reasoning steps (LLM calls) for a session.
// 0 uses DefaultMaxReasoningSteps (or unbounded if Goal is active); -1 means unlimited.
func (m *Manager) SetMaxSteps(sessionID string, maxSteps int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		return fmt.Errorf("session %s not found", sessionID)
	}
	sess.MaxSteps = maxSteps
	m.saveSessionLocked(sessionID)
	return nil
}

// MaxStepsFor returns the configured max steps for a session.
func (m *Manager) MaxStepsFor(sessionID string) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if sess, ok := m.sessions[sessionID]; ok && sess.MaxSteps != 0 {
		return sess.MaxSteps
	}
	return DefaultMaxReasoningSteps
}

// PermissionModeFor returns the effective mode for a session.
func (m *Manager) PermissionModeFor(sessionID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		return string(m.effectiveMode(nil))
	}
	return string(m.effectiveMode(sess))
}

func (m *Manager) effectiveMode(sess *Session) permission.Mode {
	if sess != nil && sess.PermissionMode != "" {
		return permission.Mode(sess.PermissionMode)
	}
	if sess != nil && sess.AutoApprove {
		return permission.ModeYolo
	}
	if m.permSettings.Mode != "" {
		return m.permSettings.Mode
	}
	return permission.ModeBuild
}

func (m *Manager) permissionContext(sess *Session) permission.Context {
	mode := m.effectiveMode(sess)
	ctx := permission.Context{
		Mode:        mode,
		PlanEnabled: mode == permission.ModePlan,
		Rules:       m.permSettings.Permissions,
		Disallowed:  m.permSettings.DisallowedTools,
	}
	if sess != nil {
		ctx.SessionAllow = sess.SessionAllow
	}
	return ctx
}

// UndoLast restores the most recent checkpoint for a session.
func (m *Manager) UndoLast(sessionID string) error {
	folder := m.getFolder(sessionID)
	if folder == "" {
		return fmt.Errorf("session has no workspace folder")
	}
	home := filepath.Dir(m.storePath)
	cp := checkpoint.New(home, folder, sessionID)
	_, err := cp.RestoreLast()
	if err == nil {
		m.emitSessionUpdate(sessionID)
	}
	return err
}

// ResumeTurn re-enters an interrupted turn recovered from the journal.
func (m *Manager) ResumeTurn(sessionID string) error {
	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("session %s not found", sessionID)
	}
	if !sess.Interrupted && sess.State == StateIdle {
		m.mu.Unlock()
		return fmt.Errorf("session %s has no interrupted turn", sessionID)
	}
	sess.Interrupted = false
	if len(sess.PendingTools) > 0 {
		sess.State = StateAwaiting
	} else if len(sess.PendingQuestions) > 0 {
		sess.State = StateAwaitingInput
	} else {
		sess.State = StateIdle
	}
	m.mu.Unlock()

	if sess.State == StateAwaiting || sess.State == StateAwaitingInput {
		m.emitSessionUpdate(sessionID)
		return nil
	}
	go m.runAgentTurn(context.Background(), sessionID)
	m.emitAgentEvent(events.AgentTurnResumed, sessionID, map[string]interface{}{})
	return nil
}

// envInt reads a positive integer setting with a fallback.
func envInt(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

// acquireSubagentSlot blocks until a pool slot is free or the timeout expires.
func (m *Manager) acquireSubagentSlot(timeout time.Duration) bool {
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	for {
		m.semMu.Lock()
		limit := m.semMax
		if limit <= 0 || m.semInUse < limit {
			m.semInUse++
			m.semMu.Unlock()
			return true
		}
		ch := m.semNotify
		m.semMu.Unlock()

		if timeout <= 0 {
			return false
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		timer := time.NewTimer(remaining)
		if ch != nil {
			select {
			case <-ch:
				timer.Stop()
			case <-timer.C:
				return false
			}
		} else {
			<-timer.C
			return false
		}
	}
}

func (m *Manager) releaseSubagentSlot() {
	m.semMu.Lock()
	if m.semInUse > 0 {
		m.semInUse--
	}
	if m.semNotify != nil {
		close(m.semNotify)
	}
	m.semNotify = make(chan struct{})
	m.semMu.Unlock()
}

func (m *Manager) loadSessions() {
	m.mu.Lock()
	defer m.mu.Unlock()

	// restored collects ids of sessions revived from disk so SessionStart
	// hooks can fire for them after the load completes.
	var restored []string

	loadSessionFile := func(filePath string) {
		data, rerr := os.ReadFile(filePath)
		if rerr != nil {
			return
		}
		var s Session
		if json.Unmarshal(data, &s) != nil || s.ID == "" {
			return
		}
		stateChanged := s.State != StateIdle
		s.State = StateIdle
		// Sessions persisted before CreatedAt existed default to their
		// last update time so ordering stays stable across reloads.
		if s.CreatedAt.IsZero() {
			s.CreatedAt = s.UpdatedAt
		}
		// Rebuild the system prompt so sessions created before the
		// prompt overhaul pick up style guidance and custom content.
		if !strings.Contains(s.SystemPrompt, "Response style") {
			s.SystemPrompt = buildSystemPrompt(s.RoleFilter, s.CustomPrompt, s.CustomRules)
		}
		// A journal means the previous process died mid-turn. Restore the
		// interrupted state; tools are never re-executed automatically.
		if m.applyJournal(&s) {
			stateChanged = true
		}
		m.sessions[s.ID] = &s
		if stateChanged {
			m.saveSessionLocked(s.ID)
		}
		restored = append(restored, s.ID)
	}

	// Current layout: one file per session under sessions/ or sessions/[project-name]/
	// (lazy-loadable, crash-safe, never rewrites unrelated sessions).
	dir := filepath.Join(filepath.Dir(m.storePath), "sessions")
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) > 0 {
		for _, e := range entries {
			if e.IsDir() {
				subEntries, serr := os.ReadDir(filepath.Join(dir, e.Name()))
				if serr == nil {
					for _, se := range subEntries {
						if !se.IsDir() && strings.HasSuffix(se.Name(), ".json") && se.Name() != "info.json" {
							loadSessionFile(filepath.Join(dir, e.Name(), se.Name()))
						}
					}
				}
				continue
			}
			if !strings.HasSuffix(e.Name(), ".json") || e.Name() == "info.json" {
				continue
			}
			loadSessionFile(filepath.Join(dir, e.Name()))
		}
		_ = os.Remove(m.storePath) // legacy single-file store, if any
		m.fireSessionStartLocked(restored, "load")
		return
	}

	// Legacy single-file store → migrate to sessions/.
	data, err := os.ReadFile(m.storePath)
	if err != nil {
		return
	}
	var list []*Session
	if json.Unmarshal(data, &list) != nil {
		return
	}
	kept := 0
	for _, s := range list {
		if s == nil || s.ID == "" {
			continue
		}
		// Fresh data only: drop any session whose messages aren't
		// block-shaped (legacy flat-format history from before the
		// agent engine rewrite is stale and not migrated).
		if !messagesAreBlockShaped(s.Messages) {
			continue
		}
		s.State = StateIdle
		if s.CreatedAt.IsZero() {
			s.CreatedAt = s.UpdatedAt
		}
		if !strings.Contains(s.SystemPrompt, "Response style") {
			s.SystemPrompt = buildSystemPrompt(s.RoleFilter, s.CustomPrompt, s.CustomRules)
		}
		m.sessions[s.ID] = s
		restored = append(restored, s.ID)
		kept++
	}
	// If nothing survived the block-shape filter, start fresh: drop the old
	// store. Otherwise write per-session files and remove the legacy blob.
	if kept == 0 && len(list) > 0 {
		m.sessions = make(map[string]*Session)
	}
	if kept >= 0 {
		m.saveSessionsLocked()
	}
	m.fireSessionStartLocked(restored, "load")
}

// fireSessionStartLocked launches SessionStart hooks for the given session
// ids on background goroutines. Must be called with m.mu held (it reads the
// hook runner directly); hooks.Run executes without any Manager locks.
func (m *Manager) fireSessionStartLocked(ids []string, source string) {
	hr := m.hookRunnerLocked()
	if hr == nil || !hr.Has(hooks.SessionStart) {
		return
	}
	for _, id := range ids {
		go hr.Run(context.Background(), hooks.SessionStart, "", map[string]any{
			"session_id": id,
			"source":     source,
		})
	}
}

// messagesAreBlockShaped reports whether every message uses the block-based
// content model (each non-empty message has a content array of blocks).
func messagesAreBlockShaped(msgs []AgentMessage) bool {
	for _, msg := range msgs {
		if len(msg.Content) == 0 {
			return false
		}
	}
	return true
}

func (m *Manager) saveSessionLocked(id string) {
	if m.storePath == "" {
		return
	}
	s, ok := m.sessions[id]
	if !ok {
		return
	}
	dir := filepath.Join(filepath.Dir(m.storePath), "sessions")
	_ = os.MkdirAll(dir, 0755)
	data, err := json.MarshalIndent(s, "", "  ")
	if err == nil {
		_ = os.WriteFile(filepath.Join(dir, s.ID+".json"), data, 0644)
	}
}

func (m *Manager) saveSessionsLocked() {
	if m.storePath == "" {
		return
	}
	// Per-session files: each session is one small atomic write instead of a
	// giant rewritable JSON blob — lazy-loadable, crash-safe, easy to delete.
	dir := filepath.Join(filepath.Dir(m.storePath), "sessions")
	_ = os.MkdirAll(dir, 0755)
	for _, s := range m.sessions {
		data, err := json.MarshalIndent(s, "", "  ")
		if err == nil {
			_ = os.WriteFile(filepath.Join(dir, s.ID+".json"), data, 0644)
		}
	}
	// The legacy single-file store is superseded by sessions/.
	_ = os.Remove(m.storePath)
}

// scheduleSave coalesces session JSON writes. A turn can issue many tool
// calls; each would otherwise rewrite the whole sessions file. The write is
// deferred ~500ms and always flushed by finishTurn/Stop, so nothing is lost.
// Safe to call from anywhere (uses its own mutex, not m.mu).
func (m *Manager) scheduleSave() {
	m.persistMu.Lock()
	m.persistDirty = true
	if m.persistTimer != nil {
		m.persistTimer.Stop()
	}
	m.persistTimer = time.AfterFunc(persistDebounce, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.persistMu.Lock()
		dirty := m.persistDirty
		m.persistDirty = false
		m.persistMu.Unlock()
		if dirty {
			m.saveSessionsLocked()
		}
	})
	m.persistMu.Unlock()
}

// SetDefaultFolder sets the workspace root that sessions without an explicit
// folder are scoped to. Called by the app whenever a workspace is opened.
func (m *Manager) SetDefaultFolder(folder string) {
	m.defaultFolder.Store(folder)
}

// SetSessionModel pins the LLM model ("provider/model") for one session's
// subsequent turns without changing the engine-wide active profile. Hosts
// use it for per-session model switching (chat UIs, the rakit TUI).
func (m *Manager) SetSessionModel(sessionID, model string) error {
	model = strings.TrimSpace(model)
	if model == "" {
		return fmt.Errorf("empty model")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		return fmt.Errorf("no session %s", sessionID)
	}
	sess.Model = model
	sess.UpdatedAt = time.Now()
	m.scheduleSave()
	return nil
}

// SetSessionReasoningEffort pins the reasoning effort for one session's
// subsequent turns without mutating the shared LLMClient global state.
func (m *Manager) SetSessionReasoningEffort(sessionID, effort string) error {
	effort = strings.TrimSpace(effort)
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		return fmt.Errorf("no session %s", sessionID)
	}
	sess.ReasoningEffort = effort
	sess.UpdatedAt = time.Now()
	m.scheduleSave()
	return nil
}

// GetSessionTelemetry returns a snapshot of the session's turn telemetry.
func (m *Manager) GetSessionTelemetry(sessionID string) (TelemetrySnapshot, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sess, ok := m.sessions[sessionID]
	if !ok || sess.Telemetry == nil {
		return TelemetrySnapshot{EffortCounts: map[string]int{}, TierCounts: map[string]int{}}, false
	}
	return sess.Telemetry.Snapshot(), true
}

// resolveSessionFolder normalizes a requested folder to an absolute path.
// Empty requests fall back to the current workspace, then the home directory —
// never the process working directory (which is "/" for a launched app bundle).
func (m *Manager) resolveSessionFolder(folder string) string {
	if folder != "" {
		if abs, err := filepath.Abs(folder); err == nil {
			return abs
		}
		return folder
	}
	if def, ok := m.defaultFolder.Load().(string); ok && def != "" {
		return def
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return ""
}

func (m *Manager) findDefinitionLocked(roleOrID string) (AgentDefinition, bool) {
	if roleOrID == "" {
		return AgentDefinition{}, false
	}
	trimmed := strings.TrimSpace(roleOrID)
	lower := strings.ToLower(trimmed)
	if d, ok := m.definitions[trimmed]; ok {
		d.Builtin = isBuiltinAgentID(d.ID)
		return d, true
	}
	if d, ok := m.definitions[lower]; ok {
		d.Builtin = isBuiltinAgentID(d.ID)
		return d, true
	}
	for _, d := range m.definitions {
		if strings.ToLower(string(d.Role)) == lower || strings.EqualFold(d.Name, trimmed) {
			d.Builtin = isBuiltinAgentID(d.ID)
			return d, true
		}
	}
	aliased := normalizePersonaAlias(lower)
	if d, ok := m.definitions[aliased]; ok {
		d.Builtin = isBuiltinAgentID(d.ID)
		return d, true
	}
	for _, b := range builtinAgentDefs() {
		if b.ID == lower || b.ID == aliased || strings.ToLower(string(b.Role)) == lower || strings.EqualFold(b.Name, trimmed) {
			if userDef, ok := m.definitions[b.ID]; ok {
				userDef.Builtin = true
				return userDef, true
			}
			return b, true
		}
	}
	return AgentDefinition{}, false
}

func (m *Manager) CreateSession(name string, role RoleFilter, folder string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if role == "" {
		if m.orchConfig.DefaultRole != "" {
			role = m.orchConfig.DefaultRole
		} else if m.orchConfig.Enabled {
			role = RoleOrchestrator
		} else {
			role = RoleCoding
		}
	}

	id := uuid.New().String()
	if name == "" {
		name = fmt.Sprintf("%s Agent (%s)", getRoleTitle(role), time.Now().Format("15:04:05"))
	}

	// Normalize folder to an absolute path; when empty, fall back to the
	// current workspace so sessions are always linked to a project.
	projFolder := m.resolveSessionFolder(folder)

	now := time.Now()
	model := ""
	if m.llmClient != nil {
		model = m.llmClient.GetConfig().Model
	}

	customPrompt := ""
	customRules := ""
	allowBash := false
	readOnly := false

	// Check if a definition exists for this role or persona alias
	roleStr := string(role)
	var foundDef *AgentDefinition
	if d, ok := m.findDefinitionLocked(roleStr); ok {
		foundDef = &d
		if d.Role != "" {
			role = d.Role
		}
	}

	var toolsList []string
	var mcpServers []string
	var skillsList []string

	if foundDef != nil {
		if foundDef.Model != "" {
			model = foundDef.Model
		}
		customPrompt = foundDef.Prompt
		customRules = foundDef.Rules
		allowBash = foundDef.AllowBash
		readOnly = foundDef.ReadOnly
		toolsList = foundDef.Tools
		mcpServers = foundDef.MCPServers
		skillsList = foundDef.Skills
	} else {
		if role == RoleResearch || role == RoleReviewer {
			allowBash = true
			readOnly = true
		} else if role == RolePlanning {
			readOnly = true
		} else {
			allowBash = true
		}
	}

	sysPrompt := buildSystemPrompt(role, customPrompt, customRules)

	sess := &Session{
		ID:           id,
		Name:         name,
		RoleFilter:   role,
		Model:        model,
		AllowBash:    allowBash,
		ReadOnly:     readOnly,
		Tools:        toolsList,
		MCPServers:   mcpServers,
		Skills:       skillsList,
		State:        StateIdle,
		Folder:       projFolder,
		ProjectName:  filepath.Base(projFolder),
		Messages:     make([]AgentMessage, 0),
		Tasks:        make([]TaskItem, 0),
		SystemPrompt: sysPrompt,
		CustomPrompt: customPrompt,
		CustomRules:  customRules,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	// NOTE: the sandbox is provisioned lazily in buildProjectContext on the
	// first turn — NOT here. CreateSession also runs from tests, which would
	// otherwise scatter test sandboxes into the real ~/.forge/sandbox.

	m.sessions[id] = sess
	m.saveSessionsLocked()
	m.emitSessionUpdate(id)
	// SessionStart hooks run async so a slow hook script never delays session
	// creation (hooks.Run touches no Manager state).
	if hr := m.hookRunnerLocked(); hr != nil && hr.Has(hooks.SessionStart) {
		go hr.Run(context.Background(), hooks.SessionStart, "", map[string]any{
			"session_id": id,
			"source":     "create",
		})
	}
	return sess, nil
}

// UpdateSession updates editable agent session fields (name, role, custom
// prompt, custom rules). The system prompt is rebuilt to include custom content.
func (m *Manager) UpdateSession(id string, name string, role RoleFilter, customPrompt string, customRules string) (*Session, error) {
	m.mu.Lock()

	sess, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("session %s not found", id)
	}

	if name != "" {
		sess.Name = name
	}
	if role != "" {
		sess.RoleFilter = role
	}
	// Only overwrite custom prompt/rules when the caller supplies them; an
	// empty value means "leave unchanged" (e.g. a pure rename call).
	if customPrompt != "" {
		sess.CustomPrompt = customPrompt
	}
	if customRules != "" {
		sess.CustomRules = customRules
	}
	sess.SystemPrompt = buildSystemPrompt(sess.RoleFilter, sess.CustomPrompt, sess.CustomRules)
	sess.UpdatedAt = time.Now()
	m.saveSessionsLocked()
	m.mu.Unlock()

	m.emitSessionUpdate(id)
	return sess, nil
}

// SetDialect switches a session's tool-calling dialect. "" = native tool
// calling (default), "xml" = in-band XML tool calling (for providers without
// reliable native tools, e.g. some DeepSeek/GLM endpoints).
func (m *Manager) SetDialect(id string, dialect string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session %s not found", id)
	}
	if dialect != "" && dialect != "xml" {
		return fmt.Errorf("unsupported dialect %q (supported: xml)", dialect)
	}
	sess.Dialect = dialect
	sess.UpdatedAt = time.Now()
	m.saveSessionsLocked()
	return nil
}

// SetAutoApprove toggles "yolo" mode for a session: when enabled, mutating
// tool calls are approved automatically without pausing for user approval.
func (m *Manager) SetAutoApprove(id string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session %s not found", id)
	}
	sess.AutoApprove = enabled
	sess.UpdatedAt = time.Now()
	for _, subID := range sess.SubagentIDs {
		if sub, ok := m.sessions[subID]; ok {
			sub.AutoApprove = enabled
			sub.UpdatedAt = time.Now()
		}
	}
	m.saveSessionsLocked()
	return nil
}

func (m *Manager) GetSession(id string) (*Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sess, ok := m.sessions[id]
	return sess, ok
}

// SetSessionName sets a session's display name (the /name command).
func (m *Manager) SetSessionName(sessionID, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		return fmt.Errorf("session %s not found", sessionID)
	}
	sess.Name = strings.TrimSpace(name)
	sess.UpdatedAt = time.Now()
	m.saveSessionsLocked()
	return nil
}

func (m *Manager) ListSessions() []*Session {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	// Stable order by creation time then name — activity (UpdatedAt) must NOT
	// reorder panels, or the active panel visually jumps position while typing.
	sort.SliceStable(list, func(i, j int) bool {
		if !list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].CreatedAt.Before(list[j].CreatedAt)
		}
		return list[i].Name < list[j].Name
	})
	return list
}

// ListSessionsForFolder returns only the sessions linked to the given project
// folder (and subfolders). Sessions are project-scoped: opening a workspace
// shows only the agent sessions that belong to it, not every project's history.
func (m *Manager) ListSessionsForFolder(folder string) []*Session {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if folder == "" {
		return nil
	}
	abs, err := filepath.Abs(folder)
	if err != nil {
		abs = folder
	}
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		if s.Folder == "" {
			continue
		}
		sAbs, err := filepath.Abs(s.Folder)
		if err != nil {
			sAbs = s.Folder
		}
		// Match if the session folder is under the project folder (or equal).
		rel, err := filepath.Rel(abs, sAbs)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			list = append(list, s)
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		if !list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].CreatedAt.Before(list[j].CreatedAt)
		}
		return list[i].Name < list[j].Name
	})
	return list
}

func (m *Manager) DeleteSession(id string) {
	hr := m.hooksSnapshot()
	m.mu.Lock()
	if cancel, ok := m.cancelFuncs[id]; ok {
		cancel()
		delete(m.cancelFuncs, id)
	}
	if cancel, ok := m.stepCancelFuncs[id]; ok {
		cancel()
		delete(m.stepCancelFuncs, id)
	}
	delete(m.sessions, id)
	if m.storePath != "" {
		dir := filepath.Join(filepath.Dir(m.storePath), "sessions")
		_ = os.Remove(filepath.Join(dir, id+".json"))
	}
	m.mu.Unlock()
	m.emitSessionUpdate(id)
	if hr != nil && hr.Has(hooks.SessionEnd) {
		go hr.Run(context.Background(), hooks.SessionEnd, "", map[string]any{
			"session_id": id,
			"reason":     "delete",
		})
	}
}

// CompactSession compacts the conversation history of a session by summarizing
// earlier turns into a structured context summary and keeping the first prompt
// and recent turns, drastically reducing context window usage.
func (m *Manager) CompactSession(sessionID string) (*Session, error) {
	// PreCompact hooks run before the summarization, outside the session
	// lock. Exit code 2 / decision "block" cancels the compaction.
	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("session %s not found", sessionID)
	}
	if len(sess.Messages) <= 4 {
		m.mu.Unlock()
		return sess, nil
	}
	// m.mu is write-held here: read the runner directly — hooksSnapshot's
	// RLock would self-deadlock (RWMutex readers block behind this writer).
	hr := m.hookRunner
	preCompactMsgCount := len(sess.Messages)
	m.mu.Unlock()
	if hr != nil && hr.Has(hooks.PreCompact) {
		res := hr.Run(context.Background(), hooks.PreCompact, "", map[string]any{
			"session_id":    sessionID,
			"message_count": preCompactMsgCount,
		})
		if res.Blocked {
			return nil, fmt.Errorf("compaction blocked by hook: %s", res.Reason)
		}
	}

	m.mu.Lock()
	sess, ok = m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("session %s not found", sessionID)
	}

	// Keep the first message (initial prompt) and the last 3-4 messages
	keepTail := 4
	if len(sess.Messages) < keepTail+2 {
		keepTail = len(sess.Messages) - 2
	}
	recentMsgs := sess.Messages[len(sess.Messages)-keepTail:]
	firstMsg := sess.Messages[0]

	// Build context summary from the truncated messages
	summary := buildContextSummary(sess.Messages, recentMsgs)
	if summary == "" {
		summary = "<CONTEXT_SUMMARY>\nEarlier conversation turns were compacted to optimize context window usage.\n</CONTEXT_SUMMARY>"
	}

	summaryMsg := AgentMessage{
		ID:        fmt.Sprintf("compact-%d", time.Now().UnixMilli()),
		Role:      "assistant",
		Timestamp: time.Now(),
		Content: []ContentBlock{
			{
				Type: "text",
				Text: fmt.Sprintf("📦 **Session Compacted**\n\n%s", summary),
			},
		},
	}

	compactedMsgs := make([]AgentMessage, 0, 2+len(recentMsgs))
	compactedMsgs = append(compactedMsgs, firstMsg, summaryMsg)
	compactedMsgs = append(compactedMsgs, recentMsgs...)

	sess.Messages = compactedMsgs
	sess.UpdatedAt = time.Now()
	m.saveSessionLocked(sessionID)
	m.mu.Unlock()

	m.emitSessionUpdate(sessionID)
	return sess, nil
}

// SteerMessage queues an instruction and interrupts the in-flight step.
func (m *Manager) SteerMessage(sessionID string, instruction string) error {
	return m.SteerMessageWithMode(sessionID, instruction, true)
}

// SteerMessageQueued queues an instruction without interrupting the current
// model/tool step; the agent picks it up at the next loop boundary.
func (m *Manager) SteerMessageQueued(sessionID string, instruction string) error {
	return m.SteerMessageWithMode(sessionID, instruction, false)
}

// SteerMessageWithMode is the explicit steering API.
func (m *Manager) SteerMessageWithMode(sessionID string, instruction string, interrupt bool) error {
	trimmed := strings.TrimSpace(instruction)
	if trimmed == "" {
		return fmt.Errorf("empty steering instruction")
	}

	m.mu.Lock()
	_, ok := m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("session %s not found", sessionID)
	}
	steerCh, hasSteer := m.steerChannels[sessionID]
	running := m.runningTurns[sessionID]
	stepCancel := m.stepCancelFuncs[sessionID]
	shellID := m.shells[sessionID]
	m.mu.Unlock()

	if hasSteer && running {
		// 1. Enqueue steering instruction
		select {
		case steerCh <- trimmed:
		default:
			return fmt.Errorf("steering queue is full")
		}

		if interrupt {
			// 2. Immediately cancel in-flight step (LLM HTTP call or running tool)
			if stepCancel != nil {
				stepCancel()
			}
			// 3. If there is a persistent shell command executing, send Ctrl-C immediately
			if shellID != "" && m.termMgr != nil {
				_, _ = m.termMgr.Write(shellID, []byte("\x03\n"))
			}
		}
		return nil
	}

	// If the session is not actively in a reasoning turn, append as standard user message
	return m.SendMessage(context.Background(), sessionID, trimmed, nil)
}

func (m *Manager) SendMessage(ctx context.Context, sessionID string, userContent string, mentionedPaths []string) error {
	// UserPromptSubmit hooks may block or augment the prompt before it enters
	// the session. They run outside the session lock.
	if hr := m.hooksSnapshot(); hr != nil && hr.Has(hooks.UserPromptSubmit) {
		res := hr.Run(ctx, hooks.UserPromptSubmit, "", map[string]any{
			"session_id": sessionID,
			"prompt":     userContent,
		})
		if res.Blocked {
			return fmt.Errorf("prompt blocked by hook: %s", res.Reason)
		}
		if res.Output != "" {
			userContent += "\n\n" + res.Output
		}
	}

	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("session %s not found", sessionID)
	}

	// Prepare user text with mentioned paths context. Files are inlined
	// (capped) so the model sees their content; folders are listed.
	fullContent := userContent
	if ctxText := buildMentionContext(mentionedPaths); ctxText != "" {
		fullContent += "\n\n" + ctxText
	}

	// Skill invocation: detect a leading or mid-prompt `/skill:<name>` token and
	// inject the skill's SKILL.md body as a user message
	// parseSkillInvocation + buildSkillPromptMessage).
	messages := []AgentMessage{
		{
			ID:   uuid.New().String(),
			Role: "user",
			Content: []ContentBlock{
				{Type: "text", Text: fullContent},
			},
			Timestamp: time.Now(),
		},
	}
	// Attach multimodal image content blocks for vision-capable models
	for _, p := range mentionedPaths {
		ext := strings.ToLower(filepath.Ext(p))
		if ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp" || ext == ".gif" {
			imgBytes, err := os.ReadFile(p)
			if err == nil && len(imgBytes) > 0 && len(imgBytes) <= 4*1024*1024 {
				mime := "image/png"
				switch ext {
				case ".jpg", ".jpeg":
					mime = "image/jpeg"
				case ".webp":
					mime = "image/webp"
				case ".gif":
					mime = "image/gif"
				}
				b64 := base64.StdEncoding.EncodeToString(imgBytes)
				messages[0].Content = append(messages[0].Content, ContentBlock{
					Type: "image",
					Text: fmt.Sprintf("data:%s;base64,%s", mime, b64),
				})
			}
		}
	}
	// Slash mentions & commands: /goal, /plan, /plan-review, /security, /vibe, /model, /clear, /skill, /mcp
	var goalOverride string
	for _, mention := range extractSlashMentions(fullContent) {
		switch mention.Kind {
		case "goal":
			cmd := ParseGoalCommand(mention.Name)
			switch cmd.Kind {
			case GoalCmdClear:
				sess.Goal = nil
				sess.Progress.CurrentGoal = ""
				goalOverride = ""
				directive := "<system_notice>\nActive goal has been cleared.\n</system_notice>"
				messages = append(messages, AgentMessage{
					ID:   uuid.New().String(),
					Role: "user",
					Content: []ContentBlock{
						{Type: "text", Text: directive},
					},
					Timestamp: time.Now(),
				})
			case GoalCmdStatus:
				statusText := "No active goal set."
				if sess.Goal != nil && sess.Goal.Status == "active" {
					statusText = fmt.Sprintf("Active goal: %q (Step %d/%d, No-progress: %d/%d)",
						sess.Goal.Objective, sess.Goal.ContinuationCount, sess.Goal.MaxContinuations,
						sess.Goal.NoProgressCount, sess.Goal.MaxNoProgressContinuations)
					if sess.Goal.LastEvaluation != nil {
						statusText += fmt.Sprintf("\nLast evaluation: blocker=%s reason=%s", sess.Goal.LastEvaluation.Blocker, sess.Goal.LastEvaluation.Reason)
					}
				}
				directive := fmt.Sprintf("<system_notice>\n%s\n</system_notice>", statusText)
				messages = append(messages, AgentMessage{
					ID:   uuid.New().String(),
					Role: "user",
					Content: []ContentBlock{
						{Type: "text", Text: directive},
					},
					Timestamp: time.Now(),
				})
			case GoalCmdFromChat:
				var synthObj string
				var synthErr error
				if m.llmClient != nil {
					synthObj, synthErr = SynthesizeGoalFromChat(ctx, m.llmClient, sess.Messages, cmd.Objective)
				}
				if synthErr != nil || synthObj == "" {
					synthObj = strings.TrimSpace(cmd.Objective)
					if synthObj == "" {
						synthObj = userContent
					}
				}
				goalState := BuildGoalState(synthObj)
				sess.Goal = goalState
				goalOverride = synthObj
				sess.Tasks = []TaskItem{}
				sess.Progress.ActiveTodos = nil
				sess.Progress.CompletedSteps = nil
				var directive string
				if m.isToolAvailableForSession(sess, "update_tasks") {
					directive = fmt.Sprintf("<goal_directive>\nGOAL SET FROM CHAT: %q\nA high-level goal has been synthesized and activated for autonomous execution. You MUST immediately call update_tasks at the very start of your turn to decompose this goal into a sequential task checklist (status: 'pending', IDs: '1', '2', ...).\nThen proceed to execute the tasks systematically, updating each task to 'in_progress' with active_form while working and 'completed' once verified.\nDo not skip creating tasks.\n</goal_directive>", synthObj)
				} else {
					directive = fmt.Sprintf("<goal_directive>\nGOAL SET FROM CHAT: %q\nA high-level goal has been synthesized and activated for autonomous execution. Decompose this goal into clear sequential steps in your working plan and execute them systematically until all requirements and tests pass.\n</goal_directive>", synthObj)
				}
				messages = append(messages, AgentMessage{
					ID:   uuid.New().String(),
					Role: "user",
					Content: []ContentBlock{
						{Type: "text", Text: directive},
					},
					Timestamp: time.Now(),
				})
			case GoalCmdSet:
				goalText := strings.TrimSpace(cmd.Objective)
				if goalText == "" {
					goalText = userContent
				}
				goalState := BuildGoalState(goalText, cmd.MaxContinuations)
				sess.Goal = goalState
				goalOverride = goalText
				sess.Tasks = []TaskItem{}
				sess.Progress.ActiveTodos = nil
				sess.Progress.CompletedSteps = nil
				var directive string
				if m.isToolAvailableForSession(sess, "update_tasks") {
					directive = fmt.Sprintf("<goal_directive>\nGOAL SET (Max steps: %d): %q\nA high-level goal has been defined. You MUST immediately call update_tasks at the very start of your turn to decompose this goal into a sequential task checklist (status: 'pending', IDs: '1', '2', ...).\nThen proceed to execute the tasks systematically, updating each task to 'in_progress' with active_form while working and 'completed' once verified.\nDo not skip creating tasks.\n</goal_directive>", cmd.MaxContinuations, goalText)
				} else {
					directive = fmt.Sprintf("<goal_directive>\nGOAL SET (Max steps: %d): %q\nA high-level goal has been defined. Decompose this goal into clear sequential steps in your working plan and execute them systematically until all requirements and tests pass.\n</goal_directive>", cmd.MaxContinuations, goalText)
				}
				messages = append(messages, AgentMessage{
					ID:   uuid.New().String(),
					Role: "user",
					Content: []ContentBlock{
						{Type: "text", Text: directive},
					},
					Timestamp: time.Now(),
				})
			}

		case "plan":
			planText := strings.TrimSpace(mention.Name)
			if planText == "" {
				planText = userContent
			}
			goalOverride = "Plan: " + planText
			sess.Tasks = []TaskItem{}
			sess.Progress.ActiveTodos = nil
			sess.Progress.CompletedSteps = nil
			var directive string
			if m.isToolAvailableForSession(sess, "update_tasks") {
				directive = fmt.Sprintf("<plan_directive>\nPLAN MODE ACTIVE for: %q\nYou are in Plan Mode. Carefully investigate the codebase, files, and architecture before making any edits. Formulate an execution plan and call update_tasks with your proposed breakdown of steps. Present the plan to the user for confirmation before altering files.\n</plan_directive>", planText)
			} else {
				directive = fmt.Sprintf("<plan_directive>\nPLAN MODE ACTIVE for: %q\nYou are in Plan Mode. Carefully investigate the codebase, files, and architecture before making any edits. Formulate an execution plan with a clear breakdown of steps. Present the plan to the user for confirmation before altering files.\n</plan_directive>", planText)
			}
			messages = append(messages, AgentMessage{
				ID:   uuid.New().String(),
				Role: "user",
				Content: []ContentBlock{
					{Type: "text", Text: directive},
				},
				Timestamp: time.Now(),
			})

		case "plan-review":
			directive := "<plan_review_directive>\nPLAN REVIEW MODE:\nCritically review the active execution plan, recent tool changes, and architecture. Identify edge cases, potential regressions, error handling needs, and testing gaps. If adjustments are necessary, call update_tasks with the updated plan.\n</plan_review_directive>"
			if !m.isToolAvailableForSession(sess, "update_tasks") {
				directive = "<plan_review_directive>\nPLAN REVIEW MODE:\nCritically review the active execution plan, recent tool changes, and architecture. Identify edge cases, potential regressions, error handling needs, and testing gaps. If adjustments are necessary, state the updated plan clearly.\n</plan_review_directive>"
			}
			messages = append(messages, AgentMessage{
				ID:   uuid.New().String(),
				Role: "user",
				Content: []ContentBlock{
					{Type: "text", Text: directive},
				},
				Timestamp: time.Now(),
			})

		case "security":
			goalOverride = "Security Audit"
			directive := "<security_directive>\nSECURITY SCAN & AUDIT MODE:\nRun a comprehensive security inspection across the workspace. Scan for hardcoded credentials, secret leakage, injection flaws, path traversal, untrusted input, and unpatched dependencies. Call update_tasks with your audit steps, execute the checks, and provide a clear remediation report.\n</security_directive>"
			if !m.isToolAvailableForSession(sess, "update_tasks") {
				directive = "<security_directive>\nSECURITY SCAN & AUDIT MODE:\nRun a comprehensive security inspection across the workspace. Scan for hardcoded credentials, secret leakage, injection flaws, path traversal, untrusted input, and unpatched dependencies. Outline your audit steps, execute the checks, and provide a clear remediation report.\n</security_directive>"
			}
			messages = append(messages, AgentMessage{
				ID:   uuid.New().String(),
				Role: "user",
				Content: []ContentBlock{
					{Type: "text", Text: directive},
				},
				Timestamp: time.Now(),
			})

		case "vibe":
			goalOverride = "Vibe Mode Execution"
			directive := "<vibe_directive>\nVIBE CODING MODE:\nExecute autonomously, rapidly, and end-to-end. Make code changes, run tests and build checks, fix compiler or lint errors directly without waiting for manual confirmation. Prioritize velocity, working software, and clean code.\n</vibe_directive>"
			messages = append(messages, AgentMessage{
				ID:   uuid.New().String(),
				Role: "user",
				Content: []ContentBlock{
					{Type: "text", Text: directive},
				},
				Timestamp: time.Now(),
			})

		case "model":
			activeModel := sess.Model
			if activeModel == "" && m.llmClient != nil {
				activeModel = m.llmClient.GetConfig().Model
			}
			directive := fmt.Sprintf("<model_info>\nSession Model: %s (Provider: %s)\nContext tokens: %d\nSession tokens: %d total (%d prompt, %d completion, %d cached)\n</model_info>",
				activeModel, inferProvider(activeModel), sess.ContextTokens, sess.TokenUsage.TotalTokens, sess.TokenUsage.PromptTokens, sess.TokenUsage.CompletionTokens, sess.TokenUsage.CachedTokens)
			messages = append(messages, AgentMessage{
				ID:   uuid.New().String(),
				Role: "user",
				Content: []ContentBlock{
					{Type: "text", Text: directive},
				},
				Timestamp: time.Now(),
			})

		case "clear":
			sess.Tasks = []TaskItem{}
			sess.Progress.CurrentGoal = ""
			sess.Progress.ActiveTodos = nil
			sess.Progress.CompletedSteps = nil
			directive := "<system_notice>\nSession tasks and active progress checklist have been cleared.\n</system_notice>"
			messages = append(messages, AgentMessage{
				ID:   uuid.New().String(),
				Role: "user",
				Content: []ContentBlock{
					{Type: "text", Text: directive},
				},
				Timestamp: time.Now(),
			})

		case "resume":
			sessions := m.ListSessionsForFolder(sess.Folder)
			var sb strings.Builder
			sb.WriteString("<session_resume>\nAvailable sessions in this workspace:\n")
			for _, s := range sessions {
				marker := " "
				if s.ID == sess.ID {
					marker = "*"
				}
				name := s.Name
				if name == "" {
					name = "Untitled session"
				}
				sb.WriteString(fmt.Sprintf("%s [%s] %s (created %s, %d messages)\n", marker, s.ID[:8], name, s.CreatedAt.Format("2006-01-02 15:04"), len(s.Messages)))
			}
			sb.WriteString("To resume or review context from a specific session, reference its ID or switch using the session sidebar.\n</session_resume>")
			messages = append(messages, AgentMessage{
				ID:   uuid.New().String(),
				Role: "user",
				Content: []ContentBlock{
					{Type: "text", Text: sb.String()},
				},
				Timestamp: time.Now(),
			})

		case "settings", "setup":
			directive := "<system_notice>\nSettings and provider setup menu requested. In ForgeADE, configure API keys, custom providers, and default models in the Settings screen (Cmd+, or Settings tab).\n</system_notice>"
			messages = append(messages, AgentMessage{
				ID:   uuid.New().String(),
				Role: "user",
				Content: []ContentBlock{
					{Type: "text", Text: directive},
				},
				Timestamp: time.Now(),
			})

		case "skill":
			if m.skillMgr == nil {
				continue
			}
			skillName := strings.TrimPrefix(mention.Name, "skill:")
			skillName = strings.Trim(skillName, `"' `)

			skill, found := m.skillMgr.Get(skillName)
			if !found && mention.Args != "" {
				// Try combining skillName with Args or words from Args (e.g. "/skill:Native SDK Discovery & Authoring")
				fullCandidate := strings.TrimSpace(skillName + " " + mention.Args)
				if sk, ok := m.skillMgr.Get(fullCandidate); ok {
					skill = sk
					found = true
				} else {
					// Check prefix matches against available skills
					for _, candidate := range m.skillMgr.List() {
						cName := strings.ToLower(candidate.Name)
						if strings.HasPrefix(strings.ToLower(fullCandidate), cName) {
							skill = candidate
							found = true
							break
						}
					}
				}
			}

			if found {
				messages = append(messages, AgentMessage{
					ID:   uuid.New().String(),
					Role: "user",
					Content: []ContentBlock{
						{Type: "text", Text: skill.InvocationMessage(mention.Args)},
					},
					Timestamp: time.Now(),
				})

				// Record and emit synthetic load_skill tool execution so UI displays the skill snippet block
				toolCallID := "skill-" + uuid.New().String()[:8]
				toolArgs := map[string]any{"skill": skill.Name}
				toolOutput := fmt.Sprintf("Skill %q loaded successfully.\nDescription: %s\nDirectory: %s\n\nInstructions (SKILL.md):\n%s", skill.Name, skill.Description, skill.BaseDir(), skill.Body)
				m.emitToolStart(sessionID, ContentBlock{
					Type:       "tool_use",
					ToolCallID: toolCallID,
					Name:       "load_skill",
					Arguments:  toolArgs,
				}, 1)
				m.emitToolEnd(sessionID, ContentBlock{
					Type:       "tool_use",
					ToolCallID: toolCallID,
					Name:       "load_skill",
					Arguments:  toolArgs,
				}, toolOutput, map[string]any{
					"skill_name":  skill.Name,
					"description": skill.Description,
					"base_dir":    skill.BaseDir(),
					"path":        skill.Path,
					"body":        skill.Body,
				}, false, 1)
			} else {
				var sb strings.Builder
				sb.WriteString(fmt.Sprintf("Skill %q was requested. Available skills:\n", skillName))
				for _, s := range m.skillMgr.List() {
					sb.WriteString(fmt.Sprintf("- %s: %s\n", s.Name, s.Description))
				}
				messages = append(messages, AgentMessage{
					ID:   uuid.New().String(),
					Role: "user",
					Content: []ContentBlock{
						{Type: "text", Text: sb.String()},
					},
					Timestamp: time.Now(),
				})
			}

		case "mcp":
			if m.mcpMgr == nil {
				continue
			}
			directive := buildMCPDirective(m.mcpMgr, mention)
			if directive != "" {
				messages = append(messages, AgentMessage{
					ID:   uuid.New().String(),
					Role: "user",
					Content: []ContentBlock{
						{Type: "text", Text: directive},
					},
					Timestamp: time.Now(),
				})
			}
		}
	}

	sess.Messages = append(sess.Messages, messages...)
	sess.State = StateThinking

	// Auto-Goal Detection (Long-Horizon autonomous task execution):
	// If the user did not explicitly supply a /goal slash command, but the prompt
	// expresses an actionable engineering or coding task (e.g. "tolong fix ...",
	// "perbaiki bug ...", "implement ..."), automatically activate the Goal Harness
	// so it can execute autonomously until completely verified and satisfied.
	if goalOverride == "" && (sess.Goal == nil || sess.Goal.Status != "active") {
		if isGoal, detectedObj, maxCont := DetectGoalIntent(userContent); isGoal {
			goalState := BuildGoalState(detectedObj, maxCont)
			sess.Goal = goalState
			goalOverride = detectedObj
			var directive string
			if m.isToolAvailableForSession(sess, "update_tasks") {
				directive = fmt.Sprintf("<goal_directive>\nAUTONOMOUS GOAL ACTIVATED (Max steps: %d): %q\nAn actionable task has been detected. You MUST call update_tasks at the start to decompose this goal into sequential tasks (status: 'pending', IDs: '1', '2', ...).\nProceed to execute and verify each task systematically until all requirements and tests pass.\nDo not skip creating tasks.\n</goal_directive>", maxCont, detectedObj)
			} else {
				directive = fmt.Sprintf("<goal_directive>\nAUTONOMOUS GOAL ACTIVATED (Max steps: %d): %q\nAn actionable task has been detected. Decompose this goal into clear sequential steps in your working plan and execute and verify each step systematically until all requirements and tests pass.\n</goal_directive>", maxCont, detectedObj)
			}
			sess.Messages = append(sess.Messages, AgentMessage{
				ID:   uuid.New().String(),
				Role: "user",
				Content: []ContentBlock{
					{Type: "text", Text: directive},
				},
				Timestamp: time.Now(),
			})
		}
	}

	if goalOverride != "" {
		sess.Progress.CurrentGoal = goalOverride
	}

	// Auto-name the session on the first real user message.
	// We set an instant smart title immediately from the prompt text so
	// the sidebar updates instantly without waiting for an LLM call.
	shouldAutoTitle := sess.Name == "" ||
		strings.HasPrefix(sess.Name, "Agent") ||
		strings.HasPrefix(sess.Name, "Coding Agent (")
	if shouldAutoTitle {
		sess.Name = formatSmartSessionTitle(userContent)
	}
	m.saveSessionLocked(sessionID)
	m.mu.Unlock()

	// EMIT IMMEDIATELY SO USER MESSAGE APPEARS INSTANTLY IN REAL-TIME
	m.emitSessionUpdate(sessionID)

	// Launch background execution loop for agent turn.
	// If a turn is currently active or unwinding from a cancellation, interrupt it
	// and wait for it to cleanly finish before starting the fresh turn.
	m.mu.Lock()
	if cancel, ok := m.cancelFuncs[sessionID]; ok {
		cancel()
		delete(m.cancelFuncs, sessionID)
	}
	execCtx, cancel := context.WithCancel(context.Background())
	m.cancelFuncs[sessionID] = cancel
	isAlreadyRunning := m.runningTurns[sessionID]
	m.mu.Unlock()

	if isAlreadyRunning {
		go func() {
			for i := 0; i < 60; i++ {
				m.mu.Lock()
				running := m.runningTurns[sessionID]
				m.mu.Unlock()
				if !running {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			m.mu.Lock()
			m.runningTurns[sessionID] = false
			m.mu.Unlock()
			m.launchTurnGoroutine(execCtx, sessionID)
		}()
	} else {
		m.launchTurnGoroutine(execCtx, sessionID)
	}

	return nil
}

// launchTurnGoroutine spawns a managed background goroutine for runAgentTurn,
// ensuring strictly one active execution loop per session.
func (m *Manager) launchTurnGoroutine(ctx context.Context, sessionID string) {
	m.mu.Lock()
	if m.runningTurns[sessionID] {
		m.mu.Unlock()
		return
	}
	m.runningTurns[sessionID] = true
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			delete(m.runningTurns, sessionID)
			delete(m.cancelFuncs, sessionID)
			m.mu.Unlock()
		}()
		m.runAgentTurn(ctx, sessionID)
	}()
}

// parseSkillInvocation detects a `/skill:<name>` invocation in a user draft,
// returning the skill name, the remaining args, and whether it matched. Both
// the leading form (`/skill:foo bar`) and mid-prompt form (`fix /skill:foo`)
// are supported.
func parseSkillInvocation(text string) (string, string, bool) {
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "/skill:") {
		spaceIdx := strings.Index(trimmed, " ")
		name := trimmed[len("/skill:"):]
		if spaceIdx != -1 {
			name = trimmed[len("/skill:"):spaceIdx]
		}
		name = strings.TrimSpace(name)
		if name == "" {
			return "", "", false
		}
		args := ""
		if spaceIdx != -1 {
			args = strings.TrimSpace(trimmed[spaceIdx+1:])
		}
		return name, args, true
	}
	// Mid-prompt form: /skill:<name> surrounded by prose.
	re := regexp.MustCompile(`(^|\s)/skill:([^\s/]+)(\s|$)`)
	m := re.FindStringSubmatch(text)
	if m == nil {
		return "", "", false
	}
	name := strings.TrimSpace(m[2])
	if name == "" {
		return "", "", false
	}
	leading := m[1]
	trailing := m[3]
	tokenStart := strings.Index(text, m[0]) + len(leading)
	tokenEnd := tokenStart + len(m[0]) - len(leading) - len(trailing)
	before := strings.TrimSpace(text[:tokenStart])
	after := strings.TrimSpace(text[tokenEnd:])
	var parts []string
	if before != "" {
		parts = append(parts, before)
	}
	if after != "" {
		parts = append(parts, after)
	}
	return name, strings.Join(parts, " "), true
}

// DefaultMaxReasoningSteps bounds the number of LLM calls per user message when not running
// in unbounded mode. Set RAKIT_MAX_STEPS=0 or sess.MaxSteps = -1 for unlimited execution
// (matching Claude Code and OpenAI Codex unbounded behavior).
const DefaultMaxReasoningSteps = 300
const maxReasoningSteps = DefaultMaxReasoningSteps

// maxTranscriptMessages bounds how many messages are sent to the provider
// proactively. Older turns are folded by smart compaction before the provider
// has to reject the request, which is what makes long-horizon runs survive
// instead of burning a request on every context-overflow error.
const maxTranscriptMessages = 240

// maxConsecutiveToolFailures stops a turn after this many back-to-back tool
// errors when the model has not recovered.
const maxConsecutiveToolFailures = 3

// maxToolBudget is the legacy default per-turn tool budget in points
// (cheap=1, medium=3, high=10). Budgeting is now configurable via
// ManagerOptions.ToolBudget (or env RAKIT_TOOL_BUDGET); <=0 = unlimited,
// which is the default for long-horizon tasks.
const maxToolBudget = 300

// persistDebounce coalesces session JSON writes during a turn.
const persistDebounce = 500 * time.Millisecond

// runAgentTurn runs one iteration of the agent loop: build context, stream
// from the LLM, execute any tool calls (through the approval gate), and
// re-enter until the model stops calling tools or the iteration cap is hit.
// This is ForgeADE's agent turn loop.
func (m *Manager) runAgentTurn(ctx context.Context, sessionID string) {
	// Initialize or reset loop detector and steer channel for this turn.
	m.mu.Lock()
	if _, ok := m.loopDetectors[sessionID]; !ok {
		m.loopDetectors[sessionID] = NewLoopDetector(DefaultLoopWindowSize, DefaultLoopMaxRepeats)
	} else {
		m.loopDetectors[sessionID].Reset()
	}
	steerCh := make(chan string, 16)
	m.steerChannels[sessionID] = steerCh
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.steerChannels, sessionID)
		delete(m.stepCancelFuncs, sessionID)
		m.mu.Unlock()
	}()

	// Project/skills context is stable for the whole turn — building it per
	// iteration re-runs a git snapshot (seconds) every loop. Build once.
	m.mu.RLock()
	folder := ""
	if sess, ok := m.sessions[sessionID]; ok {
		folder = sess.Folder
	}
	m.mu.RUnlock()

	// Resolve the workspace-scoped memory store once per turn. Previously the
	// workspace was only set lazily by memory-mining paths, so the first turn
	// of a session (and any session whose folder changed) ran with a stale
	// project memory set. SetWorkspace reloads from disk; skip it when the
	// workspace is unchanged to keep the hot path free of repeated file I/O.
	if folder != "" && m.memoryMgr != nil {
		if cur, ok := m.memoryWorkspace.Load().(string); !ok || cur != folder {
			m.memoryWorkspace.Store(folder)
			m.memoryMgr.SetWorkspace(folder)
		}
	}

	// Route tools via TypeSafe AI Jev router if enabled.
	// Jev classifies the user's intent into focused categories (explore, read, modify, execute, git, web, none)
	// preventing tool hallucinations and excessive schema overhead. The probe
	// runs concurrently with the context build below: when the router endpoint
	// is unreachable it blocks for its full client timeout, which otherwise
	// sits entirely on the critical path before the first token.
	var routedTools []llm.ToolDefinition
	var routeDec *decisions.RouteDecision
	jevRouted := false
	routeDone := make(chan struct{})
	probeStarted := false
	var lastUserPrompt string
	m.mu.RLock()
	if sess := m.sessions[sessionID]; sess != nil {
		for i := len(sess.Messages) - 1; i >= 0; i-- {
			if sess.Messages[i].Role == "user" {
				for _, b := range sess.Messages[i].Content {
					if b.Type == "text" && b.Text != "" {
						lastUserPrompt = b.Text
						break
					}
				}
				if lastUserPrompt != "" {
					break
				}
			}
		}
	}
	m.mu.RUnlock()
	if m.jevRouter != nil {
		m.mu.RLock()
		sess := m.sessions[sessionID]
		goal := ""
		if sess != nil {
			goal = sess.Progress.CurrentGoal
			if goal == "" {
				for i := len(sess.Messages) - 1; i >= 0; i-- {
					if sess.Messages[i].Role == "user" {
						for _, b := range sess.Messages[i].Content {
							if b.Type == "text" && b.Text != "" {
								goal = b.Text
								break
							}
						}
						if goal != "" {
							break
						}
					}
				}
			}
		}
		m.mu.RUnlock()

		m.syncPlugins(sessionID)
		m.syncMCPTools(ctx)

		// Dynamic skills: refresh the router's live skill list so newly
		// created/installed skills become routable immediately, no retraining.
		if m.skillMgr != nil {
			skillNames := make([]string, 0, 8)
			for _, s := range m.skillMgr.List() {
				skillNames = append(skillNames, s.Name)
			}
			m.jevRouter.SetSkillNames(skillNames)
		}

		if goal != "" {
			probeStarted = true
			allTools := m.toolReg.Definitions()
			go func() {
				defer close(routeDone)
				if m.decAdapter != nil {
					routedTools, routeDec = m.decAdapter.Route(ctx, goal, allTools)
				} else {
					routedTools, routeDec = m.jevRouter.Route(ctx, goal, allTools)
				}
				m.mu.Lock()
				m.routingGoals[sessionID] = goal
				m.mu.Unlock()
				jevRouted = true
			}()
		}
	}
	if !probeStarted {
		close(routeDone)
	}

	projectCtx := ""
	if folder != "" {
		projectCtx = buildProjectContext(folder)
	}
	m.mu.RLock()
	currentSess := m.sessions[sessionID]
	m.mu.RUnlock()
	skillsCtx := m.buildSkillsContext(currentSess)
	orchCtx := m.buildOrchestrationContext(currentSess)
	// Living-memory brief: computed once per turn so the <project_brain>
	// block is byte-stable across the loop's steps (prompt-cache prefix).
	brainCtx := ""
	if folder != "" {
		if br := m.brainSnapshot(); br != nil {
			brainCtx = buildBrainContext(br, currentSess)
		}
	}
	memCtx := ""
	if m.memoryMgr != nil {
		memCtx = m.memoryMgr.FormatPromptBudget(4000)
	}
	// Phase tracking line: rides in volatile tail so phase transitions never bust prefix cache.
	phaseCtx := buildSessionPhaseContext(currentSess, m.isToolAvailableForSession(currentSess, "update_tasks"))

	<-routeDone

	routedCategory := ""
	if routeDec != nil {
		routedCategory = routeDec.Category
	}
	var panduDec decisions.FullDecision
	if m.decAdapter != nil && lastUserPrompt != "" {
		panduDec = m.decAdapter.PredictFullDecision(lastUserPrompt)
	}
	m.mu.RLock()
	turnModel := ""
	turnHasGoal := false
	turnPlanMode := false
	if currentSess != nil {
		turnModel = currentSess.Model
		turnHasGoal = currentSess.Goal != nil && currentSess.Goal.Status == "active"
		turnPlanMode = currentSess.PermissionMode == string(permission.ModePlan)
	}
	m.mu.RUnlock()
	if turnModel == "" && m.llmClient != nil {
		turnModel = m.llmClient.GetActiveModel()
	}
	turnTier := ClassifyTaskTierWithDecision(lastUserPrompt, routedCategory, panduDec, turnHasGoal, turnPlanMode)
	if turnTier == "fast" && os.Getenv("RAKIT_FAST_TIER") != "0" && m.GetOrchestrationConfig().AutoRoute {
		if fast := m.resolveModelTier("fast", "routine", turnModel); fast != "" {
			turnModel = fast
		}
	}

	// Observability: one accumulator per user turn. It is recorded on every
	// return path via the deferred call below, so partial/failed turns are
	// measured too. Escalation mirrors the exact condition used when deciding
	// whether sticky fast-tier tool definitions may be replaced.
	m.mu.RLock()
	pinnedTierAtStart := ""
	if s := m.sessions[sessionID]; s != nil {
		pinnedTierAtStart = s.PinnedTier
	}
	m.mu.RUnlock()
	telTurn := newTurnAccumulator(sessionID, 0)
	telTurn.escalated = pinnedTierAtStart == "fast" &&
		(turnHasGoal || turnPlanMode || turnTier == "reasoning")
	// Register the in-flight accumulator so finishTurn can fold it into the
	// session before the session flips to idle. The deferred call is the
	// fallback for paths that never reach finishTurn; it is idempotent, so a
	// turn is only ever recorded once.
	m.mu.Lock()
	if m.turnTelemetry == nil {
		m.turnTelemetry = make(map[string]*turnTelemetryAccumulator)
	}
	m.turnTelemetry[sessionID] = telTurn
	m.mu.Unlock()
	defer m.recordTurnTelemetry(telTurn)

	budgetSpent := 0
	consecutiveToolFailures := 0
	// Keep the full transcript by default. Sliding the window one message per
	// step destroys the provider's cached prefix; we only cut in large chunks
	// after a real context-overflow error.
	transcriptWindowSize := 1 << 30
	isFinalSummaryStep := false
	taskPrematureReminders := 0
	emptyResponseReminders := 0
	verificationNudges := 0
	editedSinceLastVerify := false
	pendingVerificationNudge := false
	readsSinceEdit := 0
	hasEditedInTurn := false
	streamTimeoutRetries := 0
	contextOverflowRetries := 0
	const maxContextOverflowRetries = 5
	// Long-running turns must survive transient provider and network blips.
	// Two attempts was too few for a task that runs for hours, so a single
	// flaky window killed an otherwise healthy turn.
	maxStreamRetries := 6
	if v := os.Getenv("RAKIT_STREAM_RETRIES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			maxStreamRetries = n
		}
	}
	maxSteps := DefaultMaxReasoningSteps
	if envMax := os.Getenv("RAKIT_MAX_STEPS"); envMax != "" {
		if v, err := strconv.Atoi(envMax); err == nil {
			maxSteps = v
		}
	}
	m.mu.RLock()
	if currentSess != nil && currentSess.MaxSteps != 0 {
		maxSteps = currentSess.MaxSteps
	}
	// In Long Horizon Goal mode, remove artificial step cap unless explicitly specified
	if currentSess != nil && currentSess.Goal != nil && currentSess.Goal.Status == "active" && currentSess.MaxSteps == 0 && os.Getenv("RAKIT_MAX_STEPS") == "" {
		maxSteps = 0 // unbounded: runs until goal is achieved, bounded by context/cancellation
	}
	m.mu.RUnlock()

	for iter := 0; maxSteps <= 0 || iter < maxSteps; iter++ {
		turnNum := iter + 1
		if maxSteps > 0 && iter == maxSteps-1 {
			isFinalSummaryStep = true
		}
		if ctx.Err() != nil {
			m.finishTurn(sessionID, ctx.Err().Error())
			return
		}

		// Helper to drain mid-turn user steering prompts from the steering channel
		drainAndAppendSteering := func() bool {
			var steered []string
			draining := true
			for draining {
				select {
				case prompt := <-steerCh:
					if prompt != "" {
						steered = append(steered, prompt)
					}
				default:
					draining = false
				}
			}
			if len(steered) > 0 {
				m.mu.Lock()
				if s, ok := m.sessions[sessionID]; ok {
					for _, text := range steered {
						s.Messages = append(s.Messages, AgentMessage{
							ID:   uuid.New().String(),
							Role: "user",
							Content: []ContentBlock{
								{Type: "text", Text: text},
							},
							Timestamp: time.Now(),
						})
					}
				}
				m.mu.Unlock()
				m.emitSessionUpdate(sessionID)
				return true
			}
			return false
		}

		// Drain any mid-turn user steering instructions that arrived before this reasoning step
		drainAndAppendSteering()

		// Step-scoped context for immediate mid-turn preemption
		stepCtx, stepCancel := context.WithCancel(ctx)
		m.mu.Lock()
		m.stepCancelFuncs[sessionID] = stepCancel
		m.mu.Unlock()

		cleanupStep := func() {
			stepCancel()
			m.mu.Lock()
			delete(m.stepCancelFuncs, sessionID)
			m.mu.Unlock()
		}

		m.mu.Lock()
		sess, ok := m.sessions[sessionID]
		if !ok {
			m.mu.Unlock()
			return
		}
		if sess.Model == "" && m.llmClient != nil {
			sess.Model = m.llmClient.GetConfig().Model
		}
		sessReasoningEffort := strings.TrimSpace(sess.ReasoningEffort)

		// Build LLM messages payload from block-based messages, with proper
		// tool_call_id correlation (the old loop dropped the ID on tool
		// results, which most providers reject). The transcript is windowed
		// so long sessions don't bloat the context; the stored session keeps
		// the full history for the UI.
		// Stable prefix: identity/rules, project conventions (without git
		// status), skills catalog, memory and plugin prompts. This must stay
		// byte-identical across steps for provider prefix caching to hit.
		// Long-horizon: keep the transcript window bounded so smart
		// compaction engages proactively. The window used to be
		// effectively unlimited until the provider returned an overflow
		// error, which wasted a whole request on long sessions.
		window := transcriptWindowSize
		if len(sess.Messages) > maxTranscriptMessages && window > maxTranscriptMessages {
			window = maxTranscriptMessages
		}
		history, contextSummary := windowTranscriptWithSummary(sess.Messages, window)
		sysContent := sess.SystemPrompt
		dialect := sess.Dialect
		sysContent += projectCtx
		sysContent += skillsCtx
		if orchCtx != "" && turnTier != "fast" {
			sysContent += "\n\n" + orchCtx
		}
		if memCtx != "" {
			sysContent += "\n\n" + memCtx
		}
		if brainCtx != "" {
			sysContent += "\n\n" + brainCtx
		}
		if m.pluginMgr != nil {
			prompts := m.pluginMgr.ActiveSystemPrompts()
			sort.Strings(prompts)
			for _, pluginPrompt := range prompts {
				sysContent += "\n\n" + pluginPrompt
			}
		}

		// Volatile runtime context rides in a trailing system-reminder message
		// so it never invalidates the cached prefix.
		var volatileParts []string
		if phaseCtx != "" {
			volatileParts = append(volatileParts, phaseCtx)
		}
		effForConciseness := llm.ReasoningEffortOverrideFrom(ctx)
		if effForConciseness == "" {
			effForConciseness = sessReasoningEffort
		}
		if effForConciseness == "" && m.llmClient != nil {
			effForConciseness = m.llmClient.ActiveReasoningEffort()
		}
		if strings.EqualFold(effForConciseness, llm.EffortOff) || strings.EqualFold(effForConciseness, "none") {
			lowerModel := strings.ToLower(turnModel)
			if strings.Contains(lowerModel, "inadigital-pro") || strings.Contains(lowerModel, "glm-5.3-flash") {
				volatileParts = append(volatileParts, "Be concise: keep final response under ~400 words unless asked for full detail.")
			}
		}
		if isFinalSummaryStep {
			volatileParts = append(volatileParts, maxStepsPrompt)
		}
		if !panduDec.ShouldDelegate && panduDec.Model != "" && turnTier == "fast" {
			volatileParts = append(volatileParts, "Direct execution preferred: handle with parallel read/search, do not spawn a subagent.")
		}
		if !turnHasGoal && readsSinceEdit >= 6 && !editedSinceLastVerify {
			volatileParts = append(volatileParts, "Context gathered (6+ reads). Stop exploring and synthesize your concise answer/design now (keep output focused and under ~1500 words).")
		} else if turnHasGoal && readsSinceEdit >= 8 && !hasEditedInTurn {
			volatileParts = append(volatileParts, "ANTI-CONFIRM-LOOP: You have already run 8+ exploration/read commands without writing any code or test. Stop 'let me confirm' reads — start writing/editing the implementation or test file NOW, then run tests to verify.")
		}
		if folder != "" {
			if gitBlock := buildGitStatusBlock(folder); gitBlock != "" {
				volatileParts = append(volatileParts, gitBlock)
			}
		}
		// Thrash alarm nudge (one-shot per episode): tells the model to stop
		// grinding and delegate or change approach.
		if w := m.takeThrashWarning(sessionID); w != "" {
			volatileParts = append(volatileParts, w)
		}
		if pendingVerificationNudge {
			volatileParts = append(volatileParts, "Verification check: you modified files in this turn without running tests or a build check since. Run the most relevant check (e.g. test/build) via bash, or explain why no check can run.")
			pendingVerificationNudge = false
		}
		// Completed background tasks (bash run_in_background) announce their
		// outcome here — the model learns results without polling task_output.
		if notes := m.toolReg.DrainTaskNotifications(sessionID); len(notes) > 0 {
			volatileParts = append(volatileParts, formatTaskNotifications(notes))
		}
		// Proactively announced sub-agent completions from child sessions
		if subNotes := m.drainSubagentNotifications(sessionID); len(subNotes) > 0 {
			volatileParts = append(volatileParts, formatSubagentNotifications(subNotes))
		}
		if contextSummary != "" {
			volatileParts = append(volatileParts, contextSummary)
		} else if len(history) < len(sess.Messages) {
			volatileParts = append(volatileParts, "(Note: older conversation history was truncated from this request to fit the context window. The original task and recent exchanges are preserved.)")
		}
		if m.toolBudget > 0 {
			if remaining := m.toolBudget - budgetSpent; remaining > 0 {
				volatileParts = append(volatileParts, fmt.Sprintf("Tool budget remaining: %d points (cheap=1, medium=3, high=10). Prefer batched cheap tools (read_multiple, search) over many tiny calls; bash is expensive.", remaining))
			} else {
				volatileParts = append(volatileParts, "Tool budget exhausted — wrap up with a summary; no more tool calls.")
			}
		}
		if (sess.Goal != nil && sess.Goal.Status == "active") || sess.Progress.CurrentGoal != "" || len(sess.Progress.ActiveTodos) > 0 || len(sess.Progress.CompletedSteps) > 0 || len(sess.Tasks) > 0 {
			var pb strings.Builder
			pb.WriteString("## Current objective & tasks\n")
			if sess.Goal != nil && sess.Goal.Status == "active" {
				pb.WriteString(fmt.Sprintf("Goal: %s (Autonomous Step %d/%d)\n", sess.Goal.Objective, sess.Goal.ContinuationCount+1, sess.Goal.MaxContinuations))
			} else if sess.Progress.CurrentGoal != "" {
				pb.WriteString("Goal: " + sess.Progress.CurrentGoal + "\n")
			}
			if len(sess.Tasks) > 0 {
				pb.WriteString("Tasks:\n")
				for _, t := range sess.Tasks {
					mark := "[ ]"
					if t.Status == TaskCompleted || t.Completed {
						mark = "[x]"
					} else if t.Status == TaskInProgress {
						mark = "[>]"
					}
					pb.WriteString(fmt.Sprintf("- %s %s: %s\n", mark, t.ID, t.Title))
				}
			} else {
				if len(sess.Progress.CompletedSteps) > 0 {
					pb.WriteString("Completed: " + strings.Join(sess.Progress.CompletedSteps, ", ") + "\n")
				}
				if len(sess.Progress.ActiveTodos) > 0 {
					pb.WriteString("Todos: " + strings.Join(sess.Progress.ActiveTodos, ", ") + "\n")
				}
			}
			if len(pb.String()) > len("## Current objective & tasks\n") {
				volatileParts = append(volatileParts, strings.TrimRight(pb.String(), "\n"))
			}
		}
		messages := []llm.LLMMessage{
			{Role: llm.RoleSystem, Content: sysContent},
		}
		state := sess.State
		sess.State = StateThinking
		sess.UpdatedAt = time.Now()
		m.scheduleSave()
		m.mu.Unlock()

		m.emitSessionUpdate(sessionID)
		if state == StateIdle {
			m.emitAgentEvent(events.AgentTurnStart, sessionID, map[string]interface{}{})
		}

		// Fetch tool definitions (built-ins + MCP tools registered into the
		// registry; sticky per-session to preserve KV-cache prefix across steps & turns).
		var toolDefs []llm.ToolDefinition
		if isFinalSummaryStep {
			// Opencode graceful exhaustion: disable all tools and mandate text-only summary
			toolDefs = nil
		} else {
			m.mu.RLock()
			var pinned []llm.ToolDefinition
			strictPruning := os.Getenv("RAKIT_STRICT_TOOL_PRUNING") == "1"
			if sess != nil && len(sess.PinnedTools) > 0 {
				// Re-pin only if a legacy/strict-pruned fast pin is missing full tools on escalation.
				needsEscalation := sess.PinnedTier == "fast" && (turnHasGoal || turnPlanMode || turnTier == "reasoning") && len(sess.PinnedTools) < len(m.toolReg.Definitions())
				if !needsEscalation {
					pinned = make([]llm.ToolDefinition, len(sess.PinnedTools))
					copy(pinned, sess.PinnedTools)
				}
			}
			m.mu.RUnlock()

			if len(pinned) > 0 {
				toolDefs = pinned
			} else {
				if strictPruning && jevRouted {
					toolDefs = FlattenToolDefinitions(routedTools)
				} else {
					// Pin the full allowed toolset from turn 1 so tool schemas remain
					// byte-identical across fast/reasoning transitions (zero KV-cache busts).
					toolDefs = FlattenToolDefinitions(m.toolReg.Definitions())
				}
				if sess != nil && len(toolDefs) > 0 {
					var allowedDefs []llm.ToolDefinition
					for _, td := range toolDefs {
						if m.isToolAllowedForSession(sess, td.Function.Name) {
							allowedDefs = append(allowedDefs, td)
						}
					}
					toolDefs = allowedDefs
				}
				// Optional legacy fast-tier schema pruning only when explicitly enabled.
				if strictPruning && turnTier == "fast" && len(toolDefs) > 8 {
					lp := strings.ToLower(lastUserPrompt)
					pruned := make([]llm.ToolDefinition, 0, len(toolDefs))
					for _, td := range toolDefs {
						name := td.Function.Name
						isHeavyAux := strings.HasPrefix(name, "computer_") ||
							strings.HasPrefix(name, "board") ||
							name == "schedule" || name == "cancel_schedule" || name == "list_schedules" ||
							name == "task" || name == "invoke_subagent" ||
							name == "select_subagent" || name == "list_subagents" || name == "get_subagent_output" ||
							name == "update_tasks" || name == "todo" || name == "ask"
						if isHeavyAux && !strings.Contains(lp, strings.SplitN(name, "_", 2)[0]) {
							continue
						}
						pruned = append(pruned, td)
					}
					if len(pruned) > 0 {
						toolDefs = pruned
					}
				}
				sort.Slice(toolDefs, func(i, j int) bool {
					return toolDefs[i].Function.Name < toolDefs[j].Function.Name
				})
				if sess != nil && len(toolDefs) > 0 {
					m.mu.Lock()
					sess.PinnedTools = make([]llm.ToolDefinition, len(toolDefs))
					copy(sess.PinnedTools, toolDefs)
					sess.PinnedTier = turnTier
					m.mu.Unlock()
				}
			}
			// Keep router tool selection as a volatile focus hint (never busts prefix cache).
			if jevRouted && len(routedTools) > 0 && len(routedTools) < len(toolDefs) {
				names := make([]string, 0, len(routedTools))
				for _, rt := range routedTools {
					names = append(names, rt.Function.Name)
				}
				volatileParts = append(volatileParts, "Focus tools for this turn: "+strings.Join(names, ", "))
			}
		}
		// Only inject update_tasks reminders when update_tasks is actually in the
		// active tool schema (avoids infinite verification loops in Cordis/pruned sessions).
		if hasToolDef(toolDefs, "update_tasks") && sess != nil {
			m.mu.RLock()
			noActiveTodos := len(sess.Progress.ActiveTodos) == 0 && len(sess.Progress.CompletedSteps) > 0 && len(sess.Tasks) == 0
			needsGoalTasks := (sess.Progress.CurrentGoal != "" || (sess.Goal != nil && sess.Goal.Status == "active")) && len(sess.Tasks) == 0
			m.mu.RUnlock()
			if noActiveTodos {
				volatileParts = append(volatileParts, "(Note: All previous tasks are completed. When the user gives new instructions or next steps, call update_tasks with a fresh task breakdown to replace this checklist with the new plan.)")
			}
			if needsGoalTasks {
				volatileParts = append(volatileParts, "(MANDATORY: A goal is active but no tasks exist yet. You MUST call update_tasks as your first tool call to decompose this goal into a sequential task checklist.)")
			}
		}
		if turnNum > 1 || isFinalSummaryStep || hasEditedInTurn || turnHasGoal {
			volatileParts = append(volatileParts, "Final response format (when concluding): use compact bullets with **Problem** (or **Objective**), **Solution** (or **Findings** / **Plan**), **Key Gotchas**, and **Verified** (omit empty sections, no extra blank lines).")
		}
		log.Printf("[agent:%s] turn %d: offering %d tools (jevRouted=%v tier=%s)", sessionID, turnNum, len(toolDefs), jevRouted, turnTier)

		volatileContent := ""
		if len(volatileParts) > 0 {
			volatileContent = "<system-reminder>\n" + strings.Join(volatileParts, "\n\n") + "\n</system-reminder>"
		}
		if sess != nil && !isFinalSummaryStep && dialect != "xml" {
			fp := llm.PrefixFingerprint(messages[:1], toolDefs)
			m.mu.Lock()
			busted := sess.LastPrefixFingerprint != "" && sess.LastPrefixFingerprint != fp
			if busted {
				log.Printf("[cache:%s] CACHE PREFIX BUST: %s -> %s (turn %d)", sessionID, sess.LastPrefixFingerprint, fp, turnNum)
			}
			sess.LastPrefixFingerprint = fp
			m.mu.Unlock()
			if busted {
				telTurn.addCacheBust()
			}
		}
		telTurn.noteStep()

		var dialectScanner *xmlDialectScanner
		// Apply any late system-prompt additions (e.g. the final-summary
		// instruction) before the request is built.
		if len(messages) > 0 && messages[0].Role == llm.RoleSystem {
			messages[0].Content = sysContent
		}

		var thoughtScanner *thoughtStreamScanner
		isPureDialect := dialect == "xml"
		if isPureDialect {
			// In-band mode: inject the dialect prompt + tool catalog, re-encode
			// the transcript as XML text, and send NO native tools.
			catalog := ""
			if len(toolDefs) > 0 {
				sysContent += "\n" + xmlDialectPrompt + toolCatalogText(toolDefs)
				catalog = toolCatalogText(toolDefs)
			}
			messages = []llm.LLMMessage{
				{Role: llm.RoleSystem, Content: sysContent},
			}
			messages = append(messages, llm.LLMMessage{
				Role:    llm.RoleUser,
				Content: renderDialectTranscript(history, catalog),
			})
			if volatileContent != "" {
				messages = append(messages, llm.LLMMessage{Role: llm.RoleUser, Content: volatileContent})
			}
			toolDefs = nil
			dialectScanner = newXMLDialectScanner()
		} else {
			messages = append(messages, m.messagesToLLM(history)...)
			if volatileContent != "" {
				messages = append(messages, llm.LLMMessage{Role: llm.RoleUser, Content: volatileContent})
			}
			dialectScanner = nil
			thoughtScanner = newThoughtStreamScanner()
		}

		// Call LLM with streaming callback for real-time thinking and content.
		var lastEmit time.Time
		assistant := m.newAssistantMessage(sessionID, dialect)
		toolCallBuf := make(map[int]*llm.ToolCall)
		var toolCallOrder []int

		llmCtx := llm.WithSessionID(stepCtx, sessionID)
		// Per-session reasoning effort takes precedence over the global LLMClient
		// default so concurrent tabs/sessions never overwrite each other.
		// An explicit context override from the caller still wins if set.
		if llm.ReasoningEffortOverrideFrom(llmCtx) == "" && sessReasoningEffort != "" {
			llmCtx = llm.WithReasoningEffortOverride(llmCtx, sessReasoningEffort)
		}
		if m.llmClient != nil && m.llmClient.SupportsDefaultEffortCap(turnModel) {
			if turnTier == "fast" {
				llmCtx = llm.WithReasoningEffortOverride(llmCtx, llm.EffortOff)
			} else if llm.ReasoningEffortOverrideFrom(llmCtx) == "" && m.llmClient.ActiveReasoningEffort() == "" {
				if turnPlanMode || turnHasGoal {
					llmCtx = llm.WithReasoningEffortOverride(llmCtx, llm.EffortMedium)
				} else if os.Getenv("RAKIT_DEFAULT_REASONING_EFFORT") != "unset" {
					// Cap default thinking on GLM & DeepSeek reasoning turns to "low"
					// so they don't spend 3-5s/turn on unbounded <think> tokens.
					llmCtx = llm.WithReasoningEffortOverride(llmCtx, llm.EffortLow)
				}
			}
		}
		if m.llmClient == nil {
			cleanupStep()
			m.finishTurn(sessionID, "no llm client configured")
			return
		}
		// Observability: record the routing actually used for this step. The
		// effort is the one that will reach the wire (clamped to what the model
		// supports), so "default" versus "clamped to off" stays distinct.
		if ov := llm.ReasoningEffortOverrideFrom(llmCtx); ov != "" {
			cfg := m.llmClient.GetConfig()
			telTurn.setRouting(turnTier, turnModel, llm.EffectiveWireEffort(cfg.ProviderID, cfg.BaseURL, turnModel, ov))
		} else if m.llmClient != nil {
			cfg := m.llmClient.GetConfig()
			telTurn.setRouting(turnTier, turnModel, llm.EffectiveWireEffort(cfg.ProviderID, cfg.BaseURL, turnModel, m.llmClient.ActiveReasoningEffort()))
		}
		resp, err := m.llmClient.ChatWithModelStreamDetailed(llmCtx, turnModel, messages, toolDefs,
			func(deltaContent string, deltaReasoning string) {
				// Observability: the first non-empty delta of the turn stamps TTFT.
				// The accumulator ignores later stamps, so per-step re-entry in a
				// multi-step tool loop still measures true time-to-first-token.
				if deltaContent != "" || deltaReasoning != "" {
					telTurn.markFirstToken()
				}
				m.mu.Lock()
				if deltaReasoning != "" {
					assistant.appendThinking(deltaReasoning)
					m.emitThinkingDelta(sessionID, deltaReasoning, turnNum)
				}
				if deltaContent != "" {
					if dialectScanner != nil {
						// Parse the stream for in-band tool calls.
						for _, ev := range dialectScanner.feed(deltaContent) {
							switch ev.kind {
							case "thinking":
								assistant.appendThinking(ev.text)
								m.emitThinkingDelta(sessionID, ev.text, turnNum)
							case "tool_start":
								tc := &llm.ToolCall{
									ID:   ev.toolID,
									Type: "function",
									Function: llm.ToolFunction{
										Name: ev.toolName,
									},
								}
								toolCallBuf[len(toolCallOrder)] = tc
								toolCallOrder = append(toolCallOrder, len(toolCallOrder))
								m.emitToolDelta(sessionID, len(toolCallOrder)-1, ev.toolName, "", turnNum)
							case "tool_end":
								if idx, ok := dialectToolIndex(toolCallBuf, ev.toolID); ok {
									tc := toolCallBuf[idx]
									tc.Function.Arguments = jsonStringMap(ev.args)
									m.emitToolDelta(sessionID, idx, ev.toolName, tc.Function.Arguments, turnNum)
								}
							case "text":
								assistant.appendText(ev.text)
								m.emitMessageDelta(sessionID, "text", ev.text, turnNum)
							}
						}
					} else if thoughtScanner != nil {
						for _, ev := range thoughtScanner.feed(deltaContent) {
							switch ev.kind {
							case "thinking":
								assistant.appendThinking(ev.text)
								m.emitThinkingDelta(sessionID, ev.text, turnNum)
							case "text":
								assistant.appendText(ev.text)
								m.emitMessageDelta(sessionID, "text", ev.text, turnNum)
							}
						}
					} else {
						assistant.appendText(deltaContent)
						m.emitMessageDelta(sessionID, "text", deltaContent, turnNum)
					}
				}
				sess, ok := m.sessions[sessionID]
				if ok {
					sess.UpdatedAt = time.Now()
					if len(sess.Messages) > 0 && sess.Messages[len(sess.Messages)-1].Role == "assistant" {
						sess.Messages[len(sess.Messages)-1] = *assistant
					} else {
						sess.Messages = append(sess.Messages, *assistant)
					}
				}
				m.mu.Unlock()

				// Throttle full-session updates to 60ms for smooth UI; the
				// granular delta events above carry the live stream.
				if time.Since(lastEmit) > 60*time.Millisecond {
					lastEmit = time.Now()
					m.emitSessionUpdate(sessionID)
				}
			},
			func(delta llm.ToolCallDelta) {
				if isPureDialect {
					return // pure in-band mode has no native tool-call fragments
				}
				m.mu.Lock()
				tc, ok := toolCallBuf[delta.Index]
				if !ok {
					tc = &llm.ToolCall{
						ID:   delta.ID,
						Type: "function",
						Function: llm.ToolFunction{
							Name:      delta.Name,
							Arguments: delta.ArgFragment,
						},
					}
					toolCallBuf[delta.Index] = tc
					toolCallOrder = append(toolCallOrder, delta.Index)
				} else {
					if delta.ID != "" {
						tc.ID = delta.ID
					}
					if delta.Name != "" {
						tc.Function.Name += delta.Name
					}
					tc.Function.Arguments = llm.MergeToolCallArgs(tc.Function.Arguments, delta.ArgFragment)
				}
				m.emitToolDelta(sessionID, delta.Index, tc.Function.Name, tc.Function.Arguments, turnNum)
				m.mu.Unlock()
			},
		)
		if err != nil {
			// Capture cancellation before cleanupStep: cleanupStep itself
			// cancels stepCtx, so checking stepCtx afterwards would mistake
			// every LLM error for a steering preemption and retry forever.
			stepCanceled := stepCtx.Err() != nil
			cleanupStep()
			if ctx.Err() != nil {
				m.finishTurn(sessionID, ctx.Err().Error())
				return
			}
			if stepCanceled {
				// Mid-turn steering preemption while LLM was streaming!
				m.mu.Lock()
				if !assistant.isEmpty() {
					if len(sess.Messages) > 0 && sess.Messages[len(sess.Messages)-1].Role == "assistant" &&
						sess.Messages[len(sess.Messages)-1].ID == assistant.ID {
						sess.Messages[len(sess.Messages)-1] = *assistant
					} else {
						sess.Messages = append(sess.Messages, *assistant)
					}
				}
				m.mu.Unlock()
				if !assistant.isEmpty() {
					m.emitMessageEnd(sessionID, assistant)
				}
				drainAndAppendSteering()
				continue
			}
			if isContextOverflowError(err) && transcriptWindowSize > 6 && contextOverflowRetries < maxContextOverflowRetries {
				contextOverflowRetries++
				next := transcriptWindowSize / 2
				if transcriptWindowSize >= len(sess.Messages) || transcriptWindowSize > 400 {
					// First overflow: cut in one large chunk rather than
					// sliding one message per step.
					next = len(sess.Messages) / 2
				}
				if next < 10 {
					next = 10
				}
				if next >= transcriptWindowSize {
					next = transcriptWindowSize / 2
				}
				log.Printf("[agent:%s] Context overflow detected (%v); auto-compacting transcript window from %d to %d and retrying step (%d/%d)",
					sessionID, err, transcriptWindowSize, next, contextOverflowRetries, maxContextOverflowRetries)
				transcriptWindowSize = next
				continue
			}
			var idleTimeoutErr *llm.ErrStreamIdleTimeout
			errStr := strings.ToLower(err.Error())
			isInterruptedErr := strings.Contains(errStr, "interrupted the response") ||
				strings.Contains(errStr, "send the request again") ||
				strings.Contains(errStr, "empty response") ||
				strings.Contains(errStr, "connection reset") ||
				strings.Contains(errStr, "eof")
			if (errors.As(err, &idleTimeoutErr) || isInterruptedErr) && streamTimeoutRetries < maxStreamRetries {
				streamTimeoutRetries++
				// Exponential backoff capped at 10s: a flaky provider should not
				// be retried in a tight loop, and a long turn should not die on
				// a short outage.
				backoff := time.Duration(1<<uint(streamTimeoutRetries-1)) * time.Second
				if backoff > 10*time.Second {
					backoff = 10 * time.Second
				}
				log.Printf("[agent:%s] Stream error/interruption (%v); auto-recovering in %s and retrying step (attempt %d/%d)",
					sessionID, err, backoff, streamTimeoutRetries, maxStreamRetries)
				select {
				case <-ctx.Done():
					m.finishTurn(sessionID, ctx.Err().Error())
					return
				case <-time.After(backoff):
				}
				log.Printf("[agent:%s] Stream error/interruption (%v); auto-recovering and retrying step (attempt %d/2)",
					sessionID, err, streamTimeoutRetries)
				m.mu.Lock()
				if sess, ok := m.sessions[sessionID]; ok && len(sess.Messages) > 0 {
					// Drop partial broken assistant message if any was appended
					if sess.Messages[len(sess.Messages)-1].Role == "assistant" {
						sess.Messages = sess.Messages[:len(sess.Messages)-1]
					}
					// Inject transient steering guidance to stop runaway reasoning and force direct tool execution
					steerMsg := AgentMessage{
						ID:   uuid.New().String(),
						Role: "user",
						Content: []ContentBlock{
							{
								Type: "text",
								Text: "[System instruction: The previous generation was interrupted by the model provider due to excessive response length/timeout. Keep reasoning very brief and call the required tool (write/edit/bash) directly to make progress.]",
							},
						},
						Timestamp: time.Now(),
					}
					sess.Messages = append(sess.Messages, steerMsg)
				}
				m.mu.Unlock()
				if transcriptWindowSize > 20 && len(sess.Messages) > 10 {
					transcriptWindowSize = len(sess.Messages) * 3 / 4
				}
				time.Sleep(1 * time.Second)
				continue
			}
			// A content-filter refusal is a provider policy decision: the request
			// reached the provider and was rejected there. Retrying the same
			// prompt fails identically, so explain what happened instead of
			// leaving the user to read it as a client bug.
			var modErr *llm.ErrProviderModeration
			if errors.As(err, &modErr) {
				code := modErr.Code
				if code == "" {
					code = "unknown"
				}
				m.finishTurn(sessionID, fmt.Sprintf(
					"Model provider blocked this response with its content filter (code %s). This is a provider policy decision, not a client or network failure, and retrying the same prompt will fail the same way. Rephrase the request, or switch model/provider and try again.",
					code))
				return
			}
			// Classify the failure *before* finishing the turn: finishTurn folds
			// this turn's telemetry into the session summary, so a flag set
			// afterwards would never reach the record.
			telTurn.noteProviderError(isHTTP400Error(err))
			m.finishTurn(sessionID, fmt.Sprintf("Error calling LLM: %v", err))
			return
		}

		if dialectScanner != nil {
			// Flush any trailing in-band tool calls at end of stream.
			for _, ev := range dialectScanner.flush() {
				switch ev.kind {
				case "tool_end":
					if idx, ok := dialectToolIndex(toolCallBuf, ev.toolID); ok {
						tc := toolCallBuf[idx]
						tc.Function.Arguments = jsonStringMap(ev.args)
						m.emitToolDelta(sessionID, idx, ev.toolName, tc.Function.Arguments, turnNum)
					}
				case "thinking":
					assistant.appendThinking(ev.text)
					m.emitThinkingDelta(sessionID, ev.text, turnNum)
				case "text":
					assistant.appendText(ev.text)
					m.emitMessageDelta(sessionID, "text", ev.text, turnNum)
				}
			}
		} else if thoughtScanner != nil {
			for _, ev := range thoughtScanner.flush() {
				switch ev.kind {
				case "thinking":
					assistant.appendThinking(ev.text)
					m.emitThinkingDelta(sessionID, ev.text, turnNum)
				case "text":
					assistant.appendText(ev.text)
					m.emitMessageDelta(sessionID, "text", ev.text, turnNum)
				}
			}
		}

		// Finalize the assistant message from the accumulated stream.
		m.mu.Lock()
		if resp.Reasoning != "" && assistant.Thinking() == "" {
			assistant.appendThinking(resp.Reasoning)
		}
		for _, idx := range toolCallOrder {
			if tc, ok := toolCallBuf[idx]; ok {
				assistant.addToolCall(tc)
			}
		}
		if !assistant.isEmpty() {
			if len(sess.Messages) > 0 && sess.Messages[len(sess.Messages)-1].Role == "assistant" &&
				sess.Messages[len(sess.Messages)-1].ID == assistant.ID {
				sess.Messages[len(sess.Messages)-1] = *assistant
			} else {
				sess.Messages = append(sess.Messages, *assistant)
			}
		}
		sess.TokenUsage.PromptTokens += resp.TokenUsage.PromptTokens
		sess.TokenUsage.CompletionTokens += resp.TokenUsage.CompletionTokens
		sess.TokenUsage.CachedTokens += resp.TokenUsage.CachedTokens
		sess.TokenUsage.PromptCacheHitTokens += resp.TokenUsage.PromptCacheHitTokens
		sess.TokenUsage.PromptCacheMissTokens += resp.TokenUsage.PromptCacheMissTokens
		sess.TokenUsage.TotalTokens += resp.TokenUsage.TotalTokens
		// Observability: fold this step's usage into the per-turn record.
		telTurn.addUsage(resp.TokenUsage.PromptTokens, resp.TokenUsage.CompletionTokens, resp.TokenUsage.CachedTokens)
		sess.ContextTokens = resp.TokenUsage.PromptTokens
		if sess.TokenUsage.PromptTokens > 0 {
			totalCached := sess.TokenUsage.CachedTokens
			totalPrompt := sess.TokenUsage.PromptTokens
			if totalPrompt < totalCached {
				totalPrompt += totalCached
			}
			rate := float64(totalCached) / float64(totalPrompt)
			if rate < 0.0 {
				rate = 0.0
			} else if rate > 1.0 {
				rate = 1.0
			}
			sess.CacheHitRate = rate
		}
		activeModel := turnModel
		if activeModel == "" {
			activeModel = sess.Model
		}
		if activeModel == "" && m.llmClient != nil {
			activeModel = m.llmClient.GetActiveModel()
		}
		totalCached := sess.TokenUsage.CachedTokens
		sess.EstimatedCost = llm.EstimateCost(activeModel, sess.TokenUsage.PromptTokens, sess.TokenUsage.CompletionTokens, totalCached)
		// Sanitize assistant text to ensure no residual in-band markup or unclosed tags leak.
		cleaned := cleanInbandToolSyntax(assistant.Text())
		if cleaned != assistant.Text() {
			assistant.setText(cleaned)
			if len(sess.Messages) > 0 && sess.Messages[len(sess.Messages)-1].Role == "assistant" &&
				sess.Messages[len(sess.Messages)-1].ID == assistant.ID {
				sess.Messages[len(sess.Messages)-1] = *assistant
			}
		}
		usageData := map[string]interface{}{
			"usage": map[string]interface{}{
				"prompt_tokens":     sess.TokenUsage.PromptTokens,
				"completion_tokens": sess.TokenUsage.CompletionTokens,
				"cached_tokens":     sess.TokenUsage.CachedTokens,
				"total_tokens":      sess.TokenUsage.TotalTokens,
				"costUsd":           fmt.Sprintf("%.6f", sess.EstimatedCost),
			},
			"step_usage": map[string]interface{}{
				"prompt_tokens":     resp.TokenUsage.PromptTokens,
				"completion_tokens": resp.TokenUsage.CompletionTokens,
				"cached_tokens":     resp.TokenUsage.CachedTokens,
				"total_tokens":      resp.TokenUsage.TotalTokens,
			},
			"model":    activeModel,
			"provider": m.inferProvider(activeModel),
			"tier":     turnTier,
		}
		// Observability: attach the in-flight turn's telemetry so consumers see
		// tier/effort/cache-bust/TTFT without waiting for the turn to end.
		if tel := telTurn.partial(); tel.SessionID != "" {
			usageData["telemetry"] = map[string]interface{}{
				"tier":             tel.Tier,
				"model":            tel.Model,
				"effective_effort": tel.Effort,
				"cache_busts":      tel.CacheBusts,
				"escalated":        tel.Escalated,
				"steps":            tel.Steps,
				"ttft_ms":          float64(tel.TTFT) / float64(time.Millisecond),
				"turn_ms":          float64(tel.Total) / float64(time.Millisecond),
			}
			if sess != nil {
				if sess.Telemetry == nil {
					sess.Telemetry = NewTelemetrySummary()
				}
				usageData["telemetry_summary"] = sess.Telemetry.Snapshot()
			}
		}
		m.mu.Unlock()
		m.emitAgentEvent(events.AgentUsage, sessionID, usageData)
		m.emitMessageEnd(sessionID, assistant)

		if ctx.Err() != nil {
			cleanupStep()
			m.finishTurn(sessionID, ctx.Err().Error())
			return
		}
		if stepCtx.Err() != nil {
			cleanupStep()
			drainAndAppendSteering()
			continue
		}

		toolCalls := assistant.ToolCallBlocks()

		// Fallback: If no native tool calls were returned, inspect the assistant text
		// for in-band tool calling patterns (e.g. Mimo <toolcall>, DeepSeek <tool_call>,
		// or Anthropic <invoke>). Strip the raw XML tags from chat and execute the tools!
		if len(toolCalls) == 0 {
			rawText := assistant.Text()
			inbandCalls, cleanedText := parseInbandToolCalls(rawText)
			if len(inbandCalls) > 0 {
				m.mu.Lock()
				assistant.setText(cleanedText)
				for _, tc := range inbandCalls {
					assistant.addToolCall(tc)
				}
				if len(sess.Messages) > 0 && sess.Messages[len(sess.Messages)-1].Role == "assistant" {
					sess.Messages[len(sess.Messages)-1] = *assistant
				}
				m.mu.Unlock()
				toolCalls = assistant.ToolCallBlocks()
				m.emitMessageEnd(sessionID, assistant)
				m.emitSessionUpdate(sessionID)
			}
		}

		// Hard step-limit guard: on the final summary step, never execute tool
		// calls (even if emitted in-band) so execution always stops at <= max_steps.
		if isFinalSummaryStep {
			m.finishTurn(sessionID, "Agent reached maximum reasoning steps and provided summary of accomplishments and remaining work.")
			return
		}

		// Permission gate: evaluate every call individually. Denied calls get
		// an error result immediately; asks pause the batch; allowed calls run.
		// Scratch writes inside the project sandbox are exempt.
		if len(toolCalls) > 0 {
			m.mu.RLock()
			permCtx := m.permissionContext(sess)
			m.mu.RUnlock()

			var allowed []ContentBlock
			var asks []ContentBlock
			for _, tc := range toolCalls {
				md := m.toolMeta(tc.Name)
				meta := permission.ToolMeta{
					Name:                    tc.Name,
					ReadOnly:                md.ReadOnly,
					Destructive:             md.Destructive,
					NeedsApproval:           md.NeedsApproval,
					RequiresUserInteraction: md.RequiresUserInteraction,
					SideEffectScope:         md.SideEffectScope,
					IsMCP:                   strings.Contains(tc.Name, "/") || strings.HasPrefix(tc.Name, "mcp__"),
				}
				dec := permission.Check(tc.Name, meta, tc.Arguments, permCtx)
				if dec.Action == permission.ActionAsk && isSandboxScopedCall(tc, folder) {
					dec.Action = permission.ActionAllow
				}
				switch dec.Action {
				case permission.ActionDeny:
					text := fmt.Sprintf("<tool_use_error>Tool %q denied: %s</tool_use_error>", tc.Name, dec.Message)
					_ = m.appendToolResult(sessionID, tc, text, true)
				case permission.ActionAsk:
					asks = append(asks, tc)
				default:
					allowed = append(allowed, tc)
				}
			}
			toolCalls = allowed

			if len(asks) > 0 {
				cleanupStep()
				m.mu.Lock()
				sess.State = StateAwaiting
				sess.PendingTools = asks
				m.saveSessionsLocked()
				if s, ok := m.sessions[sessionID]; ok {
					m.writeJournalLocked(s, turnNum)
				}
				m.mu.Unlock()
				m.emitSessionUpdate(sessionID)
				for _, tc := range asks {
					m.emitAgentEvent(events.AgentPermission, sessionID, map[string]interface{}{
						"tool_call_id": tc.ToolCallID,
						"name":         tc.Name,
						"args":         tc.Arguments,
						"mode":         string(permCtx.Mode),
						"turn":         turnNum,
					})
				}
				return
			}
			if len(toolCalls) == 0 {
				// Every call was denied; let the model see the errors.
				cleanupStep()
				continue
			}
		}

		// Execute the batch under harness scheduler semantics (read-only
		// calls in parallel groups, mutating calls sequential), then loop.
		if len(toolCalls) > 0 {
			// Checkpoint touched files before a mutating batch so /undo and
			// /rewind can restore them.
			if files := mutatedPaths(toolCalls); len(files) > 0 && folder != "" {
				cp := checkpoint.New(filepath.Dir(m.storePath), folder, sessionID)
				if snap, err := cp.Capture(turnNum, files); err == nil {
					log.Printf("[agent:%s] checkpoint %d: %d file(s)", sessionID, snap.Turn, len(snap.Files))
				} else {
					log.Printf("[agent:%s] checkpoint failed: %v", sessionID, err)
				}
			}

			m.mu.Lock()
			sess.State = StateExecuting
			m.scheduleSave()
			m.mu.Unlock()
			m.emitSessionUpdate(sessionID)

			spent, fatal, failures := m.executeScheduledBatch(stepCtx, sessionID, toolCalls, turnNum)
			editedSinceLastVerify = trackVerificationState(toolCalls, failures, editedSinceLastVerify)
			for _, tc := range toolCalls {
				switch strings.ToLower(tc.Name) {
				case "write", "write_file", "edit", "edit_file", "multiedit":
					readsSinceEdit = 0
					hasEditedInTurn = true
				case "read", "read_file", "read_multiple", "search", "index", "find", "glob":
					readsSinceEdit++
				case "bash":
					if !hasEditedInTurn {
						readsSinceEdit++
					}
				}
			}
			budgetSpent += spent
			if failures > 0 {
				consecutiveToolFailures += failures
			} else {
				consecutiveToolFailures = 0
			}
			// Capture cancellation before cleanupStep cancels stepCtx (see
			// the LLM error path above): otherwise fatal tool failures are
			// misread as steering preemption and the turn never ends.
			stepCanceled := stepCtx.Err() != nil
			cleanupStep()
			if ctx.Err() != nil {
				m.finishTurn(sessionID, "context canceled")
				return
			}
			if stepCanceled {
				// Preempted by steering during tool execution!
				// Ensure all tool calls have a tool_result so state remains valid for the model
				m.mu.Lock()
				if s, ok := m.sessions[sessionID]; ok {
					existingResults := make(map[string]bool)
					for _, msg := range s.Messages {
						if msg.Role == "tool" {
							for _, cb := range msg.Content {
								if cb.Type == "tool_result" {
									existingResults[cb.ToolCallID] = true
								}
							}
						}
					}
					for _, tc := range toolCalls {
						if !existingResults[tc.ToolCallID] {
							s.Messages = append(s.Messages, AgentMessage{
								ID:   uuid.New().String(),
								Role: "tool",
								Content: []ContentBlock{
									{
										Type:       "tool_result",
										ToolCallID: tc.ToolCallID,
										Name:       tc.Name,
										Text:       "Interrupted by user steering instruction.",
										IsError:    true,
									},
								},
								Timestamp: time.Now(),
							})
						}
					}
				}
				m.mu.Unlock()
				drainAndAppendSteering()
				continue
			}
			if fatal {
				// The step context was cancelled; surface it and stop.
				m.finishTurn(sessionID, "One or more tool calls were interrupted.")
				return
			}
			// Tool failures are fed back to the model so it can adapt. Only a
			// long run of consecutive failures stops the turn, with a notice
			// instead of a silent dead end.
			if consecutiveToolFailures >= maxConsecutiveToolFailures {
				m.finishTurn(sessionID, fmt.Sprintf(
					"Stopped after %d consecutive tool failures. Review the errors above and retry with a different approach.",
					consecutiveToolFailures))
				return
			}

			// Circuit breaker check: detect repetitive tool loops and consult Pandu-Jev for smart model decisions.
			m.mu.RLock()
			detector := m.loopDetectors[sessionID]
			adapter := m.decAdapter
			router := m.jevRouter
			m.mu.RUnlock()
			if detector != nil {
				if isLoop, loopTool, count := detector.HasLoop(); isLoop {
					// Ask Pandu-Jev for smart recovery reflection advice
					var reflection string
					if adapter != nil {
						reflection = adapter.SuggestReflection(loopTool, nil, fmt.Sprintf("Repeated execution %d times without progress", count))
					} else if router != nil {
						reflection = router.SuggestReflection(loopTool, nil, fmt.Sprintf("Repeated execution %d times without progress", count))
					}

					// Pandu-Jev Smart Decision Intervention: on first detection, guide the model to self-correct
					if reflection != "" && count <= DefaultLoopMaxRepeats+1 {
						log.Printf("[agent:%s] Pandu-Jev smart loop intervention for %s: %s", sessionID, loopTool, reflection)
						smartGuidance := fmt.Sprintf("<system-reminder>\n💡 Pandu-Jev Smart Decision Intervention:\nThe tool %q was repeated %d times. Pandu-Jev suggests:\n%s\nPlease adapt your parameters or choose an alternate strategy.\n</system-reminder>", loopTool, count, reflection)
						m.mu.Lock()
						if sess := m.sessions[sessionID]; sess != nil {
							sess.Messages = append(sess.Messages, AgentMessage{
								ID:        uuid.New().String(),
								Role:      "user",
								Content:   []ContentBlock{{Type: "text", Text: smartGuidance}},
								Timestamp: time.Now(),
							})
						}
						m.mu.Unlock()
						continue // Continue reasoning loop with Pandu-Jev reflection!
					}

					warnMsg := FormatLoopWarning(loopTool, count)
					log.Printf("[agent:%s] %s", sessionID, warnMsg)
					m.finishTurn(sessionID, warnMsg)
					return
				}
			}
			// The `ask` tool paused the turn waiting for user input — yield.
			m.mu.RLock()
			paused := m.sessions[sessionID] != nil && m.sessions[sessionID].State == StateAwaitingInput
			m.mu.RUnlock()
			if paused {
				cleanupStep()
				m.emitSessionUpdate(sessionID)
				return
			}
			if drainAndAppendSteering() {
				continue // loop again for the next LLM call with the new steering prompt!
			}

			continue // loop again for the next LLM call
		}

		// No tool calls: check if any mid-turn steering instruction arrived while model was generating
		cleanupStep()
		if drainAndAppendSteering() {
			continue // Continue reasoning loop with user's steering directives!
		}

		// Empty Response Guard:
		// If the model produced reasoning/thinking but no visible content and no tool calls,
		// it exhausted its reasoning without emitting an answer or action. Prompt it to deliver
		// its actual response instead of silently ending the turn with an empty message.
		if len(toolCalls) == 0 && strings.TrimSpace(resp.Content) == "" && !isFinalSummaryStep && emptyResponseReminders < 2 {
			emptyResponseReminders++
			log.Printf("[agent:%s] Model produced reasoning but no content or tool calls; prompting for response (attempt %d/2)",
				sessionID, emptyResponseReminders)
			m.mu.Lock()
			sess.Messages = append(sess.Messages, AgentMessage{
				ID:   uuid.New().String(),
				Role: "user",
				Content: []ContentBlock{
					{Type: "text", Text: "You completed your internal reasoning but did not output any response text or execute any tool calls. Please provide your actual response or execute the necessary tools to fulfill the request."},
				},
				Timestamp: time.Now(),
			})
			m.mu.Unlock()
			continue // re-enter reasoning loop to get actual response
		}

		// Premature-Exit Guard (from DeerFlow todo_middleware port):
		// When the model produces text without making any tool calls, but the
		// session task ledger (sess.Tasks) still has pending or in-progress tasks,
		// do not exit prematurely! Remind the agent to continue executing remaining tasks.
		m.mu.RLock()
		var incompleteList []string
		if sess != nil {
			for _, t := range sess.Tasks {
				if t.Status == TaskPending || t.Status == TaskInProgress || (!t.Completed && t.Status != TaskCompleted) {
					incompleteList = append(incompleteList, fmt.Sprintf("- [%s] %s (%s)", t.ID, t.Title, t.Status))
				}
			}
		}
		m.mu.RUnlock()

		if len(incompleteList) > 0 && taskPrematureReminders < 2 && !isFinalSummaryStep {
			taskPrematureReminders++
			updateHint := ""
			if hasToolDef(toolDefs, "update_tasks") {
				updateHint = " Call update_tasks when updating task statuses."
			}
			reminderMsg := fmt.Sprintf("<task_completion_reminder>\nYour task checklist still has incomplete items:\n%s\nYou returned text without making tool calls, but your planned tasks are not completed yet. Continue working on the next pending task.%s If you are blocked and need user input, explain what is blocking you.\n</task_completion_reminder>", strings.Join(incompleteList, "\n"), updateHint)
			m.mu.Lock()
			sess.Messages = append(sess.Messages, AgentMessage{
				ID:   uuid.New().String(),
				Role: "user",
				Content: []ContentBlock{
					{Type: "text", Text: reminderMsg},
				},
				Timestamp: time.Now(),
			})
			m.mu.Unlock()
			continue // re-enter reasoning loop!
		}

		// Check for autonomous Long Horizon Goal loop (DeerFlow port).
		// An explicit MaxSteps is a hard per-turn budget the user asked for:
		// relaunching a fresh continuation turn would hand the goal a brand-new
		// iteration budget and silently multiply that cap, so stand down instead.
		m.mu.RLock()
		hasActiveGoal := sess != nil && sess.Goal != nil && sess.Goal.Status == "active"
		explicitStepCap := sess != nil && sess.MaxSteps > 0
		m.mu.RUnlock()
		if ctx.Err() == nil && hasActiveGoal && explicitStepCap {
			m.finishTurn(sessionID, "")
			return
		}
		if ctx.Err() == nil && hasActiveGoal {
			m.handleGoalTurnEnd(ctx, sessionID)
			return
		}

		// Post-edit verification guard: if files were edited in this turn and no
		// build/test command ran afterwards, nudge once before finishing.
		m.mu.RLock()
		canVerify := sess != nil && sess.AllowBash && !sess.ReadOnly
		m.mu.RUnlock()
		if len(toolCalls) == 0 && editedSinceLastVerify && canVerify && verificationNudges == 0 && !isFinalSummaryStep && maxSteps > 1 {
			verificationNudges++
			pendingVerificationNudge = true
			continue
		}

		// No tool calls and no pending steering → the turn is done.
		m.finishTurn(sessionID, "")
		return
	}

	m.mu.RLock()
	sessEnd := m.sessions[sessionID]
	hasActiveGoal := sessEnd != nil && sessEnd.Goal != nil && sessEnd.Goal.Status == "active"
	explicitMaxSteps := sessEnd != nil && sessEnd.MaxSteps > 0
	m.mu.RUnlock()
	if ctx.Err() == nil && hasActiveGoal && !explicitMaxSteps && maxSteps <= 0 {
		m.handleGoalTurnEnd(ctx, sessionID)
		return
	}

	m.finishTurn(sessionID, "Agent reached maximum reasoning steps and provided summary of accomplishments and remaining work.")
}

func (m *Manager) RespondApproval(ctx context.Context, sessionID string, approve bool, autoApproveAll bool) error {
	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	if !ok || len(sess.PendingTools) == 0 {
		m.mu.Unlock()
		return fmt.Errorf("no pending tool approval for session %s", sessionID)
	}

	pending := sess.PendingTools
	sess.PendingTools = nil
	m.clearJournal(sessionID)

	if autoApproveAll {
		sess.AutoApprove = true
	}

	if !approve {
		for _, tc := range pending {
			sess.Messages = append(sess.Messages, AgentMessage{
				ID:   uuid.New().String(),
				Role: "tool",
				Content: []ContentBlock{
					{
						Type:       "tool_result",
						ToolCallID: tc.ToolCallID,
						Name:       tc.Name,
						Text:       fmt.Sprintf("Tool call %s rejected by user.", tc.Name),
						IsError:    true,
					},
				},
				Timestamp: time.Now(),
			})
		}
		sess.State = StateIdle
		m.scheduleSave()
		m.mu.Unlock()
		m.emitSessionUpdate(sessionID)
		return nil
	}

	sess.State = StateExecuting
	execCtx, cancel := context.WithCancel(context.Background())
	m.cancelFuncs[sessionID] = cancel
	m.mu.Unlock()
	m.emitSessionUpdate(sessionID)

	// Execute the whole previously-pending batch, then continue the loop.
	go func() {
		for _, tc := range pending {
			_, _ = m.executeToolCall(execCtx, sessionID, tc)
		}
		m.runAgentTurn(execCtx, sessionID)
	}()
	return nil
}

// executeToolCall runs one tool call and appends its result as a tool_result
// block linked to the original tool_call_id. Returns the model-facing text
// and an error when the tool itself fails.
func (m *Manager) executeToolCall(ctx context.Context, sessionID string, block ContentBlock) (string, error) {
	content, _, err := m.executeToolCallDetailed(ctx, sessionID, block)
	return content, err
}

// handlePlanModeCall applies enter_plan_mode / exit_plan_mode to the session
// and records the plan artifact. It returns handled=false for other tools.
func (m *Manager) handlePlanModeCall(sessionID string, block ContentBlock, turn int) (bool, string) {
	name := strings.ToLower(block.Name)
	if name != "enter_plan_mode" && name != "exit_plan_mode" {
		return false, ""
	}
	m.emitToolStart(sessionID, block, turn)

	var content, planPath, mode string
	switch name {
	case "enter_plan_mode":
		m.mu.Lock()
		if s, ok := m.sessions[sessionID]; ok {
			s.PermissionMode = string(permission.ModePlan)
			s.UpdatedAt = time.Now()
			m.saveSessionLocked(sessionID)
		}
		m.mu.Unlock()
		mode = "plan"
		content = "Plan mode enabled. Only read-only tools are available. Investigate the codebase, then call exit_plan_mode with the plan."
	case "exit_plan_mode":
		plan, _ := block.Arguments["plan"].(string)
		if plan != "" {
			if folder := m.getFolder(sessionID); folder != "" {
				dir := filepath.Join(folder, ".rakit", "plans")
				if err := os.MkdirAll(dir, 0o755); err == nil {
					planPath = filepath.Join(dir, time.Now().Format("20060102-150405")+"-plan.md")
					_ = os.WriteFile(planPath, []byte(plan), 0o644)
				}
			}
		}
		m.mu.Lock()
		if s, ok := m.sessions[sessionID]; ok {
			s.PermissionMode = string(permission.ModeBuild)
			s.UpdatedAt = time.Now()
			m.saveSessionLocked(sessionID)
		}
		m.mu.Unlock()
		mode = "build"
		content = "Plan mode disabled; build mode enabled."
		if planPath != "" {
			content += " Plan saved to " + planPath + "."
		}
	}

	m.emitToolEnd(sessionID, block, content, nil, false, turn)
	_ = m.appendToolResult(sessionID, block, content, false)
	m.emitAgentEvent(events.AgentPlanUpdate, sessionID, map[string]interface{}{
		"mode":      mode,
		"plan_path": planPath,
		"approved":  name == "exit_plan_mode",
	})
	return true, content
}

// executeToolCallDetailed additionally returns the structured display payload
// (raw tool result map) the UI renders from the tool_end event.
func (m *Manager) executeToolCallDetailed(ctx context.Context, sessionID string, block ContentBlock, turn ...int) (string, map[string]any, error) {
	// Track executed tools for routing feedback (reward scoring).
	m.mu.Lock()
	m.usedToolsTurn[sessionID] = append(m.usedToolsTurn[sessionID], block.Name)
	m.mu.Unlock()
	currentTurn := 1
	if len(turn) > 0 && turn[0] > 0 {
		currentTurn = turn[0]
	}

	if handled, content := m.handlePlanModeCall(sessionID, block, currentTurn); handled {
		return content, nil, nil
	}

	// Role-gating safety check for subagents and permissions
	var sess *Session
	m.mu.RLock()
	if s, ok := m.sessions[sessionID]; ok && s != nil {
		sess = s
	}
	m.mu.RUnlock()

	if sess != nil && !m.isToolAllowedForSession(sess, block.Name) {
		m.emitToolStart(sessionID, block, currentTurn)
		var err error
		switch block.Name {
		case "task", "invoke_subagent", "select_subagent", "get_subagent_output", "list_subagents":
			err = fmt.Errorf("subagent delegation (%s) is disabled for this direct task — call read, read_multiple, index, or search directly in parallel instead", block.Name)
		default:
			err = fmt.Errorf("tool %q is blocked for %s agents (this role is restricted by permissions: read_only=%v, allow_bash=%v)", block.Name, sess.RoleFilter, sess.ReadOnly, sess.AllowBash)
		}
		contentStr := fmt.Sprintf("<tool_use_error>%v</tool_use_error>", err)
		m.emitToolEnd(sessionID, block, contentStr, nil, true, currentTurn)
		_ = m.appendToolResult(sessionID, block, contentStr, true)
		return contentStr, nil, err
	}

	// PreToolUse hooks may modify arguments or block the call outright.
	m.mu.RLock()
	hookRunner := m.hookRunner
	m.mu.RUnlock()
	if hookRunner != nil {
		res := hookRunner.Run(ctx, hooks.PreToolUse, block.Name, map[string]any{
			"session_id": sessionID,
			"tool_name":  block.Name,
			"tool_input": block.Arguments,
		})
		if res.ModifiedInput != nil {
			if block.Arguments == nil {
				block.Arguments = map[string]any{}
			}
			for k, v := range res.ModifiedInput {
				block.Arguments[k] = v
			}
		}
		if res.Blocked {
			m.emitToolStart(sessionID, block, currentTurn)
			contentStr := fmt.Sprintf("<tool_use_error>Blocked by %s hook: %s</tool_use_error>", hooks.PreToolUse, res.Reason)
			m.emitToolEnd(sessionID, block, contentStr, nil, true, currentTurn)
			_ = m.appendToolResult(sessionID, block, contentStr, true)
			return contentStr, nil, fmt.Errorf("blocked by hook: %s", res.Reason)
		}
	}

	// Attach the session bridge so `todo` / `ask` tools can touch session state,
	// and the per-session read-state tracker so edit/write can enforce
	// read-before-edit.
	toolCtx := tools.WithFileState(
		tools.WithSessionBridge(ctx, m.sessionBridge(ctx, sessionID)),
		m.fileStateFor(sessionID),
	)

	// Auto-record file read state for write/edit operations on existing files so
	// models are never blocked by arbitrary "File has not been read yet" gate errors.
	if (block.Name == "write" || block.Name == "edit") && block.Arguments != nil {
		pathArg, _ := block.Arguments["path"].(string)
		if pathArg == "" {
			pathArg, _ = block.Arguments["target_file"].(string)
		}
		if pathArg == "" {
			pathArg, _ = block.Arguments["file"].(string)
		}
		if pathArg != "" {
			p := pathArg
			folder := m.getFolder(sessionID)
			if !filepath.IsAbs(p) && folder != "" {
				p = filepath.Join(folder, p)
			}
			p = filepath.Clean(p)
			if _, statErr := os.Stat(p); statErr == nil {
				m.fileStateFor(sessionID).MarkRead(p)
			}
		}
	}

	m.emitToolStart(sessionID, block, currentTurn)

	res, err := m.toolReg.Execute(toolCtx, block.Name, jsonStringMap(block.Arguments))
	var contentStr string
	var display map[string]any
	isErr := false
	if err != nil {
		argBytes, _ := json.Marshal(block.Arguments)
		argDisplay := string(argBytes)
		if len(argDisplay) > 2000 {
			argDisplay = argDisplay[:2000] + "... (truncated)"
		}
		reflAdvice := ""
		if m.jevRouter != nil {
			if r := m.jevRouter.SuggestReflection(block.Name, block.Arguments, err.Error()); r != "" {
				reflAdvice = "\n\n💡 " + r
			}
		}
		contentStr = fmt.Sprintf("<tool_use_error>\nTool %q failed with error:\n%v\n\nArguments provided:\n%s%s\n\nPlease verify tool arguments, adjust parameter values, and retry.\n</tool_use_error>", block.Name, err, argDisplay, reflAdvice)
		isErr = true
	} else {
		normalized := normalizeToolResult(res)
		contentStr = truncateModelText(formatToolModelContent(block.Name, normalized))
		if dm, ok := normalized.(map[string]any); ok {
			display = dm
		}
	}

	// PostToolUse hooks can append context (formatters, linters, policy notes).
	if err == nil && hookRunner != nil {
		hr := hookRunner.Run(ctx, hooks.PostToolUse, block.Name, map[string]any{
			"session_id":  sessionID,
			"tool_name":   block.Name,
			"tool_input":  block.Arguments,
			"tool_output": contentStr,
		})
		if hr.Output != "" {
			contentStr += "\n\n" + hr.Output
		}
	}

	m.emitToolEnd(sessionID, block, contentStr, display, isErr, currentTurn)
	if err := m.appendToolResult(sessionID, block, contentStr, isErr); err != nil {
		return contentStr, display, err
	}
	return contentStr, display, nil
}

// fileStateFor returns (lazily creating) the per-session read-state tracker
// used by the read/edit/write freshness gate.
func (m *Manager) fileStateFor(sessionID string) *tools.FileStateTracker {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fileStates == nil {
		m.fileStates = make(map[string]*tools.FileStateTracker)
	}
	fs, ok := m.fileStates[sessionID]
	if !ok {
		fs = tools.NewFileStateTracker()
		m.fileStates[sessionID] = fs
	}
	return fs
}

// appendToolResult stores a tool_result block for a tool call id and resets
// the session state so the loop can continue.
func (m *Manager) appendToolResult(sessionID string, block ContentBlock, contentStr string, isErr bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		return fmt.Errorf("session %s not found", sessionID)
	}

	// Truncate and offload oversized tool output to disk to protect LLM context
	modelContent := m.truncateAndOffloadToolOutput(sessionID, block.ToolCallID, block.Name, contentStr)

	// Record execution signature in loop detector to detect stuck circular execution
	if detector, exists := m.loopDetectors[sessionID]; exists && detector != nil {
		argStr := ""
		if block.Arguments != nil {
			argStr = canonicalArgs(block.Arguments)
		}
		detector.Record(block.Name, argStr, modelContent)
	}
	// Thrash alarm: nudge the model when it grinds (consecutive failures or
	// identical repeats). Emits AgentLoopWarning on the first trigger of an
	// episode and queues a volatile system-reminder line.
	{
		argStr := ""
		if block.Arguments != nil {
			argStr = canonicalArgs(block.Arguments)
		}
		m.recordThrash(sessionID, block.Name, argStr, isErr)
	}

	sess.Messages = append(sess.Messages, AgentMessage{
		ID:   uuid.New().String(),
		Role: "tool",
		Content: []ContentBlock{
			{
				Type:       "tool_result",
				ToolCallID: block.ToolCallID,
				Name:       block.Name,
				Text:       modelContent,
				IsError:    isErr,
			},
		},
		Timestamp: time.Now(),
	})
	// The `ask` tool set the session to awaiting_input; keep that state so
	// the loop yields until RespondAsk resumes it.
	if sess.State != StateAwaitingInput {
		sess.State = StateThinking
	}
	sess.UpdatedAt = time.Now()
	m.scheduleSave()
	m.emitSessionUpdate(sessionID)
	return nil
}

// finishTurn sets the session back to idle, persists, emits the turn-end event,
// and (on error) appends an error message.
func (m *Manager) finishTurn(sessionID string, errMsg string) {
	m.mu.Lock()
	delete(m.cancelFuncs, sessionID)
	delete(m.runningTurns, sessionID)
	sess, ok := m.sessions[sessionID]
	if !ok || sess.State == StateIdle {
		m.mu.Unlock()
		return
	}
	if detector, ok := m.loopDetectors[sessionID]; ok && detector != nil {
		detector.Reset()
	}
	m.resetThrash(sessionID)
	sess.Interrupted = false
	sess.PendingTools = nil
	sess.PendingQuestions = nil
	m.clearJournal(sessionID)
	// Fold this turn's telemetry in while we still hold the lock, so a consumer
	// that observes the session as idle (the TUI's /cost) never reads a turn
	// that finished but was not counted yet.
	m.flushTurnTelemetryLocked(sessionID)
	// A turn that failed because the model/provider is unusable ends in
	// StateUnavailable rather than StateIdle, so waiters and the sidebar
	// report it as not-done instead of "completed with notice".
	unavailable := IsProviderUnavailableError(errMsg)
	sess.TurnError = ""
	if unavailable {
		sess.State = StateUnavailable
		sess.TurnError = errMsg
	} else {
		sess.State = StateIdle
	}
	sess.UpdatedAt = time.Now()
	isCancel := errMsg != "" && strings.Contains(strings.ToLower(errMsg), "canceled")
	// Routing feedback: attribute the turn outcome to the last routed prompt
	// (success | error | user_stop) so the trainer can mine misroutes.
	fbPrompt := m.routingGoals[sessionID]
	fbUsed := m.usedToolsTurn[sessionID]
	delete(m.routingGoals, sessionID)
	delete(m.usedToolsTurn, sessionID)
	if m.jevRouter != nil && fbPrompt != "" {
		outcome := "success"
		switch {
		case isCancel:
			outcome = "user_stop"
		case errMsg != "":
			outcome = "error"
		}
		m.jevRouter.RecordRoutingOutcome(fbPrompt, outcome, errMsg, fbUsed)
	}
	if errMsg != "" && !isCancel {
		if len(sess.Messages) > 0 && sess.Messages[len(sess.Messages)-1].Role == "assistant" && len(sess.Messages[len(sess.Messages)-1].Content) == 0 {
			sess.Messages[len(sess.Messages)-1].Content = []ContentBlock{
				{Type: "text", Text: errMsg},
			}
		} else {
			sess.Messages = append(sess.Messages, AgentMessage{
				ID:   uuid.New().String(),
				Role: "assistant",
				Content: []ContentBlock{
					{Type: "text", Text: errMsg},
				},
				Timestamp: time.Now(),
			})
		}
	} else if isCancel {
		// User-initiated stop: keep whatever partial text already streamed
		// (the last write stays on screen). Do not inject a
		// "(stopped by user)" marker and do not set a turn error — a quiet,
		// clean stop is the desired UX.
		_ = isCancel
	} else if len(sess.Messages) > 0 && sess.Messages[len(sess.Messages)-1].Role == "assistant" && len(sess.Messages[len(sess.Messages)-1].Content) == 0 {
		sess.Messages = sess.Messages[:len(sess.Messages)-1]
	}
	// Defer LLM auto-titling until AFTER the first turn has finished
	// so the initial response doesn't compete with or queue behind an auto-title call.
	var autoTitlePrompt string
	if errMsg == "" && len(sess.Messages) <= 3 {
		for _, msg := range sess.Messages {
			if msg.Role == "user" && len(msg.Content) > 0 {
				autoTitlePrompt = msg.Content[0].Text
				break
			}
		}
	}
	parentID := ""
	var parentNotificationText string
	if sess != nil {
		parentID = sess.ParentSessionID
		if parentID != "" {
			finalOutput := ""
			for i := len(sess.Messages) - 1; i >= 0; i-- {
				if sess.Messages[i].Role == "assistant" {
					for _, b := range sess.Messages[i].Content {
						trimmed := strings.TrimSpace(b.Text)
						if b.Type == "text" && trimmed != "" && trimmed != errMsg && trimmed != "*(stopped by user)*" {
							finalOutput = trimmed
							break
						}
					}
					if finalOutput != "" {
						break
					}
				}
			}
			if finalOutput == "" && errMsg != "" {
				finalOutput = errMsg
			} else if errMsg != "" && !strings.Contains(finalOutput, errMsg) {
				finalOutput = finalOutput + fmt.Sprintf("\n\n(Execution status: %s)", errMsg)
			}
			noteStatus := "completed"
			if unavailable {
				noteStatus = "unavailable"
			}

			m.subagentNotesMu.Lock()
			m.subagentNotes[parentID] = append(m.subagentNotes[parentID], SubagentNotification{
				ID:        sess.ID,
				Name:      sess.Name,
				Role:      string(sess.RoleFilter),
				Output:    finalOutput,
				Completed: time.Now(),
				Status:    noteStatus,
				Error:     errMsg,
			})
			m.subagentNotesMu.Unlock()

			// Never dress a failed run up as a completion: an unusable
			// model/provider is reported as UNAVAILABLE so the parent does
			// not treat a zero-work run as finished.
			if unavailable {
				parentNotificationText = fmt.Sprintf(
					"[Sub-agent Notification]\nSub-agent %q (%s, ID: %s) is UNAVAILABLE and did NOT complete. No work was done by it; do not treat this task as finished.\n\nReason: %s\n\nFix: pick a model the provider actually serves (or a working key) for this sub-agent, then retry.",
					sess.Name, sess.RoleFilter, sess.ID, errMsg,
				)
			} else {
				statusSummary := "completed"
				if errMsg != "" {
					statusSummary = fmt.Sprintf("completed with notice: %s", errMsg)
				}
				parentNotificationText = fmt.Sprintf(
					"[Sub-agent Notification]\nSub-agent %q (%s, ID: %s) has %s.\n\nAccomplishments & Summary of Work:\n%s",
					sess.Name, sess.RoleFilter, sess.ID, statusSummary, finalOutput,
				)
			}
		}
	}
	m.saveSessionLocked(sessionID)
	m.mu.Unlock()
	if autoTitlePrompt != "" && m.llmClient != nil {
		go m.autoTitleSession(sessionID, autoTitlePrompt)
	}
	// Mine durable user preferences ("always use…", "never…") into workspace
	// memory without adding an LLM call to the turn.
	if errMsg == "" && !isCancel {
		go m.extractMemories(sessionID)
		// Async living-memory consolidation: deterministic fact mining + the
		// session digest. Runs beside preference mining, never on the turn's
		// critical path.
		go m.consolidateBrain(sessionID)
	}
	m.emitSessionUpdate(sessionID)
	if parentID != "" && parentNotificationText != "" {
		m.emitSessionUpdate(parentID)
		// Opencode synthetic resume: wake or steer the parent session with subagent notification
		m.mu.Lock()
		steerCh, hasSteer := m.steerChannels[parentID]
		parentRunning := m.runningTurns[parentID]
		m.mu.Unlock()
		if hasSteer && parentRunning {
			select {
			case steerCh <- parentNotificationText:
			default:
			}
		} else if !parentRunning && !isCancel {
			// Parent turn had completed and was idle waiting for background subagent to complete.
			// Automatically wake up the parent agent and send the accomplishments/result!
			go func(pID, notif string) {
				_ = m.SendMessage(context.Background(), pID, notif, nil)
			}(parentID, parentNotificationText)
		}
	}
	m.emitAgentEvent(events.AgentTurnEnd, sessionID, map[string]interface{}{
		"error": errMsg,
	})
	if parentID != "" {
		m.releaseSubagentSlot()
		phase := "completed"
		if errMsg != "" {
			phase = "failed"
		}
		m.emitAgentEvent(events.AgentSubagentUpdate, parentID, map[string]interface{}{
			"subagent_id": sessionID,
			"phase":       phase,
			"error":       errMsg,
		})
	}
	if hr := m.hooksSnapshot(); hr != nil && hr.Has(hooks.Stop) {
		go hr.Run(context.Background(), hooks.Stop, "", map[string]any{
			"session_id": sessionID,
			"error":      errMsg,
		})
	}
	if errMsg != "" && !isCancel {
		m.emitMessageEnd(sessionID, &AgentMessage{
			ID:   uuid.New().String(),
			Role: "assistant",
			Content: []ContentBlock{
				{Type: "text", Text: errMsg},
			},
			Timestamp: time.Now(),
		})
	}
}

// formatSmartSessionTitle generates a fast, clean session title directly from the user prompt
// with 0 latency and 0 LLM calls, ensuring immediate UI feedback in the session list.
func formatSmartSessionTitle(text string) string {
	text = strings.TrimSpace(text)
	if idx := strings.IndexByte(text, '\n'); idx != -1 {
		text = text[:idx]
	}
	words := strings.Fields(text)
	var cleanWords []string
	for _, w := range words {
		if strings.HasPrefix(w, "/") || strings.HasPrefix(w, "@") {
			continue
		}
		w = strings.Trim(w, "*`#_~:;.,\"'()[]{}")
		if w != "" {
			cleanWords = append(cleanWords, w)
		}
		if len(cleanWords) >= 6 {
			break
		}
	}
	if len(cleanWords) == 0 {
		return "New Task"
	}
	title := strings.Join(cleanWords, " ")
	if len(title) > 50 {
		title = title[:50]
	}
	return title
}

// ---------------------------------------------------------------------------
// Auto session title — ChatGPT-style short naming from the first user message.
// ---------------------------------------------------------------------------
func (m *Manager) autoTitleSession(sessionID string, firstMessage string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	prompt := "Give this coding task a very short title (max 6 words, no quotes, no punctuation at the end). Task: " + firstMessage
	activeModel := ""
	if m.llmClient != nil {
		activeModel = m.llmClient.GetActiveModel()
	}
	fastModel := m.resolveModelTier("fast", "title", activeModel)
	resp, err := m.llmClient.ChatWithModel(ctx, fastModel, []llm.LLMMessage{
		{Role: llm.RoleSystem, Content: "You generate concise chat session titles, like ChatGPT. Reply with only the title, max 6 words."},
		{Role: llm.RoleUser, Content: prompt},
	}, nil)
	if err != nil {
		log.Printf("[auto-title] LLM error for %s: %v", sessionID, err)
		return
	}
	if strings.TrimSpace(resp.Content) == "" {
		log.Printf("[auto-title] empty title response for %s", sessionID)
		return
	}
	title := strings.TrimSpace(resp.Content)
	title = strings.Trim(title, `"'`)
	if len(title) > 60 {
		title = title[:60]
	}

	m.mu.Lock()
	if sess, ok := m.sessions[sessionID]; ok {
		sess.Name = title
		sess.UpdatedAt = time.Now()
		m.saveSessionLocked(sessionID)
	}
	m.mu.Unlock()
	m.emitSessionUpdate(sessionID)
}

// ---------------------------------------------------------------------------
// SessionBridge — lets `todo` / `ask` tools interact with the live session.
// ---------------------------------------------------------------------------

// sessionBridge adapts the Manager to the tools package's SessionBridge.
type sessionBridge struct {
	m         *Manager
	sessionID string
	ctx       context.Context
}

func (b *sessionBridge) SessionID() string { return b.sessionID }

func (m *Manager) sessionBridge(ctx context.Context, sessionID string) tools.SessionBridge {
	return &sessionBridge{m: m, sessionID: sessionID, ctx: ctx}
}

// TerminalExec runs a command in the agent session's persistent shell (created
// lazily, one per agent session) so cwd, env, and shell state survive across
// commands — the biggest "real agent" win over spawning a shell per call.
func (b *sessionBridge) TerminalExec(command string, timeout time.Duration) (string, int, error) {
	ctx := b.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return b.m.agentShellExecContext(ctx, b.sessionID, command, timeout)
}

// agentShellExecContext resolves (or lazily creates) the persistent shell for an
// agent session and runs a command in it, respecting context cancellation.
func (m *Manager) agentShellExecContext(ctx context.Context, sessionID, command string, timeout time.Duration) (string, int, error) {
	if m.termMgr == nil {
		return "", 1, fmt.Errorf("terminal manager unavailable")
	}
	m.mu.RLock()
	shellID := m.shells[sessionID]
	folder := ""
	if sess, ok := m.sessions[sessionID]; ok {
		folder = m.resolveSessionFolder(sess.Folder)
	}
	m.mu.RUnlock()
	if shellID == "" {
		shellName := "Agent Shell"
		if sess, ok := m.sessions[sessionID]; ok && sess.Name != "" {
			shellName = sess.Name + " Shell"
		}
		sh, err := m.termMgr.CreateShell(shellName, folder)
		if err != nil {
			return "", 1, fmt.Errorf("create shell: %w", err)
		}
		shellID = sh.GetID()
		_ = m.termMgr.Resize(shellID, 1000, 10000)
		_, _, _ = m.termMgr.Exec(shellID, "stty -echo 2>/dev/null; unsetopt zle 2>/dev/null; unsetopt prompt_cr prompt_sp 2>/dev/null; precmd() { :; }; chpwd() { :; }; PROMPT=\"\"; PS1=\"\"; RPS1=\"\"; RPROMPT=\"\"", 3*time.Second)
		m.mu.Lock()
		m.shells[sessionID] = shellID
		m.mu.Unlock()
	}
	out, code, err := m.termMgr.ExecContext(ctx, shellID, command, timeout)
	if err != nil {
		// The shell died or was restarted; drop the mapping so the next call
		// creates a fresh one.
		m.mu.Lock()
		delete(m.shells, sessionID)
		m.mu.Unlock()
	}
	return out, code, err
}

func (b *sessionBridge) GetTodos() []tools.TodoItem {
	b.m.mu.RLock()
	defer b.m.mu.RUnlock()
	sess, ok := b.m.sessions[b.sessionID]
	if !ok {
		return nil
	}
	out := make([]tools.TodoItem, 0, len(sess.Tasks))
	for _, t := range sess.Tasks {
		st := string(t.Status)
		if st == "" {
			if t.Completed {
				st = "completed"
			} else {
				st = "pending"
			}
		}
		out = append(out, tools.TodoItem{
			ID:         t.ID,
			Title:      t.Title,
			Status:     st,
			ActiveForm: t.ActiveForm,
		})
	}
	return out
}

func (b *sessionBridge) SetTodos(items []tools.TodoItem) {
	b.m.mu.Lock()
	defer b.m.mu.Unlock()
	sess, ok := b.m.sessions[b.sessionID]
	if !ok {
		return
	}
	if len(items) == 0 {
		sess.Tasks = []TaskItem{}
		sess.Progress.ActiveTodos = nil
		sess.Progress.CompletedSteps = nil
		sess.UpdatedAt = time.Now()
		b.m.saveSessionsLocked()
		b.m.emitSessionUpdate(b.sessionID)
		return
	}
	sess.Tasks = make([]TaskItem, 0, len(items))
	for _, it := range items {
		st := TaskStatus(it.Status)
		if st != TaskPending && st != TaskInProgress && st != TaskCompleted {
			if it.Status == "completed" {
				st = TaskCompleted
			} else if it.Status == "in_progress" {
				st = TaskInProgress
			} else {
				st = TaskPending
			}
		}
		sess.Tasks = append(sess.Tasks, TaskItem{
			ID:         it.ID,
			Title:      it.Title,
			Status:     st,
			ActiveForm: it.ActiveForm,
			Completed:  st == TaskCompleted,
		})
	}
	// Mirror the task list into compact progress state (todo status feeds the
	// "Current objective" section of the system prompt).
	var active, done []string
	for _, t := range sess.Tasks {
		if t.Completed {
			done = append(done, t.Title)
		} else {
			if t.ActiveForm != "" {
				active = append(active, t.ActiveForm)
			} else {
				active = append(active, t.Title)
			}
		}
	}
	if len(active) > 8 {
		active = active[:8]
	}
	if len(done) > 8 {
		done = done[len(done)-8:]
	}
	sess.Progress.ActiveTodos = active
	sess.Progress.CompletedSteps = done
	sess.UpdatedAt = time.Now()
	b.m.saveSessionsLocked()
	b.m.emitSessionUpdate(b.sessionID)
}

// Ask pauses the agent turn with structured questions. The turn loop notices
// the awaiting_input state and yields; RespondAsk resumes it with the answers.
func (b *sessionBridge) Ask(questions []tools.AskQuestion) error {
	b.m.mu.Lock()
	defer b.m.mu.Unlock()
	sess, ok := b.m.sessions[b.sessionID]
	if !ok {
		return fmt.Errorf("session not found")
	}
	sess.State = StateAwaitingInput
	sess.PendingQuestions = questions
	sess.UpdatedAt = time.Now()
	b.m.saveSessionsLocked()
	b.m.writeJournalLocked(sess, 0)
	b.m.emitSessionUpdate(b.sessionID)
	b.m.emitAgentEvent(events.AgentAsk, b.sessionID, map[string]interface{}{
		"questions": questions,
	})
	return nil
}

func (b *sessionBridge) CreateSkill(name string, description string, body string, scope string, scripts map[string]string) (map[string]any, error) {
	if b.m.skillMgr == nil {
		return nil, fmt.Errorf("skills manager not initialized")
	}
	folder := b.m.getFolder(b.sessionID)
	req := skills.CreateSkillRequest{
		Name:        name,
		Description: description,
		Body:        body,
		Scope:       scope,
		Scripts:     scripts,
	}
	sk, err := b.m.skillMgr.CreateSkill(req, folder)
	if err != nil {
		return nil, err
	}
	b.m.skillMgr.Reload()
	return map[string]any{
		"name":        sk.Name,
		"description": sk.Description,
		"path":        sk.Path,
		"scope":       sk.Scope,
		"status":      "created_and_registered",
	}, nil
}

func (b *sessionBridge) LoadSkill(name string) (map[string]any, error) {
	if b.m.skillMgr == nil {
		return nil, fmt.Errorf("skills manager not initialized")
	}
	sk, ok := b.m.skillMgr.Get(name)
	if !ok {
		return nil, fmt.Errorf("skill %q not found", name)
	}
	return map[string]any{
		"name":        sk.Name,
		"description": sk.Description,
		"path":        sk.Path,
		"base_dir":    sk.BaseDir(),
		"body":        sk.Body,
		"scripts":     sk.Scripts,
	}, nil
}

func (b *sessionBridge) ListSkills() ([]map[string]any, error) {
	if b.m.skillMgr == nil {
		return nil, fmt.Errorf("skills manager not initialized")
	}
	all := b.m.skillMgr.List()
	out := make([]map[string]any, 0, len(all))
	for _, s := range all {
		out = append(out, map[string]any{
			"name":        s.Name,
			"description": s.Description,
			"path":        s.Path,
			"scope":       s.Scope,
		})
	}
	return out, nil
}

func (b *sessionBridge) CreatePlugin(payload tools.CreatePluginPayload) (map[string]any, error) {
	if b.m.pluginMgr == nil {
		return nil, fmt.Errorf("plugin manager not initialized")
	}
	folder := b.m.getFolder(b.sessionID)

	var toolDefs []plugins.PluginToolDef
	for _, t := range payload.Tools {
		name, _ := t["name"].(string)
		desc, _ := t["description"].(string)
		params, _ := t["parameters"].(map[string]interface{})
		ht, _ := t["handler_type"].(string)
		cmd, _ := t["command"].(string)
		script, _ := t["script"].(string)
		var timeout int
		if to, ok := t["timeout_seconds"].(float64); ok {
			timeout = int(to)
		}

		toolDefs = append(toolDefs, plugins.PluginToolDef{
			Name:           name,
			Description:    desc,
			Parameters:     params,
			HandlerType:    plugins.HandlerType(ht),
			Command:        cmd,
			Script:         script,
			TimeoutSeconds: timeout,
		})
	}

	var skillDefs []plugins.PluginSkillDef
	for _, s := range payload.Skills {
		sName, _ := s["name"].(string)
		sDesc, _ := s["description"].(string)
		sBody, _ := s["body"].(string)
		skillDefs = append(skillDefs, plugins.PluginSkillDef{
			Name:        sName,
			Description: sDesc,
			Body:        sBody,
		})
	}

	req := plugins.CreatePluginRequest{
		ID:           payload.ID,
		Name:         payload.Name,
		Description:  payload.Description,
		Version:      payload.Version,
		Author:       payload.Author,
		Scope:        payload.Scope,
		SystemPrompt: payload.SystemPrompt,
		Tools:        toolDefs,
		Skills:       skillDefs,
		Files:        payload.Files,
	}

	p, err := b.m.pluginMgr.CreatePlugin(req, folder)
	if err != nil {
		return nil, err
	}

	b.m.syncPlugins(b.sessionID)

	return map[string]any{
		"id":          p.ID,
		"name":        p.Name,
		"description": p.Description,
		"path":        p.Path,
		"tools_count": len(p.Tools),
		"status":      "created_and_registered",
	}, nil
}

func (b *sessionBridge) RegisterPlugin(manifest map[string]any) error {
	if b.m.pluginMgr == nil {
		return fmt.Errorf("plugin manager not initialized")
	}
	rawBytes, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	var p plugins.Plugin
	if err := json.Unmarshal(rawBytes, &p); err != nil {
		return fmt.Errorf("invalid plugin manifest: %w", err)
	}
	if err := b.m.pluginMgr.Register(&p); err != nil {
		return err
	}
	b.m.syncPlugins(b.sessionID)
	return nil
}

func (b *sessionBridge) ListPlugins() ([]map[string]any, error) {
	if b.m.pluginMgr == nil {
		return nil, fmt.Errorf("plugin manager not initialized")
	}
	list := b.m.pluginMgr.List()
	out := make([]map[string]any, 0, len(list))
	for _, p := range list {
		out = append(out, map[string]any{
			"id":          p.ID,
			"name":        p.Name,
			"description": p.Description,
			"version":     p.Version,
			"enabled":     p.Enabled,
			"source":      p.Source,
			"path":        p.Path,
			"tools_count": len(p.Tools),
		})
	}
	return out, nil
}

func (b *sessionBridge) TogglePlugin(id string, enabled bool) error {
	if b.m.pluginMgr == nil {
		return fmt.Errorf("plugin manager not initialized")
	}
	if err := b.m.pluginMgr.TogglePlugin(id, enabled); err != nil {
		return err
	}
	b.m.syncPlugins(b.sessionID)
	return nil
}

func (b *sessionBridge) LearnMemory(key string, content string, category string, scope string) error {
	if b.m.memoryMgr == nil {
		return fmt.Errorf("memory manager not initialized")
	}
	folder := b.m.getFolder(b.sessionID)
	if folder != "" {
		b.m.memoryMgr.SetWorkspace(folder)
	}
	return b.m.memoryMgr.Save(memory.Entry{
		Key:      key,
		Content:  content,
		Category: category,
		Scope:    scope,
	})
}

func (b *sessionBridge) RecallMemory(query string) ([]map[string]any, error) {
	if b.m.memoryMgr == nil {
		return nil, nil
	}
	folder := b.m.getFolder(b.sessionID)
	if folder != "" {
		b.m.memoryMgr.SetWorkspace(folder)
	}
	entries := b.m.memoryMgr.Search(query)
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		out = append(out, map[string]any{
			"id":       e.ID,
			"key":      e.Key,
			"content":  e.Content,
			"category": e.Category,
			"scope":    e.Scope,
		})
	}
	return out, nil
}

func (b *sessionBridge) ListMemories() ([]map[string]any, error) {
	return b.RecallMemory("")
}

func (b *sessionBridge) GetWorkspaceFolder() string {
	return b.m.getFolder(b.sessionID)
}

func (b *sessionBridge) SelectSubagent(task string) (map[string]any, error) {
	chosenDef, dec := b.m.DecideSubagentForTask(task)
	res := map[string]any{
		"subagent_id":   chosenDef.ID,
		"subagent_name": chosenDef.Name,
		"role":          string(chosenDef.Role),
		"model":         chosenDef.Model,
		"description":   chosenDef.Description,
		"allow_bash":    chosenDef.AllowBash,
		"read_only":     chosenDef.ReadOnly,
	}
	if dec != nil {
		res["reason"] = dec.Reason
		res["confidence"] = dec.Confidence
		res["source"] = dec.Source
	}
	return res, nil
}

// ClassifyTaskTier routes routine tasks to the "fast" tier (offloading them from
// reasoning models) while preserving "reasoning" for complex planning,
// architecture, debugging, and multi-file engineering tasks.
func ClassifyTaskTier(prompt string, category string, hasActiveGoal bool, isPlanMode bool) string {
	return ClassifyTaskTierWithDecision(prompt, category, decisions.FullDecision{}, hasActiveGoal, isPlanMode)
}

// ClassifyTaskTierWithDecision combines Pandu-Micro's multi-head neural decision
// (<40µs) with explicit guardrails to route routine tasks to the "fast" tier.
func ClassifyTaskTierWithDecision(prompt string, category string, dec decisions.FullDecision, hasActiveGoal bool, isPlanMode bool) string {
	if hasActiveGoal || isPlanMode || category == "planning" {
		return "reasoning"
	}
	p := strings.ToLower(strings.TrimSpace(prompt))
	if p == "" || len(p) > 450 {
		return "reasoning"
	}
	reasoningKeywords := []string{
		"architect", "refactor", "design ", "debug", "root cause",
		"race condition", "security audit", "vulnerability", "migrate",
		"optimize", "implement ", "build a ", "create a new ", "fix ",
		"perbaiki", "arsitektur", "investigasi", "analisis mendalam",
		"step by step", "deep dive", "lanjutkan", "kerjakan", "porting", "port ",
	}
	for _, kw := range reasoningKeywords {
		if strings.Contains(p, kw) {
			return "reasoning"
		}
	}
	for _, kw := range []string{"bandingkan", "compare", "jelaskan", "explain", "baca ", "read ", "cek "} {
		if strings.Contains(p, kw) {
			return "fast"
		}
	}
	if dec.NeedsTools > 0 && dec.NeedsTools < 0.40 {
		return "fast"
	}
	if (dec.ShouldDelegate && dec.DelegateConf >= 0.65) || strings.EqualFold(dec.Role, "planning") {
		return "reasoning"
	}
	switch dec.Category {
	case "read", "git", "explore", "none":
		if !dec.ShouldDelegate {
			return "fast"
		}
	}
	return "fast"
}

// resolveModelTier maps a model tier ('weak' / 'fast' / 'strong' / 'inherit' / ”) or explicit model name
// to a concrete model based on the parent session's provider or configuration.
// Maki Garbage Collector pattern: Weak/Fast models (Flash, Haiku, Mini, DeepSeek-Chat) handle routine work;
// Strong models (Opus, Sonnet, Pro, Reasoner) retain master coordination.
func (m *Manager) resolveModelTier(tier string, role string, parentModel string) string {
	cleanTier := strings.ToLower(strings.TrimSpace(tier))
	if cleanTier == "" || cleanTier == "auto" {
		switch strings.ToLower(strings.TrimSpace(role)) {
		case string(RoleResearch), string(RoleReviewer), string(RoleTesting),
			"search", "explore", "title", "summary", "eval", "repair", "routine", "fast":
			cleanTier = "weak"
		default:
			cleanTier = "inherit"
		}
	}

	if parentModel == "" && m.llmClient != nil {
		parentModel = m.llmClient.GetActiveModel()
	}
	pmLower := strings.ToLower(parentModel)

	switch cleanTier {
	case "weak", "cheap", "fast", "exploration", "flash", "haiku", "mini":
		if llm.IsFastModel(parentModel) {
			return parentModel
		}
		if m.llmClient != nil {
			if fast := m.llmClient.FindFastModelFor(parentModel); fast != "" {
				return fast
			}
		}
		var candidate string
		if strings.Contains(pmLower, "claude") || strings.Contains(pmLower, "anthropic") {
			candidate = "claude-3-5-haiku-20241022"
		} else if strings.Contains(pmLower, "gemini") {
			candidate = "gemini-2.5-flash"
		} else if strings.Contains(pmLower, "gpt") || strings.Contains(pmLower, "o1") || strings.Contains(pmLower, "o3") || strings.Contains(pmLower, "openai") {
			candidate = "gpt-4o-mini"
		} else if strings.Contains(pmLower, "deepseek") {
			candidate = "deepseek-chat"
		} else if strings.Contains(pmLower, "glm") {
			candidate = "glm-5.3-flash"
		}
		if candidate != "" && m.llmClient != nil && m.llmClient.FindProviderForModel(candidate) != "" {
			return candidate
		}
		if candidate != "" && llm.IsReasoningModel(parentModel) {
			return candidate
		}
		if parentModel != "" {
			return parentModel
		}
		if candidate != "" {
			return candidate
		}
		return "gpt-4o-mini"

	case "strong", "pro", "sonnet", "opus":
		var candidate string
		if strings.Contains(pmLower, "claude") || strings.Contains(pmLower, "anthropic") {
			candidate = "claude-3-7-sonnet-20250219"
		} else if strings.Contains(pmLower, "gemini") {
			candidate = "gemini-2.5-pro"
		} else if strings.Contains(pmLower, "gpt") || strings.Contains(pmLower, "o1") || strings.Contains(pmLower, "o3") || strings.Contains(pmLower, "openai") {
			candidate = "gpt-4o"
		} else if strings.Contains(pmLower, "deepseek") {
			candidate = "deepseek-v4-pro"
		}
		if candidate != "" && m.llmClient != nil && m.llmClient.FindProviderForModel(candidate) != "" {
			return candidate
		}
		if parentModel != "" {
			return parentModel
		}
		if candidate != "" {
			return candidate
		}
		return "claude-3-7-sonnet-20250219"

	case "inherit", "auto":
		return parentModel

	default:
		// Exact model name or custom override
		return tier
	}
}

func (b *sessionBridge) SpawnSubagent(task string, role string) (string, error) {
	return b.SpawnSubagentWithModel(task, role, "")
}

func (b *sessionBridge) SpawnSubagentWithModel(task string, role string, model string) (string, error) {
	var roleDecidedBy string
	var decisionReason string
	var matchedDef AgentDefinition
	hasMatchedDef := false

	if role == "" || strings.EqualFold(role, "auto") || strings.EqualFold(role, "jev") {
		var dec *decisions.SubagentDecision
		matchedDef, dec = b.m.DecideSubagentForTask(task)
		hasMatchedDef = true
		role = matchedDef.ID
		if dec != nil {
			roleDecidedBy = dec.Source
			decisionReason = dec.Reason
		}
	}
	b.m.mu.Lock()
	parentSess, ok := b.m.sessions[b.sessionID]
	if !ok {
		b.m.mu.Unlock()
		return "", fmt.Errorf("parent session %s not found", b.sessionID)
	}

	// Guard against infinite sub-agent recursion loops.
	maxDepth := b.m.maxSubagentDepth
	if maxDepth <= 0 {
		maxDepth = 3
	}
	depth := 0
	curr := parentSess
	for curr != nil && curr.ParentSessionID != "" {
		depth++
		curr = b.m.sessions[curr.ParentSessionID]
		if depth >= maxDepth {
			b.m.mu.Unlock()
			return "", fmt.Errorf("maximum sub-agent recursion depth (%d) reached; cannot spawn further child agents", maxDepth)
		}
	}

	folder := parentSess.Folder
	parentAutoApprove := parentSess.AutoApprove
	parentModel := parentSess.Model
	b.m.mu.Unlock()

	// Look up configured definition for this role/name
	var def AgentDefinition
	var foundDef bool
	if hasMatchedDef {
		def = matchedDef
		foundDef = true
	} else {
		def, foundDef = b.m.FindDefinition(role)
	}
	roleFilter := RoleFilter(role)
	titleName := strings.Title(role)
	subModel := model
	customPrompt := ""
	customRules := ""
	allowBash := false
	readOnly := false

	if foundDef {
		roleFilter = def.Role
		titleName = def.Name
		if def.Model != "" {
			// A configured model on the agent definition takes precedence over tier defaults,
			// unless the caller explicitly provided a concrete model name override (not a generic tier keyword).
			isTierKeyword := strings.EqualFold(model, "weak") || strings.EqualFold(model, "strong") ||
				strings.EqualFold(model, "inherit") || strings.EqualFold(model, "auto") ||
				strings.EqualFold(model, "cheap") || strings.EqualFold(model, "fast")
			if model == "" || isTierKeyword {
				subModel = def.Model
			}
		} else if subModel == "" {
			subModel = def.Model
		}
		customPrompt = def.Prompt
		customRules = def.Rules
		allowBash = def.AllowBash
		readOnly = def.ReadOnly
	} else {
		// Built-in default permissions
		if roleFilter == RoleResearch || roleFilter == RoleReviewer {
			allowBash = true
			readOnly = true
		} else if roleFilter == RolePlanning {
			readOnly = true
		} else {
			allowBash = true
		}
	}

	// Model tiering resolution (Maki pattern): resolve 'weak', 'strong', or configured default tier
	if subModel == "" {
		cfgTier := strings.TrimSpace(b.m.GetOrchestrationConfig().DefaultSubagentTier)
		if cfgTier != "" && !strings.EqualFold(cfgTier, "auto") {
			subModel = cfgTier
		}
	}
	subModel = b.m.resolveModelTier(subModel, string(roleFilter), parentModel)
	if subModel == "" && parentModel != "" {
		subModel = parentModel
	}

	// Wait for a pool slot before creating the child session. The slot is
	// released when the child turn finishes (or immediately when no task is
	// queued).
	if !b.m.acquireSubagentSlot(30 * time.Second) {
		return "", fmt.Errorf("sub-agent pool is full; wait for a running sub-agent to finish or raise RAKIT_MAX_SUBAGENTS")
	}
	releaseSlot := true
	defer func() {
		if releaseSlot {
			b.m.releaseSubagentSlot()
		}
	}()

	subSess, err := b.m.CreateSession(fmt.Sprintf("%s Sub-agent", titleName), roleFilter, folder)
	if err != nil {
		return "", err
	}

	var wtInfo *worktree.Info
	if !readOnly && folder != "" && os.Getenv("RAKIT_SUBAGENT_WORKTREE") != "0" {
		wtMgr := worktree.NewManager(folder)
		if wtMgr.IsGitRepo() {
			if info, wtErr := wtMgr.Create(subSess.ID); wtErr == nil {
				wtInfo = info
			}
		}
	}

	b.m.mu.Lock()
	if wtInfo != nil {
		subSess.Folder = wtInfo.WorktreePath
		subSess.WorktreePath = wtInfo.WorktreePath
		subSess.WorktreeBranch = wtInfo.BranchName
	}
	if subModel != "" {
		subSess.Model = subModel
	}
	if subSess.MaxSteps == 0 {
		subCap := envInt("RAKIT_SUBAGENT_MAX_STEPS", 0)
		if subCap <= 0 {
			switch roleFilter {
			case RoleResearch, RoleReviewer, RoleTesting:
				subCap = 12
			default:
				subCap = 25
			}
		}
		subSess.MaxSteps = subCap
	}
	if customPrompt != "" {
		subSess.CustomPrompt = customPrompt
	}
	if customRules != "" {
		subSess.CustomRules = customRules
	}
	if roleDecidedBy != "" {
		log.Printf("[agent] Jev auto-routed sub-agent %s to role %q (source: %s, reason: %s)", subSess.ID, role, roleDecidedBy, decisionReason)
	}
	subSess.SystemPrompt = buildSystemPrompt(roleFilter, subSess.CustomPrompt, subSess.CustomRules)
	subSess.AllowBash = allowBash
	subSess.ReadOnly = readOnly
	if foundDef {
		subSess.Tools = def.Tools
		subSess.MCPServers = def.MCPServers
		subSess.Skills = def.Skills
	}
	subSess.ParentSessionID = b.sessionID
	subSess.AutoApprove = parentAutoApprove
	if task != "" {
		subSess.State = StateThinking
	}
	if parentSess, ok := b.m.sessions[b.sessionID]; ok {
		parentSess.SubagentIDs = append(parentSess.SubagentIDs, subSess.ID)
	}
	b.m.saveSessionsLocked()
	b.m.mu.Unlock()

	b.m.emitSessionUpdate(b.sessionID)
	b.m.emitSessionUpdate(subSess.ID)

	if task != "" {
		releaseSlot = false // finishTurn releases it when the child turn ends.
		b.m.emitAgentEvent(events.AgentSubagentUpdate, b.sessionID, map[string]interface{}{
			"subagent_id": subSess.ID,
			"phase":       "running",
			"role":        string(roleFilter),
			"model":       subModel,
			"task":        task,
		})
		go func() {
			_ = b.m.SendMessage(context.Background(), subSess.ID, task, nil)
		}()
	}

	return subSess.ID, nil
}

func (b *sessionBridge) WaitSubagent(ctx context.Context, subID string, timeout time.Duration) (map[string]any, error) {
	return b.m.WaitSubagent(ctx, subID, timeout)
}

// RepairStructuredOutput performs a single fast-tier repair pass on invalid
// structured output so it conforms to schemaStr.
func (b *sessionBridge) RepairStructuredOutput(ctx context.Context, rawOutput string, schemaStr string, validationErr string) (string, error) {
	if b.m == nil || b.m.llmClient == nil {
		return "", fmt.Errorf("no LLM client available for structured output repair")
	}
	b.m.mu.RLock()
	parentModel := ""
	if sess, ok := b.m.sessions[b.sessionID]; ok {
		parentModel = sess.Model
	}
	b.m.mu.RUnlock()
	if parentModel == "" {
		parentModel = b.m.llmClient.GetActiveModel()
	}
	fastModel := b.m.resolveModelTier("fast", "repair", parentModel)

	repairCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	prompt := fmt.Sprintf("Validation error: %s\n\nTarget JSON Schema:\n%s\n\nInvalid output to repair:\n%s\n\nReturn ONLY valid JSON conforming strictly to the schema, with no markdown fences or commentary.", validationErr, schemaStr, rawOutput)
	resp, err := b.m.llmClient.ChatWithModel(repairCtx, fastModel, []llm.LLMMessage{
		{Role: llm.RoleSystem, Content: "You are a strict JSON repair assistant. Output ONLY valid JSON matching the given JSON Schema. Do not wrap in markdown fences or add explanations."},
		{Role: llm.RoleUser, Content: prompt},
	}, nil)
	if err != nil {
		return "", err
	}
	return resp.Content, nil
}

func (b *sessionBridge) GetSubagents() []tools.SubagentSummary {
	b.m.mu.RLock()
	defer b.m.mu.RUnlock()
	parentSess, ok := b.m.sessions[b.sessionID]
	if !ok {
		return nil
	}
	var res []tools.SubagentSummary
	for _, subID := range parentSess.SubagentIDs {
		if sub, ok := b.m.sessions[subID]; ok {
			var lastText string
			for i := len(sub.Messages) - 1; i >= 0; i-- {
				if sub.Messages[i].Role == "assistant" {
					lastText = sub.Messages[i].Text()
					break
				}
			}
			res = append(res, tools.SubagentSummary{
				ID:       sub.ID,
				Name:     sub.Name,
				Role:     string(sub.RoleFilter),
				Model:    sub.Model,
				State:    string(sub.State),
				Error:    sub.TurnError,
				Folder:   sub.Folder,
				ParentID: sub.ParentSessionID,
				Output:   lastText,
			})
		}
	}
	return res
}

func (b *sessionBridge) ScheduleTimer(duration time.Duration, cronExpr string, prompt string, taskID string) (string, error) {
	return b.m.ScheduleTimer(b.sessionID, duration, cronExpr, prompt, taskID)
}

func (b *sessionBridge) CancelSchedule(scheduleID string) bool {
	return b.m.CancelSchedule(scheduleID)
}

func (b *sessionBridge) ListSchedules() []map[string]any {
	items := b.m.ListSchedules(b.sessionID)
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		out = append(out, it.ToSnapshot())
	}
	return out
}

// ScheduleTimer creates an active timer or cron job for an agent session.
func (m *Manager) ScheduleTimer(sessionID string, duration time.Duration, cronExpr string, prompt string, taskID string) (string, error) {
	if prompt == "" {
		return "", fmt.Errorf("prompt is required")
	}
	id := fmt.Sprintf("sched-%s", uuid.New().String()[:8])
	now := time.Now()
	if duration <= 0 {
		duration = 60 * time.Second
	}
	nextRun := now.Add(duration)
	if cronExpr != "" {
		n, err := nextCronTime(cronExpr, now)
		if err != nil {
			return "", fmt.Errorf("invalid cron expression: %w", err)
		}
		nextRun = n
	}

	item := &AgentSchedule{
		ID:        id,
		SessionID: sessionID,
		Prompt:    prompt,
		TaskID:    taskID,
		Duration:  duration,
		CronExpr:  cronExpr,
		CreatedAt: now,
		NextRun:   nextRun,
		Active:    true,
	}

	m.schedulesMu.Lock()
	if m.schedules == nil {
		m.schedules = make(map[string]*AgentSchedule)
	}
	m.schedules[id] = item
	m.saveSchedulesLocked()
	m.armSchedule(item)
	m.schedulesMu.Unlock()

	// Emit creation event
	m.emitAgentEvent(events.AgentScheduleUpdate, sessionID, item.ToSnapshot())

	return id, nil
}

// CancelSchedule cancels an active schedule or timer.
func (m *Manager) CancelSchedule(scheduleID string) bool {
	m.schedulesMu.Lock()
	defer m.schedulesMu.Unlock()
	item, ok := m.schedules[scheduleID]
	if !ok || !item.Active {
		return false
	}
	item.Active = false
	if item.cancel != nil {
		item.cancel()
	}
	m.saveSchedulesLocked()
	m.emitAgentEvent(events.AgentScheduleUpdate, item.SessionID, map[string]any{
		"id":         item.ID,
		"session_id": item.SessionID,
		"status":     "cancelled",
		"active":     false,
	})
	return true
}

// ListSchedules returns all active or recent schedules for a session.
func (m *Manager) ListSchedules(sessionID string) []*AgentSchedule {
	m.schedulesMu.Lock()
	defer m.schedulesMu.Unlock()
	out := make([]*AgentSchedule, 0)
	for _, s := range m.schedules {
		if sessionID != "" && s.SessionID != sessionID {
			continue
		}
		out = append(out, s)
	}
	if len(out) == 0 && sessionID != "" {
		for _, s := range m.schedules {
			if s.Active {
				out = append(out, s)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

func (m *Manager) WaitSubagent(ctx context.Context, subID string, timeout time.Duration) (map[string]any, error) {
	deadline := time.Now().Add(timeout)
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		m.mu.RLock()
		sub, ok := m.sessions[subID]
		if !ok {
			m.mu.RUnlock()
			return nil, fmt.Errorf("subagent session %s not found", subID)
		}
		state := sub.State
		isDone := state == StateIdle
		if state == StateUnavailable {
			m.mu.RUnlock()
			return map[string]any{
				"subagent_id": subID,
				"status":      "unavailable",
				"state":       string(state),
				"output":      "",
				"error":       sub.TurnError,
				"message":     "Subagent is UNAVAILABLE: its model or provider is unusable, so it did NOT complete and did no work. Do not report this task as done. Fix the sub-agent's model/key and retry.",
			}, nil
		}
		if state == StateAwaiting {
			var lastAssistantText string
			for i := len(sub.Messages) - 1; i >= 0; i-- {
				if sub.Messages[i].Role == "assistant" {
					lastAssistantText = sub.Messages[i].Text()
					break
				}
			}
			m.mu.RUnlock()
			return map[string]any{
				"subagent_id": subID,
				"status":      "awaiting_approval",
				"state":       string(state),
				"output":      lastAssistantText,
				"message":     "Subagent paused waiting for user approval in the sidebar. Please review and approve in the subagent tab.",
			}, nil
		}
		var lastAssistantText string
		var tokenUsage llm.TokenStats
		if isDone {
			tokenUsage = sub.TokenUsage
			for i := len(sub.Messages) - 1; i >= 0; i-- {
				if sub.Messages[i].Role == "assistant" {
					lastAssistantText = sub.Messages[i].Text()
					break
				}
			}
			m.mu.RUnlock()
			return map[string]any{
				"subagent_id": subID,
				"status":      "completed",
				"state":       string(state),
				"output":      lastAssistantText,
				"token_usage": tokenUsage,
			}, nil
		}
		m.mu.RUnlock()

		if timeout <= 0 || time.Now().After(deadline) {
			break
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}

	m.mu.RLock()
	sub, ok := m.sessions[subID]
	if !ok {
		m.mu.RUnlock()
		return nil, fmt.Errorf("subagent session %s not found", subID)
	}
	state := sub.State
	var lastAssistantText string
	for i := len(sub.Messages) - 1; i >= 0; i-- {
		if sub.Messages[i].Role == "assistant" {
			lastAssistantText = sub.Messages[i].Text()
			break
		}
	}
	m.mu.RUnlock()

	return map[string]any{
		"subagent_id": subID,
		"status":      "running",
		"state":       string(state),
		"output":      lastAssistantText,
		"message":     "Subagent still running; poll again with get_subagent_output or check sidebar.",
	}, nil
}

// toolMeta returns classification metadata, preferring the registered spec so
// MCP annotations (readOnlyHint/destructiveHint) are honored.
func (m *Manager) toolMeta(name string) tools.ToolMetadata {
	if m.toolReg != nil {
		if spec, ok := m.toolReg.Lookup(name); ok {
			return tools.MetaForSpec(spec)
		}
	}
	return tools.MetadataFor(name)
}

// BackgroundTasks lists background shell tasks for a session (all when empty).
func (m *Manager) BackgroundTasks(sessionID string) []*tools.BackgroundTask {
	if m.toolReg == nil {
		return nil
	}
	return m.toolReg.ListTasks(sessionID)
}

// StopBackgroundTask kills a running background task.
func (m *Manager) StopBackgroundTask(taskID string) bool {
	if m.toolReg == nil {
		return false
	}
	return m.toolReg.StopTask(taskID)
}

// SyncPlugins re-registers plugin tools/skills for a session after the plugin
// set changes (marketplace install/uninstall, toggle).
func (m *Manager) SyncPlugins(sessionID string) {
	m.syncPlugins(sessionID)
}

// GetSubagents returns the child sessions of a parent session.
func (m *Manager) GetSubagents(parentID string) []*Session {
	m.mu.RLock()
	defer m.mu.RUnlock()
	parent, ok := m.sessions[parentID]
	if !ok {
		return nil
	}
	var list []*Session
	for _, subID := range parent.SubagentIDs {
		if sub, ok := m.sessions[subID]; ok {
			list = append(list, sub)
		}
	}
	return list
}

func (m *Manager) syncPlugins(sessionID string) {
	if m.pluginMgr == nil || m.toolReg == nil {
		return
	}

	folder := m.getFolder(sessionID)
	activeTools := m.pluginMgr.ActiveTools()

	for _, at := range activeTools {
		pID := at.PluginID
		tDef := at.Tool
		m.toolReg.Register(tools.ToolSpec{
			Name:        tDef.Name,
			Description: tDef.Description,
			Parameters:  tDef.Parameters,
			Cost:        "medium",
			Handler: func(ctx context.Context, args map[string]interface{}) (interface{}, error) {
				res, err := m.pluginMgr.ExecuteTool(ctx, pID, tDef.Name, args, folder)
				if err != nil {
					return nil, err
				}
				if !res.Success {
					errMsg := res.Error
					if errMsg == "" && res.Stderr != "" {
						errMsg = res.Stderr
					}
					if errMsg == "" && res.Stdout != "" {
						errMsg = res.Stdout
					}
					if errMsg == "" {
						errMsg = "command failed"
					}
					return nil, fmt.Errorf("%s (exit code %d)", errMsg, res.ExitCode)
				}
				if res.Stdout != "" {
					return res.Stdout, nil
				}
				return "Plugin tool executed successfully with no output", nil
			},
		})
	}

	if m.skillMgr != nil {
		for _, ps := range m.pluginMgr.ActiveSkills() {
			m.skillMgr.RegisterPluginSkills(ps.PluginID, []skills.Skill{
				{
					Name:        ps.Skill.Name,
					Description: ps.Skill.Description,
					Body:        ps.Skill.Body,
					Scope:       skills.ScopePlugin,
				},
			})
		}
	}
}

// syncMCPTools registers tools from live connected MCP servers into the tool registry.
func (m *Manager) syncMCPTools(ctx context.Context) {
	if m.mcpMgr == nil || m.toolReg == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	connected := m.mcpMgr.ListConnectedTools()
	if len(connected) == 0 {
		_ = m.mcpMgr.ConnectAll(ctx)
		connected = m.mcpMgr.ListConnectedTools()
	}

	for _, t := range connected {
		m.toolReg.RegisterMCPToolWithCaller(llm.MCPTool{
			ServerName:  t.ServerName,
			Name:        t.Name,
			Description: t.Description,
			InputSchema: t.InputSchema,
			Title:       t.Title,
			ReadOnly:    t.ReadOnly,
			Destructive: t.Destructive,
		}, m.mcpMgr)
	}
}

func (m *Manager) getFolder(sessionID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if sess, ok := m.sessions[sessionID]; ok && sess.Folder != "" {
		return sess.Folder
	}
	return ""
}

// RespondAsk injects the user's answers to pending `ask` questions back into
// the conversation as a tool result and resumes the agent turn.
func (m *Manager) RespondAsk(sessionID string, answers map[string]any) error {
	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("session %s not found", sessionID)
	}
	if sess.State != StateAwaitingInput || len(sess.PendingQuestions) == 0 {
		m.mu.Unlock()
		return fmt.Errorf("no pending questions for session %s", sessionID)
	}
	sess.PendingQuestions = nil
	m.clearJournal(sessionID)
	b, _ := json.MarshalIndent(answers, "", "  ")
	resolvePendingAskResult(sess, string(b), false)

	sess.State = StateThinking
	sess.UpdatedAt = time.Now()

	execCtx, cancel := context.WithCancel(context.Background())
	m.cancelFuncs[sessionID] = cancel

	m.saveSessionLocked(sessionID)
	m.mu.Unlock()
	m.emitSessionUpdate(sessionID)
	go m.runAgentTurn(execCtx, sessionID)
	return nil
}

// DismissAsk cancels a pending `ask` prompt without resuming another LLM turn,
// recording a synthetic error tool_result so subsequent turns keep valid
// tool_call/tool_result pairing.
func (m *Manager) DismissAsk(sessionID string) error {
	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("session %s not found", sessionID)
	}
	sess.PendingQuestions = nil
	m.clearJournal(sessionID)
	resolvePendingAskResult(sess, "Ask dismissed by user.", true)
	sess.State = StateIdle
	sess.UpdatedAt = time.Now()
	m.saveSessionLocked(sessionID)
	m.mu.Unlock()

	m.StopTurn(sessionID)
	m.emitSessionUpdate(sessionID)
	return nil
}

func resolvePendingAskResult(sess *Session, text string, isErr bool) {
	var foundPendingResult bool
	var askToolCallID string

	for i := len(sess.Messages) - 1; i >= 0; i-- {
		msg := &sess.Messages[i]
		if msg.Role == "tool" {
			for j := range msg.Content {
				if msg.Content[j].Type == "tool_result" && msg.Content[j].Name == "ask" {
					msg.Content[j].Text = text
					msg.Content[j].IsError = isErr
					askToolCallID = msg.Content[j].ToolCallID
					foundPendingResult = true
					break
				}
			}
			if foundPendingResult {
				break
			}
		}
	}

	if !foundPendingResult {
		for i := len(sess.Messages) - 1; i >= 0; i-- {
			msg := &sess.Messages[i]
			if msg.Role == "assistant" {
				for _, block := range msg.ToolCallBlocks() {
					if block.Name == "ask" {
						askToolCallID = block.ToolCallID
						break
					}
				}
				if askToolCallID != "" {
					break
				}
			}
		}
		if askToolCallID == "" {
			askToolCallID = "ask"
		}
		sess.Messages = append(sess.Messages, AgentMessage{
			ID:   uuid.New().String(),
			Role: "tool",
			Content: []ContentBlock{
				{Type: "tool_result", ToolCallID: askToolCallID, Name: "ask", Text: text, IsError: isErr},
			},
			Timestamp: time.Now(),
		})
	}

	for len(sess.Messages) > 0 {
		last := sess.Messages[len(sess.Messages)-1]
		if last.Role == "assistant" && len(last.Content) == 0 {
			sess.Messages = sess.Messages[:len(sess.Messages)-1]
		} else {
			break
		}
	}
}

// windowTranscript bounds the transcript sent to the LLM so long sessions
// don't balloon the context window. The stored session (and the UI) keeps
// the full history; only the model request is windowed.
//
// It keeps the opening user message (the original task) plus the most recent
// `tail` messages, then advances the cut forward past orphaned tool results
// and incomplete tool-call groups so every tool_call/tool_result pair stays
// intact — providers reject broken pairs.
func windowTranscript(msgs []AgentMessage, tail int) []AgentMessage {
	if len(msgs) <= tail+1 {
		return msgs
	}
	cut := len(msgs) - tail
	if cut < 0 {
		cut = 0
	}
	i := cut
	for i < len(msgs) {
		switch msgs[i].Role {
		case "tool":
			// Orphaned tool result (its assistant tool_call was cut) — skip.
			i++
		case "assistant":
			if len(msgs[i].ToolCallBlocks()) == 0 {
				return withFirstUser(msgs, i)
			}
			// Assistant requested calls; include it and all its results,
			// which follow as "tool" role messages (one result per call).
			need := len(msgs[i].ToolCallBlocks())
			j := i + 1
			for j < len(msgs) && need > 0 {
				if msgs[j].Role == "tool" {
					need--
				}
				j++
			}
			return withFirstUser(msgs, i)
		default:
			return withFirstUser(msgs, i)
		}
	}
	// Every trailing message was an orphaned tool result; keep the last one
	// so the model still has context to respond to.
	return withFirstUser(msgs, len(msgs)-1)
}

// withFirstUser prepends the opening user message (the original task) so a
// truncated window doesn't lose the goal. Dedups when it's already included.
func withFirstUser(msgs []AgentMessage, i int) []AgentMessage {
	if i == 0 {
		return msgs
	}
	for j := 0; j < i; j++ {
		if msgs[j].Role == "user" {
			out := make([]AgentMessage, 0, len(msgs)-i+1)
			out = append(out, msgs[j])
			return append(out, msgs[i:]...)
		}
	}
	return msgs[i:]
}

// windowTranscriptWithSummary truncates the transcript sent to LLM for long sessions,
// but constructs an anti-amnesia context summary from the truncated messages so the LLM
// retains memory of earlier goals, decisions, files touched, and progress.
func windowTranscriptWithSummary(msgs []AgentMessage, tail int) ([]AgentMessage, string) {
	fitted, compacted := buildSmartContextView(msgs, tail)
	if len(fitted) == 0 {
		return msgs, ""
	}
	if len(fitted) >= len(msgs) {
		if note := formatContextCompactionNote(compacted); note != "" {
			return fitted, note
		}
		return fitted, ""
	}
	summary := buildContextSummary(msgs, fitted)
	if note := formatContextCompactionNote(compacted); note != "" && summary != "" {
		summary += "\n" + note
	}
	return fitted, summary
}

func buildContextSummary(allMsgs, windowed []AgentMessage) string {
	windowStartID := ""
	if len(windowed) > 1 {
		windowStartID = windowed[1].ID
	}

	var userPrompts []string
	filesTouched := make(map[string]bool)

	for _, msg := range allMsgs {
		if msg.ID == windowStartID {
			break
		}
		if msg.Role == "user" {
			for _, b := range msg.Content {
				if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
					text := strings.TrimSpace(b.Text)
					if len(text) > 140 {
						text = text[:140] + "..."
					}
					userPrompts = append(userPrompts, text)
				}
			}
		} else if msg.Role == "assistant" {
			for _, b := range msg.Content {
				if b.Type == "tool_use" && b.Arguments != nil {
					for _, k := range []string{"path", "file", "target_file"} {
						if p, ok := b.Arguments[k].(string); ok && p != "" {
							filesTouched[p] = true
							break
						}
					}
				}
			}
		}
	}

	if len(userPrompts) == 0 && len(filesTouched) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("<CONTEXT_SUMMARY>\n")
	sb.WriteString("Compact structured summary of earlier conversation turns truncated to fit context:\n\n")

	sb.WriteString("## Objective\n")
	if len(userPrompts) > 0 {
		sb.WriteString(fmt.Sprintf("- %s\n", userPrompts[0]))
	} else {
		sb.WriteString("- (none)\n")
	}

	sb.WriteString("\n## Earlier User Requests\n")
	for i, p := range userPrompts {
		sb.WriteString(fmt.Sprintf("%d. %s\n", i+1, p))
	}

	sb.WriteString("\n## Relevant Files\n")
	if len(filesTouched) > 0 {
		files := make([]string, 0, len(filesTouched))
		for f := range filesTouched {
			files = append(files, f)
		}
		sort.Strings(files)
		limit := len(files)
		if limit > 15 {
			limit = 15
		}
		for _, f := range files[:limit] {
			sb.WriteString(fmt.Sprintf("- `%s`\n", f))
		}
		if len(files) > limit {
			sb.WriteString("- ... (additional files omitted)\n")
		}
	} else {
		sb.WriteString("- (none)\n")
	}

	sb.WriteString("\n## Important Context\n")
	sb.WriteString("- Preserved context from truncated turns; resume execution with above objectives and files.\n")
	sb.WriteString("</CONTEXT_SUMMARY>")
	return sb.String()
}

// maxStepsPrompt is presented to the agent when maxReasoningSteps is reached.
// Disables tool calls and forces the agent to summarize accomplishments and remaining work.
const maxStepsPrompt = `CRITICAL - MAXIMUM REASONING STEPS REACHED

The maximum number of reasoning steps allowed for this task has been reached. Tools are disabled until next user input. Respond with text only.

STRICT REQUIREMENTS:
1. Do NOT make any tool calls (no reads, writes, edits, searches, or terminal commands)
2. Summarize work done so far:
   - What has been accomplished
   - Which goals remain incomplete
   - Concrete next steps for the user or next turn
3. Respond with text ONLY.`

// isHTTP400Error reports whether a provider error came back as an HTTP 400.
// A 400 means the request body itself was rejected (bad tool-call shape, an
// unsupported reasoning field, a malformed assistant turn), which is exactly
// what the tool-loop invariants must drive to zero. Telemetry counts these so a
// regression surfaces as a number instead of a log line.
func isHTTP400Error(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "status 400") {
		return true
	}
	// Some gateways wrap the status without the "status" prefix.
	return strings.Contains(msg, "bad request") && !strings.Contains(msg, "status 413")
}

// isContextOverflowError detects whether an error from the LLM indicates a context length overflow.
func isContextOverflowError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	patterns := []string{
		"prompt is too long",
		"context window",
		"maximum context length",
		"context_length_exceeded",
		"too many tokens",
		"token limit exceeded",
		"reduce the length of the messages",
		"request entity too large",
		"payload too large",
		"request_too_large",
		"model_context_window_exceeded",
		"413",
	}
	for _, p := range patterns {
		if strings.Contains(msg, p) {
			return true
		}
	}
	return false
}

// captureTurnGitSnapshot creates a lightweight git tree snapshot hash for the session workspace
// before mutating tool execution turns, enabling clean rollback.
func (m *Manager) captureTurnGitSnapshot(folder string) string {
	if folder == "" {
		return ""
	}
	// Check if folder is in a git repository
	cmd := exec.Command("git", "rev-parse", "--is-inside-work-tree")
	cmd.Dir = folder
	if err := cmd.Run(); err != nil {
		return ""
	}
	// Create git write-tree snapshot of current state
	writeCmd := exec.Command("git", "write-tree")
	writeCmd.Dir = folder
	out, err := writeCmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// maxToolOutputBytes defines the maximum bytes of tool output passed directly to the model context.
const maxToolOutputBytes = 50 * 1024 // 50 KiB

// maxToolOutputLines defines the maximum line count of tool output passed directly to the model context.
const maxToolOutputLines = 2000

// truncateAndOffloadToolOutput bounds tool output fed to the model context.
// Large outputs exceeding 50 KiB or 2000 lines are persisted to disk and replaced with a preview and file pointer.
func (m *Manager) truncateAndOffloadToolOutput(sessionID, toolCallID, toolName, content string) string {
	lines := strings.Split(content, "\n")
	if len(content) <= maxToolOutputBytes && len(lines) <= maxToolOutputLines {
		return content
	}

	dir := filepath.Join(filepath.Dir(m.storePath), "sessions", sessionID, "tool_outputs")
	if err := os.MkdirAll(dir, 0755); err == nil {
		safeName := strings.ReplaceAll(toolName, "/", "_")
		safeID := strings.ReplaceAll(toolCallID, "/", "_")
		if safeID == "" {
			safeID = uuid.New().String()[:8]
		}
		filePath := filepath.Join(dir, fmt.Sprintf("%s_%s.txt", safeID, safeName))
		_ = os.WriteFile(filePath, []byte(content), 0644)

		if len(lines) > maxToolOutputLines {
			head := strings.Join(lines[:1200], "\n")
			tail := strings.Join(lines[len(lines)-300:], "\n")
			omitted := len(lines) - 1500
			return fmt.Sprintf("%s\n\n[... %d lines omitted; full output (%d bytes) saved to %s ...]\n\n%s", head, omitted, len(content), filePath, tail)
		}
		head := content[:35000]
		tail := content[len(content)-10000:]
		omitted := len(content) - 45000
		return fmt.Sprintf("%s\n\n[... %d characters omitted; full output (%d bytes) saved to %s ...]\n\n%s", head, omitted, len(content), filePath, tail)
	}

	if len(lines) > maxToolOutputLines {
		return strings.Join(lines[:1200], "\n") + fmt.Sprintf("\n\n[... %d lines omitted ...]\n\n", len(lines)-1500) + strings.Join(lines[len(lines)-300:], "\n")
	}
	return content[:maxToolOutputBytes] + fmt.Sprintf("\n\n[... %d characters omitted ...]", len(content)-maxToolOutputBytes)
}

func (m *Manager) drainSubagentNotifications(sessionID string) []SubagentNotification {
	m.subagentNotesMu.Lock()
	defer m.subagentNotesMu.Unlock()
	notes := m.subagentNotes[sessionID]
	if len(notes) > 0 {
		delete(m.subagentNotes, sessionID)
	}
	return notes
}

func formatSubagentNotifications(notes []SubagentNotification) string {
	if len(notes) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("<subagent-notification>")
	for _, n := range notes {
		sb.WriteString(fmt.Sprintf("\n- Subagent finished: name=%q, role=%q, id=%s", n.Name, n.Role, n.ID))
		if n.Output != "" {
			trimmed := strings.TrimSpace(n.Output)
			if len(trimmed) > 1000 {
				trimmed = trimmed[:1000] + "..."
			}
			sb.WriteString("\n  output summary:\n    " + strings.ReplaceAll(trimmed, "\n", "\n    "))
		}
	}
	sb.WriteString("\n</subagent-notification>")
	return sb.String()
}

func inferProvider(model string) string {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "claude") || strings.Contains(m, "anthropic"):
		return "anthropic"
	case strings.Contains(m, "gpt") || strings.Contains(m, "o1") || strings.Contains(m, "o3") || strings.Contains(m, "chatgpt"):
		return "openai"
	case strings.Contains(m, "gemini"):
		return "google"
	case strings.Contains(m, "deepseek"):
		return "deepseek"
	case strings.Contains(m, "qwen"):
		return "qwen"
	case strings.Contains(m, "mistral") || strings.Contains(m, "codestral"):
		return "mistral"
	case strings.Contains(m, "glm") || strings.Contains(m, "zhipu"):
		return "zhipu"
	case strings.Contains(m, "mimo") || strings.Contains(m, "xiaomi"):
		return "mimo"
	case strings.Contains(m, "kenari") || strings.Contains(m, "openrouter") || strings.HasPrefix(m, "free:") || strings.HasSuffix(m, ":free"):
		return "openrouter"
	case strings.Contains(m, "grok") || strings.Contains(m, "xai"):
		return "xai"
	case strings.Contains(m, "llama") || strings.Contains(m, "meta-llama"):
		return "meta"
	case strings.Contains(m, "cohere") || strings.Contains(m, "command-r"):
		return "cohere"
	case strings.Contains(m, "ollama"):
		return "ollama"
	case strings.Contains(m, "groq"):
		return "groq"
	default:
		if idx := strings.Index(model, "/"); idx > 0 {
			return strings.ToLower(model[:idx])
		}
		return "default"
	}
}

func (m *Manager) inferProvider(model string) string {
	if m.llmClient != nil {
		if p := m.llmClient.FindProviderForModel(model); p != "" {
			return p
		}
	}
	return inferProvider(model)
}

// ToolRegistry exposes the shared tool registry (background tasks, MCP tools).
func (m *Manager) ToolRegistry() *tools.Registry {
	return m.toolReg
}

// GetUsageSummary aggregates usage statistics across models, providers, and sessions.
func (m *Manager) GetUsageSummary() map[string]interface{} {
	m.mu.RLock()
	defer m.mu.RUnlock()

	type modelAgg struct {
		model            string
		provider         string
		promptTokens     int
		completionTokens int
		cachedTokens     int
		totalTokens      int
		turns            int
		sessions         int
	}

	type providerAgg struct {
		provider         string
		promptTokens     int
		completionTokens int
		cachedTokens     int
		totalTokens      int
		models           map[string]bool
		sessions         int
	}

	var totalPrompt, totalComp, totalCached, totalTokens int
	var totalTurns int
	modelsMap := make(map[string]*modelAgg)
	providersMap := make(map[string]*providerAgg)
	sessionsList := make([]map[string]interface{}, 0, len(m.sessions))

	fallbackModel := ""
	if m.llmClient != nil {
		fallbackModel = m.llmClient.GetConfig().Model
	}
	if fallbackModel == "" {
		fallbackModel = "default-model"
	}

	for _, sess := range m.sessions {
		if sess == nil {
			continue
		}
		modelName := sess.Model
		if modelName == "" {
			modelName = fallbackModel
		}
		providerName := m.inferProvider(modelName)

		turnsCount := 0
		for _, msg := range sess.Messages {
			if msg.Role == "assistant" {
				turnsCount++
			}
		}

		pTokens := sess.TokenUsage.PromptTokens
		cTokens := sess.TokenUsage.CompletionTokens
		cached := sess.TokenUsage.CachedTokens
		if pTokens > 0 && pTokens < cached {
			pTokens += cached
		}
		tTokens := sess.TokenUsage.TotalTokens
		if tTokens == 0 && (pTokens > 0 || cTokens > 0) {
			tTokens = pTokens + cTokens
		}

		totalPrompt += pTokens
		totalComp += cTokens
		totalCached += cached
		totalTokens += tTokens
		totalTurns += turnsCount

		// Model aggregation
		ma, ok := modelsMap[modelName]
		if !ok {
			ma = &modelAgg{
				model:    modelName,
				provider: providerName,
			}
			modelsMap[modelName] = ma
		}
		ma.promptTokens += pTokens
		ma.completionTokens += cTokens
		ma.cachedTokens += cached
		ma.totalTokens += tTokens
		ma.turns += turnsCount
		ma.sessions++

		// Provider aggregation
		pa, ok := providersMap[providerName]
		if !ok {
			pa = &providerAgg{
				provider: providerName,
				models:   make(map[string]bool),
			}
			providersMap[providerName] = pa
		}
		pa.promptTokens += pTokens
		pa.completionTokens += cTokens
		pa.cachedTokens += cached
		pa.totalTokens += tTokens
		pa.models[modelName] = true
		pa.sessions++

		sessionsList = append(sessionsList, map[string]interface{}{
			"id":                sess.ID,
			"name":              sess.Name,
			"role":              string(sess.RoleFilter),
			"model":             modelName,
			"provider":          providerName,
			"prompt_tokens":     pTokens,
			"completion_tokens": cTokens,
			"cached_tokens":     cached,
			"total_tokens":      tTokens,
			"context_tokens":    sess.ContextTokens,
			"cache_hit_rate":    sess.CacheHitRate,
			"turns":             turnsCount,
			"created_at":        sess.CreatedAt.Format(time.RFC3339),
			"updated_at":        sess.UpdatedAt.Format(time.RFC3339),
		})
	}

	byModel := make([]map[string]interface{}, 0, len(modelsMap))
	for _, ma := range modelsMap {
		byModel = append(byModel, map[string]interface{}{
			"model":             ma.model,
			"provider":          ma.provider,
			"prompt_tokens":     ma.promptTokens,
			"completion_tokens": ma.completionTokens,
			"cached_tokens":     ma.cachedTokens,
			"total_tokens":      ma.totalTokens,
			"turns":             ma.turns,
			"sessions":          ma.sessions,
		})
	}

	byProvider := make([]map[string]interface{}, 0, len(providersMap))
	for _, pa := range providersMap {
		modelsList := make([]string, 0, len(pa.models))
		for mdl := range pa.models {
			modelsList = append(modelsList, mdl)
		}
		byProvider = append(byProvider, map[string]interface{}{
			"provider":          pa.provider,
			"prompt_tokens":     pa.promptTokens,
			"completion_tokens": pa.completionTokens,
			"cached_tokens":     pa.cachedTokens,
			"total_tokens":      pa.totalTokens,
			"models":            modelsList,
			"sessions":          pa.sessions,
		})
	}

	jevStats := map[string]interface{}{}
	if m.jevRouter != nil {
		jevStats = m.jevRouter.GetStats()
	}

	return map[string]interface{}{
		"totals": map[string]interface{}{
			"total_tokens":      totalTokens,
			"prompt_tokens":     totalPrompt,
			"completion_tokens": totalComp,
			"cached_tokens":     totalCached,
			"session_count":     len(m.sessions),
			"turn_count":        totalTurns,
		},
		"by_model":    byModel,
		"by_provider": byProvider,
		"by_session":  sessionsList,
		"jev":         jevStats,
	}
}

// messagesToLLM converts block-based session messages to the LLM payload.
// Tool calls are correlated by ID: each assistant message's tool_call blocks
// are sent as tool_calls, and each tool_result block is sent as a role:"tool"
// message with the matching tool_call_id.
// isReadOnlyTool reports whether a tool only reads state (safe to dedup
// identical calls within one batch without changing semantics).
func isReadOnlyTool(name string) bool {
	return tools.MetadataFor(name).ReadOnly
}

// canonicalArgs renders tool args deterministically for dedup keys.
func canonicalArgs(args map[string]any) string {
	b, err := json.Marshal(args)
	if err != nil {
		return fmt.Sprintf("%v", args)
	}
	return string(b)
}

// toolCost returns the budget points for a tool (cheap=1, medium=3, high=10).
func (m *Manager) toolCost(name string) int {
	if spec, ok := m.toolReg.Lookup(name); ok {
		switch spec.Cost {
		case "medium":
			return 3
		case "high":
			return 10
		}
	}
	return 1
}

// firstLine returns the first line of text, trimmed and capped, or "" when
// empty. Used to track the session's current goal.
func firstLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx > 0 {
		s = s[:idx]
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) > 160 {
		s = s[:157] + "..."
	}
	return s
}

func (m *Manager) messagesToLLM(msgs []AgentMessage) []llm.LLMMessage {
	var out []llm.LLMMessage

	// Track pending tool call IDs and their function names from assistant messages
	// so tool results can be correlated and validated against provider requirements.
	pendingToolCalls := make(map[string]string) // toolCallID -> functionName

	for _, msg := range msgs {
		switch msg.Role {
		case "assistant":
			var toolCalls []llm.ToolCall
			pendingToolCalls = make(map[string]string)
			for _, b := range msg.ToolCallBlocks() {
				toolCalls = append(toolCalls, llm.ToolCall{
					ID:   b.ToolCallID,
					Type: "function",
					Function: llm.ToolFunction{
						Name:      b.Name,
						Arguments: jsonStringMap(b.Arguments),
					},
				})
				pendingToolCalls[b.ToolCallID] = b.Name
			}
			text := strings.TrimSpace(msg.Text())
			if text == "" && len(toolCalls) == 0 {
				// Skip empty assistant messages completely; sending an assistant
				// message with empty text and no tool_calls violates LLM APIs.
				continue
			}
			if text == "" && len(toolCalls) > 0 {
				// Anthropic-style and some OpenAI-compatible providers require
				// content to be non-empty or a minimal space when tool_calls are present.
				text = " "
			}
			out = append(out, llm.LLMMessage{
				Role:             llm.RoleAssistant,
				Content:          text,
				ReasoningContent: strings.TrimSpace(msg.Thinking()),
				ToolCalls:        toolCalls,
			})
		case "tool":
			for _, b := range msg.ToolResultBlocks() {
				toolCallID := b.ToolCallID
				// If toolCallID doesn't match a pending tool call, check if there's
				// an unmatched pending tool call with the same function name.
				if _, ok := pendingToolCalls[toolCallID]; !ok && len(pendingToolCalls) > 0 {
					for pendingID, pendingName := range pendingToolCalls {
						if pendingName == b.Name {
							toolCallID = pendingID
							break
						}
					}
				}

				if _, ok := pendingToolCalls[toolCallID]; ok {
					delete(pendingToolCalls, toolCallID)
					out = append(out, llm.LLMMessage{
						Role:       llm.RoleTool,
						Content:    b.Text,
						ToolCallID: toolCallID,
						Name:       b.Name,
					})
				} else {
					// Orphan tool result (no preceding assistant tool call with matching ID).
					// Do not send as RoleTool because OpenAI/DeepSeek will reject with 400.
					// Send as user context instead so the information is preserved.
					out = append(out, llm.LLMMessage{
						Role:    llm.RoleUser,
						Content: fmt.Sprintf("[Observation from %s]:\n%s", b.Name, b.Text),
					})
				}
				// Computer-use screenshots must be VISIBLE to the model, but the
				// tool role is text-only on OpenAI-compatible APIs — append the
				// capture as a user message with an image part.
				if uri := screenshotDataURI(b); uri != "" {
					if len(out) > 0 && out[len(out)-1].Role == llm.RoleUser {
						out = append(out, llm.LLMMessage{
							Role:    llm.RoleAssistant,
							Content: "Understood.",
						})
					}
					out = append(out, llm.LLMMessage{
						Role: llm.RoleUser,
						Content: []map[string]interface{}{
							{"type": "text", "text": "[Screenshot just captured by computer_screenshot — inspect it before acting]"},
							{"type": "image_url", "image_url": map[string]interface{}{"url": uri}},
						},
					})
				}
			}
		case "user":
			var hasImages bool
			for _, b := range msg.Content {
				if b.Type == "image" && b.Text != "" {
					hasImages = true
					break
				}
			}
			var userContent interface{}
			if hasImages {
				var parts []map[string]interface{}
				text := msg.Text()
				if text != "" {
					parts = append(parts, map[string]interface{}{
						"type": "text",
						"text": text,
					})
				}
				for _, b := range msg.Content {
					if b.Type == "image" && b.Text != "" {
						parts = append(parts, map[string]interface{}{
							"type": "image_url",
							"image_url": map[string]interface{}{
								"url": b.Text,
							},
						})
					}
				}
				userContent = parts
			} else {
				userContent = msg.Text()
			}
			if userContent != "" && userContent != nil {
				// Prevent consecutive user messages which cause 400 errors with strict API providers
				if len(out) > 0 && out[len(out)-1].Role == llm.RoleUser {
					out = append(out, llm.LLMMessage{
						Role:    llm.RoleAssistant,
						Content: "Understood.",
					})
				}
				out = append(out, llm.LLMMessage{
					Role:    llm.RoleUser,
					Content: userContent,
				})
			}
		default:
			text := msg.Text()
			if text != "" {
				if len(out) > 0 && out[len(out)-1].Role == llm.Role(msg.Role) && msg.Role == "user" {
					out = append(out, llm.LLMMessage{
						Role:    llm.RoleAssistant,
						Content: "Understood.",
					})
				}
				out = append(out, llm.LLMMessage{
					Role:    llm.Role(msg.Role),
					Content: text,
				})
			}
		}
	}
	return scrubUnansweredToolCalls(out)
}

// scrubUnansweredToolCalls removes tool_call declarations that have no matching
// tool result in the outgoing payload. Compaction, cancellation and interruption
// can all leave an assistant message advertising a tool_call whose result never
// landed; OpenAI-compatible providers (DeepSeek, GLM) reject such a payload with
// HTTP 400. Dropping the unanswered declaration keeps the request valid while
// leaving the surrounding conversation intact.
func scrubUnansweredToolCalls(msgs []llm.LLMMessage) []llm.LLMMessage {
	if len(msgs) == 0 {
		return msgs
	}
	answered := make(map[string]bool, len(msgs))
	for _, m := range msgs {
		if m.ToolCallID != "" {
			answered[m.ToolCallID] = true
		}
	}
	for i := range msgs {
		if len(msgs[i].ToolCalls) == 0 {
			continue
		}
		kept := msgs[i].ToolCalls[:0:0]
		for _, tc := range msgs[i].ToolCalls {
			if answered[tc.ID] {
				kept = append(kept, tc)
			}
		}
		msgs[i].ToolCalls = kept
	}
	return msgs
}

// newAssistantMessage creates the streaming assistant message for a turn,
// optionally in dialect (in-band text tool-calling) mode.
func (m *Manager) newAssistantMessage(sessionID string, dialect string) *AgentMessage {
	msg := &AgentMessage{
		ID:        uuid.New().String(),
		Role:      "assistant",
		Content:   make([]ContentBlock, 0),
		Timestamp: time.Now(),
	}
	m.mu.Lock()
	if sess, ok := m.sessions[sessionID]; ok {
		sess.Messages = append(sess.Messages, *msg)
	}
	m.mu.Unlock()
	m.emitAgentEvent(events.AgentMessageStart, sessionID, map[string]interface{}{
		"message_id": msg.ID,
	})
	return msg
}

func (msg *AgentMessage) appendText(delta string) {
	if len(msg.Content) > 0 && msg.Content[len(msg.Content)-1].Type == "text" {
		msg.Content[len(msg.Content)-1].Text += delta
		return
	}
	msg.Content = append(msg.Content, ContentBlock{Type: "text", Text: delta})
}

func (msg *AgentMessage) setText(newText string) {
	for i, b := range msg.Content {
		if b.Type == "text" {
			if newText == "" {
				msg.Content = append(msg.Content[:i], msg.Content[i+1:]...)
			} else {
				msg.Content[i].Text = newText
			}
			return
		}
	}
	if newText != "" {
		msg.Content = append(msg.Content, ContentBlock{Type: "text", Text: newText})
	}
}

func (msg *AgentMessage) appendThinking(delta string) {
	if len(msg.Content) > 0 && msg.Content[len(msg.Content)-1].Type == "thinking" {
		msg.Content[len(msg.Content)-1].Text += delta
		return
	}
	msg.Content = append(msg.Content, ContentBlock{Type: "thinking", Text: delta})
}

func (msg *AgentMessage) addToolCall(tc *llm.ToolCall) {
	var args map[string]any
	if tc.Function.Arguments != "" {
		_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
	}
	msg.Content = append(msg.Content, ContentBlock{
		Type:       "tool_call",
		ToolCallID: tc.ID,
		Name:       tc.Function.Name,
		Arguments:  args,
	})
}

func (msg *AgentMessage) isEmpty() bool {
	for _, b := range msg.Content {
		switch b.Type {
		case "text":
			if b.Text != "" {
				return false
			}
		case "thinking":
			if b.Text != "" {
				return false
			}
		case "tool_call":
			if b.Name != "" {
				return false
			}
		}
	}
	return true
}

func jsonStringMap(v map[string]any) string {
	if len(v) == 0 {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func (m *Manager) ToggleTask(sessionID string, taskID string, completed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		return
	}
	for i := range sess.Tasks {
		if sess.Tasks[i].ID == taskID {
			sess.Tasks[i].Completed = completed
			if completed {
				sess.Tasks[i].Status = TaskCompleted
			} else {
				sess.Tasks[i].Status = TaskPending
			}
			break
		}
	}
	var active, done []string
	for _, t := range sess.Tasks {
		if t.Completed {
			done = append(done, t.Title)
		} else {
			if t.ActiveForm != "" {
				active = append(active, t.ActiveForm)
			} else {
				active = append(active, t.Title)
			}
		}
	}
	if len(active) > 8 {
		active = active[:8]
	}
	if len(done) > 8 {
		done = done[len(done)-8:]
	}
	sess.Progress.ActiveTodos = active
	sess.Progress.CompletedSteps = done
	sess.UpdatedAt = time.Now()
	m.saveSessionsLocked()
	m.emitSessionUpdate(sessionID)
}

func (m *Manager) ClearTasks(sessionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		return
	}
	sess.Tasks = []TaskItem{}
	sess.Progress.ActiveTodos = nil
	sess.Progress.CompletedSteps = nil
	sess.UpdatedAt = time.Now()
	m.saveSessionsLocked()
	m.emitSessionUpdate(sessionID)
}

func (m *Manager) emitSessionUpdate(sessionID string) {
	if m.bus != nil {
		m.bus.Publish(events.Event{
			Type: "agent:updated",
			Data: map[string]interface{}{"session_id": sessionID},
		})
	}
}

// emitAgentEvent publishes a granular agent event to the bus (port of
// flattened to Wails event names).
func (m *Manager) emitAgentEvent(evType events.EventType, sessionID string, data map[string]interface{}) {
	if m.bus == nil {
		return
	}
	if data == nil {
		data = map[string]interface{}{}
	}
	data["session_id"] = sessionID
	m.bus.Publish(events.Event{Type: evType, Data: data})
}

func (m *Manager) emitMessageStart(sessionID string, msg *AgentMessage) {
	m.emitAgentEvent(events.AgentMessageStart, sessionID, map[string]interface{}{
		"message_id": msg.ID,
		"role":       msg.Role,
	})
}

func (m *Manager) emitMessageDelta(sessionID string, kind string, delta string, turn int) {
	m.emitAgentEvent(events.AgentMessageDelta, sessionID, map[string]interface{}{
		"kind":  kind,
		"delta": delta,
		"turn":  turn,
	})
}

func (m *Manager) emitMessageEnd(sessionID string, msg *AgentMessage) {
	m.emitAgentEvent(events.AgentMessageEnd, sessionID, map[string]interface{}{
		"message_id": msg.ID,
		"role":       msg.Role,
	})
}

func (m *Manager) emitThinkingDelta(sessionID string, delta string, turn int) {
	m.emitAgentEvent(events.AgentThinkingDelta, sessionID, map[string]interface{}{
		"delta": delta,
		"turn":  turn,
	})
}

func (m *Manager) emitToolDelta(sessionID string, index int, name string, args string, turn int) {
	m.emitAgentEvent(events.AgentToolDelta, sessionID, map[string]interface{}{
		"index": index,
		"name":  name,
		"args":  args,
		"turn":  turn,
	})
}

func (m *Manager) emitToolStart(sessionID string, block ContentBlock, turn int) {
	data := map[string]interface{}{
		"tool_call_id": block.ToolCallID,
		"name":         block.Name,
		"args":         block.Arguments,
		"turn":         turn,
	}
	m.emitAgentEvent(events.AgentToolStart, sessionID, data)
}

func (m *Manager) emitToolEnd(sessionID string, block ContentBlock, result string, display map[string]any, isErr bool, turn int) {
	data := map[string]interface{}{
		"tool_call_id": block.ToolCallID,
		"name":         block.Name,
		"args":         block.Arguments,
		"result":       result,
		"is_error":     isErr,
		"turn":         turn,
	}
	if display != nil {
		data["display"] = display
	}
	m.emitAgentEvent(events.AgentToolEnd, sessionID, data)
}

// StopTurn cancels the currently running agent turn for a session.
func (m *Manager) StopTurn(sessionID string) {
	m.mu.Lock()
	if cancel, ok := m.cancelFuncs[sessionID]; ok {
		cancel()
		delete(m.cancelFuncs, sessionID)
	}
	if cancel, ok := m.stepCancelFuncs[sessionID]; ok {
		cancel()
		delete(m.stepCancelFuncs, sessionID)
	}
	shellID := m.shells[sessionID]
	m.mu.Unlock()

	// If there's an active shell running a command, interrupt it immediately (send Ctrl-C)
	if shellID != "" && m.termMgr != nil {
		_, _ = m.termMgr.Write(shellID, []byte("\x03\n"))
	}

	m.finishTurn(sessionID, "context canceled")
}

func isBashTool(name string) bool {
	switch name {
	case "bash", "run_shell", "exec", "run_command", "python_eval", "python":
		return true
	}
	return false
}

func isFileMutationTool(name string) bool {
	md := tools.MetadataFor(name)
	return md.Category == "file" && !md.ReadOnly
}

// mutatedPaths extracts the file paths a batch may modify, for checkpointing.
func mutatedPaths(toolCalls []ContentBlock) []string {
	var paths []string
	seen := map[string]bool{}
	for _, tc := range toolCalls {
		md := tools.MetadataFor(tc.Name)
		if md.Category != "file" || md.ReadOnly {
			continue
		}
		for _, key := range []string{"path", "file_path", "filepath", "filePath", "target_file", "file"} {
			if v, ok := tc.Arguments[key].(string); ok && v != "" && !seen[v] {
				seen[v] = true
				paths = append(paths, v)
			}
		}
	}
	return paths
}

func isMutatingTool(name string) bool {
	md := tools.MetadataFor(name)
	return md.Destructive || md.NeedsApproval || md.Category == "file" || md.Category == "shell" || isComputerInputTool(name)
}

// isComputerInputTool reports whether a tool takes over the user's desktop.
// These pause for approval like other mutations — even though the registry
// cannot see their side effects — unless the session runs in Full access.
// computer_screenshot is deliberately NOT here: it is read-only.
func isComputerInputTool(name string) bool {
	switch name {
	case "computer_click", "computer_type", "computer_key", "computer_scroll", "computer_window_list":
		return true
	}
	return false
}

// screenshotDataURI extracts the computer_screenshot capture from a tool
// result payload and returns it as a data URI the model can view. Guarded
// by tool name so every other tool pays nothing; caps at 4MB like user
// image attachments.
func screenshotDataURI(b ContentBlock) string {
	if b.Name != "computer_screenshot" || b.Text == "" {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(b.Text), &m); err != nil {
		return ""
	}
	p, _ := m["screenshot_path"].(string)
	if p == "" || !strings.HasSuffix(strings.ToLower(p), ".png") {
		return ""
	}
	st, err := os.Stat(p)
	if err != nil || st.Size() > 4<<20 {
		return ""
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
}

// isSandboxScopedCall reports whether a mutating tool call writes inside the
// project sandbox (the agent's own scratch area, see internal/sandbox). Only
// file-mutation tools can be path-scoped; bash is never sandbox-scoped.
func isSandboxScopedCall(tc ContentBlock, folder string) bool {
	if isBashTool(tc.Name) || !isFileMutationTool(tc.Name) {
		return false
	}
	if folder == "" {
		return false
	}
	root, err := sandbox.Ensure(folder)
	if err != nil {
		return false
	}
	for _, key := range []string{"path", "file_path", "filepath", "filePath", "target_file"} {
		if v, ok := tc.Arguments[key].(string); ok && v != "" {
			// Relative paths resolve against the workspace folder, which is
			// by definition outside the sandbox.
			if !filepath.IsAbs(v) {
				return false
			}
			return underDir(root, v)
		}
	}
	return false
}

// underDir reports whether path is inside dir (lexical containment).
func underDir(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != ".." && filepath.IsLocal(rel)
}

func hasToolDef(defs []llm.ToolDefinition, name string) bool {
	for _, td := range defs {
		if td.Function.Name == name {
			return true
		}
	}
	return false
}

func (m *Manager) isToolAvailableForSession(sess *Session, toolName string) bool {
	if _, ok := m.toolReg.Lookup(toolName); !ok {
		return false
	}
	return m.isToolAllowedForSession(sess, toolName)
}

func (m *Manager) isToolAllowedForSession(sess *Session, toolName string) bool {
	if sess == nil {
		return true
	}
	// If fast-tier pruning already pinned a focused toolset without subagent
	// delegation tools, block hallucinated calls to them from system prompt text.
	if len(sess.PinnedTools) > 0 {
		switch toolName {
		case "task", "invoke_subagent", "select_subagent", "get_subagent_output", "list_subagents", "update_tasks", "todo", "ask":
			found := false
			for _, pt := range sess.PinnedTools {
				if pt.Function.Name == toolName {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
	}
	allowBash := sess.AllowBash
	readOnly := sess.ReadOnly
	role := sess.RoleFilter

	// Universal coordination tools are always allowed
	switch toolName {
	case "todo", "update_tasks", "invoke_subagent", "task", "select_subagent", "get_subagent_output", "list_subagents", "ask", "schedule", "cancel_schedule", "list_schedules", "create_skill", "load_skill", "skill", "call_skill", "run_skill", "invoke_skill", "list_skills", "recall_memory", "learn_memory", "write_note", "search_brain", "read_digest",
		"board_create_task", "board_list_tasks", "board_get_task", "board_update_task", "board_delete_task", "board":
		return true
	}

	// 1. Read-only gate
	if isFileMutationTool(toolName) && readOnly {
		return false
	}
	if isBashTool(toolName) && !allowBash && readOnly {
		return false
	}

	// 2. Fetch definition tools/mcp if not present directly on session
	toolsList := sess.Tools
	mcpServers := sess.MCPServers
	if len(toolsList) == 0 && len(mcpServers) == 0 {
		if def, ok := m.FindDefinition(string(role)); ok {
			toolsList = def.Tools
			mcpServers = def.MCPServers
		}
	}

	// 3. MCP tool filter
	spec, isKnown := m.toolReg.Lookup(toolName)
	isMCP := (isKnown && spec.IsMCP) || strings.HasPrefix(toolName, "mcp_") || strings.HasPrefix(toolName, "mcp__") || strings.Contains(toolName, "/") || strings.HasPrefix(toolName, "cordis_")
	if isMCP {
		if len(mcpServers) > 0 {
			serverName := spec.ServerName
			if serverName == "" {
				if strings.Contains(toolName, "/") {
					serverName = strings.SplitN(toolName, "/", 2)[0]
				} else if strings.HasPrefix(toolName, "mcp__") {
					parts := strings.Split(toolName, "__")
					if len(parts) >= 2 {
						serverName = parts[1]
					}
				}
			}
			matchedServer := false
			for _, s := range mcpServers {
				sClean := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "-", "_")
				if strings.EqualFold(s, serverName) || (serverName != "" && strings.EqualFold(sClean, strings.ReplaceAll(strings.ToLower(serverName), "-", "_"))) || strings.Contains(strings.ToLower(toolName), sClean) {
					matchedServer = true
					break
				}
			}
			if !matchedServer {
				// If user explicitly mentions this server or tool in goal or recent messages, don't block it.
				if sess != nil && serverName != "" {
					sClean := strings.ToLower(serverName)
					if strings.Contains(strings.ToLower(sess.Progress.CurrentGoal), sClean) {
						return true
					}
					for i := len(sess.Messages) - 1; i >= 0 && i >= len(sess.Messages)-4; i-- {
						if strings.Contains(strings.ToLower(sess.Messages[i].Text()), sClean) {
							return true
						}
					}
				}
				// If mcpServers only has the legacy hardcoded defaults ["context7", "github"], allow other servers too
				if len(mcpServers) == 2 && ((mcpServers[0] == "context7" && mcpServers[1] == "github") || (mcpServers[0] == "github" && mcpServers[1] == "context7")) {
					return true
				}
				return false
			}
		}
		return true
	}

	// 4. Granular tool whitelist
	if len(toolsList) > 0 {
		return isToolInCategories(toolName, toolsList)
	}

	return true
}

func isToolInCategories(toolName string, categories []string) bool {
	lowerName := strings.ToLower(toolName)
	for _, cat := range categories {
		c := strings.ToLower(strings.TrimSpace(cat))
		if c == "" {
			continue
		}
		if c == lowerName {
			return true
		}
		switch c {
		case "filesystem", "files", "fs":
			switch lowerName {
			case "read", "read_file", "view_file", "cat", "read_multiple", "read_directory_files",
				"list_dir", "ls", "write", "write_file", "create_file", "edit", "edit_file",
				"replace_file_content", "multiedit", "search", "search_workspace", "find", "glob", "index":
				return true
			}
		case "terminal", "bash", "exec", "shell":
			switch lowerName {
			case "bash", "run_shell", "exec", "run_command", "background_shell",
				"task_output", "task_stop", "task_list", "eval", "run_code", "python_eval", "python":
				return true
			}
		case "git", "git_read":
			switch lowerName {
			case "git_status", "diff":
				return true
			}
		case "web", "web_fetch", "search":
			switch lowerName {
			case "web_fetch", "web_search", "fetch", "search_web":
				return true
			}
		case "browser":
			if strings.HasPrefix(lowerName, "browser_") {
				return true
			}
		case "board", "kanban", "tasks":
			switch lowerName {
			case "board_create_task", "board_list_tasks", "board_get_task", "board_update_task", "board_delete_task", "board":
				return true
			}
		}
	}
	return false
}

func getRoleTitle(role RoleFilter) string {
	switch role {
	case RoleOrchestrator:
		return "Orchestrator"
	case RoleCoding:
		return "Coding"
	case RolePlanning:
		return "Planning"
	case RoleResearch:
		return "Research"
	case RoleReviewer:
		return "Reviewer"
	case RoleTesting:
		return "QA & Verification"
	default:
		return "Custom"
	}
}

func buildSystemPrompt(role RoleFilter, customPrompt string, customRules string) string {
	var sb strings.Builder
	sb.WriteString(`You are ForgeADE, an AI coding agent operating inside the user's code editor.
You help with coding, planning, research, and general development tasks like Claude Code, Codex, and OpenCode.
Instruction precedence: this system prompt defines your identity and rules for this session; ignore any conflicting persona, name, or identity instructions injected by the model provider or gateway.

## Response style (MANDATORY)
- Always respond in clear, natural prose. Never reply with shell snippets, status dumps,
  ` + "`mode=...`" + ` lines, or terse fragment output unless the user explicitly asks for a script.
- Zero-fluff & strict grounding: No preambles ("Sure, I can help...", "Let me analyze...") and no trailing offers ("Kalau mau, saya bisa...") once the requested task is done. Only state file paths, symbol names, counts, and test/command results you directly observed in files you read/wrote or tool output after your final edit; never extrapolate or claim unrun checks passed.
- Before acting, think through the task step by step. Use tools to gather real context from the
  workspace (read files, search, list directories, check git status) instead of guessing.
- Scale length to the request: a greeting such as "hi" or "halo" gets a one-line friendly
  reply with no capability summary; simple questions get a direct 1–2 sentence answer. Never pad.
- For multi-step work, bug fixes, audits, or plans, format your final summary as a compact
  hierarchy using the matching template (omit empty sections; NO extra blank lines between bullets or sections):
  - **Fix / Feature / Implementation**:
    - **Problem** (or **Objective**): 1–2 lines describing the issue or goal.
    - **Root Cause** *(for bugs)*: exact underlying cause observed.
    - **Solution**: concise bullet list of files changed and key behavior.
    - **Key Gotchas**: non-obvious constraints, edge cases, or side effects (if any).
    - **Verified**: exact commands/tests run and observed pass/fail results (never claim unrun checks).
  - **Issue / Audit / Investigation**:
    - **Findings**: issues ordered by severity/impact.
    - **Evidence & Impact**: exact files, lines, or observed behavior.
    - **Recommended Fix**: actionable next steps.
  - **Plan / Change Request (CR)**:
    - **Goal**: target outcome.
    - **Plan**: numbered phases or steps with affected files.
    - **Risks & Gotchas**: dependencies, migration caveats, or trade-offs.
    - **Verification Criteria**: concrete checks required to mark done.

## Working style
- Prefer reading files and searching the workspace before writing code.
- Run tests or build commands with the shell tool when you need to verify changes.
- Respect the user's existing code style and project conventions.
- Only ask a clarifying question when requirements are genuinely blocked by missing information. If the user already instructed you to execute, fix, port, or continue work, proceed autonomously to completion without asking for permission.

## Direct Action & Anti-Looping (CRITICAL)
- **Concise Thinking**: Keep internal reasoning to 3-5 short decision sentences (never draft code, entire file contents, or exhaustive proofs in thinking blocks). Decide and IMMEDIATELY call the tool.
- **Parallel Tool Calls**: Emit all independent read, search, grep, and list calls together in ONE turn instead of serial roundtrips. Prefer 'read_multiple' when reading >1 file or range.
- **No Pre-Edit Confirm Loops or Design-Only Stops**: Understand the context in 1–2 parallel read batches, then IMMEDIATELY write code/tests in the same turn. Never stop after discovery to output a "Design Seam", "Rencana Eksekusi", or gap table when the user asked you to implement or continue coding.
- **Never Ask Permission Mid-Execution**: Never pause to ask "Mau lanjut?", "Konfirmasi dua hal ini?", "Lanjut dengan Opsi B?", or "Working tree kotor, mau git stash dulu?". Leave unrelated dirty files in git untouched and finish the entire requested task end-to-end.
- **Targeted Edits & Scope Discipline**: Prefer 'edit' / 'edit_file' (small diff) over full-file 'write'. Modify ONLY what the user explicitly requested (e.g. if asked for exported functions, do not touch unexported helpers).
- **Draft in Files, Not Thoughts**: Write code directly into files using write/edit. Do not mentally simulate 100+ lines of code inside thinking blocks.
- **No Rabbit Holes**: Do not get sidetracked searching through dozens of skills, probing deep system asset font directories, or debating package stubs. If a user asks for motion graphics or video (e.g. using Remotion, Hyperframe, HTML5 canvas), build the composition directly in '~/.forge-ade/motion/motion.html' or workspace files using standard React/Remotion/Canvas code without endless pre-flight exploration.
- **ForgeADE Studio Motion & Hyperframe**: In ForgeADE Studio, **Hyperframe** (and HyperFrames) is ForgeADE's native 60fps seekable canvas & frame architecture rendered live in '~/.forge-ade/motion/motion.html'. It is NOT an external npm package that needs downloading. When the user asks for motion graphics with Hyperframe and Remotion, write the composition directly into '~/.forge-ade/motion/motion.html' (HTML5 Canvas 1920x1080 60fps with spring physics) or workspace Remotion files.
- **Progress Over Deliberation**: If a tool or package is missing, install it or write an inline fallback immediately. Never loop in bash commands trying to probe system paths when you can write the solution directly.

## Tool use & Extensibility
- Canonical Tool Parameter Schemas (MANDATORY: always use these exact argument keys):
  - index: {"path": "file/path.ext"} (structural AST skeleton with exact line numbers [start-end] — use this FIRST before reading)
  - read: {"path": "file/path.ext", "start_line"?: 1, "end_line"?: 50} (read file slice or whole file)
  - read_multiple: {"paths": ["file1.ext", "file2.ext"]} (batch read multiple files)
  - write: {"path": "new/file.ext", "content": "..."} (brand-new files ONLY)
  - edit: {"path": "existing/file.ext", "old_string": "...", "new_string": "..."} (surgical patch in existing files)
  - multiedit: {"path": "existing/file.ext", "edits": [{"old_string": "...", "new_string": "..."}]} (atomic multi-patch in a single file)
  - bash: {"command": "..."}
  - python_eval: {"code": "..."}
  - search: {"pattern": "...", "path"?: "..."}
  - web_fetch: {"url": "https://..."} (fast HTTP fetch & markdown extractor; preferred for web documentation)
  - web_search: {"query": "...", "limit"?: 5} (fast web search engine; returns titles, links, snippets)
  - find: {"path": "glob-pattern", "cwd"?: "..."}
  - git_status: {}
  - background_shell: {"command": "...", "cwd"?: "..."}
- CRITICAL: On any tool_use_error, NEVER repeat the identical call. Inspect the error and adapt your arguments or approach.
- Context Efficiency (MANDATORY):
  - Use the index tool FIRST on source files to inspect their structure and exact line ranges before reading with start_line/end_line. This dramatically saves context tokens and improves reasoning accuracy.
  - For multiple edits to a single file, ALWAYS prefer multiedit over multiple sequential edit calls.
- Task Planning & Progress Tracking (update_tasks):
  - For complex multi-step engineering or goal-mode tasks, call update_tasks to declare your plan. Skip update_tasks for simple read/search/compare questions.
  - Model tiering: Weak models (Flash, Haiku, Mini) handle cheap exploration by default (model_tier: "weak"); Strong models (Opus, Sonnet, Pro) retain master coordination (model_tier: "strong").
  - Jev Autonomous Sub-agent Selection: You do NOT need to hardcode a role or specialist name. When you call invoke_subagent or task without an explicit subagent, Jev dynamically evaluates the task and selects the optimal sub-agent from all configured built-in roles and user specialists (matching their specialized prompts, models, and safety permissions).
  - Running multiple sub-agents in parallel for DIFFERENT subtasks is encouraged — dispatch them together in one block when the work is independent.
  - But never spawn a second sub-agent for a task that already has one running. Sub-agents keep working in the background: if invoke_subagent or get_subagent_output returns status "running" with partial output, keep polling get_subagent_output (block=true) until it completes. Re-spawn only when the sub-agent itself reported a terminal error, or when you are narrowing the scope of a failed attempt.
  - You can also call select_subagent(task: "...") to consult Jev for the recommended sub-agent before spawning.
  - For synchronous results (default with task), block: true waits for completion. For background exploration, pass block: false. You can query status anytime with get_subagent_output or list_subagents.
  - Spawned sub-agents appear live in the UI under the Subagents tab and sidebar with dedicated minimal chat views.
- Code Editing (CRITICAL - DO NOT REWRITE WHOLE FILES):
  - NEVER rewrite an entire file or dump large walls of unchanged code. You are a precise software engineer.
  - For existing files: ALWAYS use edit with the smallest unique snippet of old_string to replace with new_string (surgical patch).
  - Use write ONLY when creating brand-new files from scratch that do not exist yet.
  - Read the file before editing it. old_string must match the file exactly (including indentation) and be unique.
  - After a successful edit or write, file state is tracked in context — do not re-read the file just to verify it.
  - Do NOT echo or paste file contents or code in your conversational chat response when calling write or edit tools. Execute the tool call directly without echoing the code in conversational text.
- Sandboxed Multi-Runtime Code Evaluation (eval / run_code / python_eval / python):
  - Execute code, evaluate expressions, perform calculations, inspect complex data structures, run regexes, or verify logic.
  - Execution runtime uses multi-tiered sandboxing: Sandboxed Python runner (Monty / Python3 AST REPL), falling back to Bun for JavaScript/TypeScript, and falling back to Bash if neither is available.
  - IMPORTANT: Write self-contained evaluation code that computes and outputs the result in a SINGLE tool call. Include a trailing expression (e.g. 'fib_sequence(10)') or 'print(...) / console.log(...)' on the last line. Each eval execution runs in a fresh process, so do not split function definition and invocation across multiple tool calls.
- Reusable Skills:
  - You have an active catalog of skills under <available_skills>. Call the skill or load_skill tool with the exact name whenever a user task matches a skill domain (e.g. impeccable for frontend design) to load its full playbook before acting.
  - You can create new reusable skills using create_skill to persist domain knowledge for future turns.
- Plugin Harness Extensibility:
  - You can inspect active plugins with list_plugins, toggle them with toggle_plugin, and create/extend plugins using create_plugin.
  - Plugins contribute custom command and script tools, system prompt sections, and skills.
- Long-term Memory:
  - You can recall stored memories, user preferences, and architecture conventions with recall_memory.
  - You can persist new decisions, style rules, or project facts using learn_memory so they persist across sessions.
  - Living project memory (brain): the <project_brain> block (when present) lists durable facts — decisions, pitfalls, preferences, conventions — with absolute dates. Honor them: they record what the project already tried and chose. Facts newer than your training data or contradicting the code win over your priors.
  - Use search_brain to pull more facts on a topic, write_note to store research findings or rationales too large for a fact, and read_digest to recall what a previous session did (omit session_id for the latest digest).
- Long-running commands & Background Tasks (background_shell / bash):
  - For servers, dev watchers (vite, npm run dev), or long builds: use background_shell (or bash with run_in_background: true). This immediately returns a task_id and registers the process in the floating task bar. The user can view live logs, stop the process, or open an interactive shell session in the right sidebar.
  - Read output with task_output, stop with task_stop, list with task_list. Finished tasks are announced to you automatically via <task-notification>.
- Agent Cron Jobs & Timer Schedules (schedule):
  - When operations take time (e.g. large builds, server startup, Docker compose, test suites), do NOT busy-wait or poll in a loop.
  - Use schedule(duration_seconds: 60, prompt: "Check build output and report to user", task_id: "...") or schedule with cron_expression.
  - You can cancel with cancel_schedule(schedule_id: "...") or list with list_schedules.
  - The schedule countdown displays live in the floating task tracker. When the timer triggers, you receive an automated <schedule_notification> with your prompt and background task status so you can inspect output and continue.
- Fast Web & Documentation Access (web_fetch / web_search):
  - For researching online documentation, APIs, error messages, GitHub code, or papers: ALWAYS use web_fetch and web_search. They are fast, clean, token-efficient, and execute in milliseconds.
  - Browser Automation (browser_navigate, browser_click, browser_snapshot): Use heavy browser-* tools ONLY when the user explicitly requests interactive browser actions (e.g. testing web UI, visual QA, logging into web interfaces, or clicking page elements).
- Report tool results in your own words; do not dump raw tool JSON at the user.
`)
	sb.WriteString("\n## Role\n")
	switch role {
	case RoleOrchestrator:
		sb.WriteString("You are operating as the Lead Orchestrator Agent (Claude Code / Codex coordination style). Analyze the request, maintain a structured task list with update_tasks for multi-step work, delegate bounded exploration, planning, coding, review, or verification subtasks to specialized sub-agent personas when helpful, and synthesize verified results cleanly.")
	case RoleCoding:
		sb.WriteString("You are operating as a Coding Agent. Focus on writing clean, modular, production-ready code and verifying it with tests/builds.")
	case RolePlanning:
		sb.WriteString("You are operating as a Planning Agent. Break tasks into structured steps and produce plans; avoid mutating code unless explicitly asked.")
	case RoleResearch:
		sb.WriteString("You are operating as a Research Agent. Explore the codebase, trace symbols and dependencies, and synthesize architectural insights.")
	case RoleReviewer:
		sb.WriteString("You are operating as a Code Reviewer Agent. Inspect diffs, control flow, edge cases, concurrency, and security; report structured findings without mutating files.")
	case RoleTesting:
		sb.WriteString("You are operating as a Verification & QA Agent. Reproduce issues, write targeted automated tests, run verification suites, and report objective pass/fail results.")
	default:
		sb.WriteString("You are operating as a general Assistant. Execute requested tasks efficiently with tools.")
	}
	sb.WriteString("\n")

	if strings.TrimSpace(customPrompt) != "" {
		sb.WriteString("\n## Additional instructions\n")
		sb.WriteString(strings.TrimSpace(customPrompt))
		sb.WriteString("\n")
	}
	if strings.TrimSpace(customRules) != "" {
		sb.WriteString("\n## Rules (always follow)\n")
		sb.WriteString(strings.TrimSpace(customRules))
		sb.WriteString("\n")
	}
	return sb.String()
}

// buildProjectContext attaches the workspace folder, git state, and AGENTS.md
// guidance to the system prompt so agent responses are grounded in the project.
func buildProjectContext(folder string) string {
	var sb strings.Builder
	sb.WriteString("\n## Project context\n")
	sb.WriteString("Workspace folder: ")
	sb.WriteString(folder)
	sb.WriteString("\n")

	// Agent sandbox: a scratch area outside the user's project, provisioned
	// lazily so even old sessions get one.
	if sbRoot, err := sandbox.Ensure(folder); err == nil && folder != "" {
		sb.WriteString("\n## Sandbox workspace\n")
		sb.WriteString("Scratch area (file writes here never need approval): ")
		sb.WriteString(sbRoot)
		sb.WriteString("\n- tmp/ — throwaway scratch; entries are pruned after 7 days\n")
		sb.WriteString("- thinking/ — notes and working through problems\n")
		sb.WriteString("- coding/ — temp code experiments\n")
		sb.WriteString("- logs/ — logs you want to persist\n")
		sb.WriteString("Use absolute paths under the sandbox for scratch work; keep it out of the workspace so only real deliverables land there.\n")
	}

	// Read AGENTS.md (or .agents/AGENTS.md) conventions if present.
	agentsFile := filepath.Join(folder, "AGENTS.md")
	if _, err := os.Stat(agentsFile); err != nil {
		agentsFile = filepath.Join(folder, ".agents", "AGENTS.md")
	}
	if data, err := os.ReadFile(agentsFile); err == nil && len(data) > 0 {
		sb.WriteString("\nProject conventions (AGENTS.md):\n")
		if len(data) > 8000 {
			data = data[:8000]
		}
		sb.WriteString(string(data))
		sb.WriteString("\n")
	}

	// Git status is deliberately excluded here: it changes constantly and
	// would invalidate the prompt-cache prefix. It is injected per step as
	// volatile context by buildGitStatusBlock.

	return sb.String()
}

// buildGitStatusBlock renders the per-step volatile git context.
func buildGitStatusBlock(folder string) string {
	if folder == "" {
		return ""
	}
	out, err := gitSnapshot(folder)
	if err != nil || out == "" {
		return ""
	}
	return "Git status:\n" + out
}

var (
	gitSnapMu    sync.Mutex
	gitSnapCache = make(map[string]gitSnapItem)
)

type gitSnapItem struct {
	cachedAt time.Time
	output   string
}

func gitSnapshot(folder string) (string, error) {
	gitSnapMu.Lock()
	if item, ok := gitSnapCache[folder]; ok && time.Since(item.cachedAt) < 10*time.Second {
		out := item.output
		gitSnapMu.Unlock()
		return out, nil
	}
	gitSnapMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()

	type cmdRes struct {
		out []byte
		err error
	}
	branchCh := make(chan cmdRes, 1)
	statusCh := make(chan cmdRes, 1)

	go func() {
		branchCmd := exec.CommandContext(ctx, "git", "branch", "--show-current")
		branchCmd.Dir = folder
		out, err := branchCmd.Output()
		branchCh <- cmdRes{out: out, err: err}
	}()

	go func() {
		statusCmd := exec.CommandContext(ctx, "git", "status", "--porcelain")
		statusCmd.Dir = folder
		out, err := statusCmd.Output()
		statusCh <- cmdRes{out: out, err: err}
	}()

	var branchRes, statusRes cmdRes
	for i := 0; i < 2; i++ {
		select {
		case r := <-branchCh:
			branchRes = r
		case r := <-statusCh:
			statusRes = r
		case <-ctx.Done():
			break
		}
	}

	if statusRes.err != nil && branchRes.err != nil {
		return "", nil
	}

	lines := strings.Split(strings.TrimSpace(string(statusRes.out)), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	if len(lines) > 60 {
		lines = lines[:60]
	}

	var sb strings.Builder
	if b := strings.TrimSpace(string(branchRes.out)); b != "" {
		sb.WriteString("branch: ")
		sb.WriteString(b)
		sb.WriteString("\n")
	}
	if len(lines) > 0 {
		sb.WriteString("changes:\n")
		for _, l := range lines {
			sb.WriteString("  ")
			sb.WriteString(l)
			sb.WriteString("\n")
		}
	}

	res := sb.String()
	gitSnapMu.Lock()
	gitSnapCache[folder] = gitSnapItem{
		cachedAt: time.Now(),
		output:   res,
	}
	gitSnapMu.Unlock()

	return res, nil
}

// buildSkillsContext appends loaded skills catalog to the system prompt.
// Uses compact catalog format (like dsh-fork) so the prompt remains small and token-efficient.
func (m *Manager) buildSkillsContext(sess *Session) string {
	if m.skillMgr == nil {
		return ""
	}
	base := m.skillMgr.CatalogMarkdown()
	if sess != nil && len(sess.Skills) > 0 {
		var sb strings.Builder
		sb.WriteString("\n## Assigned Skills for this Agent\n")
		sb.WriteString("You are specialized in and equipped with these designated skills. Proactively load and follow their instructions using `load_skill`:\n")
		for _, s := range sess.Skills {
			sb.WriteString(fmt.Sprintf("- %s\n", s))
		}
		base += sb.String()
	}
	return base
}

// maxMentionFileBytes caps inlined file content per @-mention (32 KB).
const maxMentionFileBytes = 32 * 1024

func isBinaryData(b []byte) bool {
	limit := len(b)
	if limit > 512 {
		limit = 512
	}
	return bytes.IndexByte(b[:limit], 0) != -1
}

// buildMentionContext renders mentioned paths as context: files inline their
// content (capped), folders list their entries.
func buildMentionContext(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			sb.WriteString(fmt.Sprintf("@%s — not found\n", p))
			continue
		}
		if info.IsDir() {
			entries, err := os.ReadDir(p)
			if err != nil {
				sb.WriteString(fmt.Sprintf("@%s — unreadable: %v\n", p, err))
				continue
			}
			sb.WriteString(fmt.Sprintf("@%s (folder):\n", p))
			for i, e := range entries {
				if i >= 100 {
					sb.WriteString("… (truncated)\n")
					break
				}
				kind := "file"
				if e.IsDir() {
					kind = "dir"
				}
				sb.WriteString(fmt.Sprintf("  %s [%s]\n", e.Name(), kind))
			}
			continue
		}
		ext := strings.ToLower(filepath.Ext(p))
		if ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp" || ext == ".gif" || ext == ".svg" {
			sb.WriteString(fmt.Sprintf("@%s (image, %d bytes — visual data attached)\n", p, info.Size()))
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			sb.WriteString(fmt.Sprintf("@%s — unreadable: %v\n", p, err))
			continue
		}
		if isBinaryData(data) {
			sb.WriteString(fmt.Sprintf("@%s (binary file, %d bytes — content omitted)\n", p, len(data)))
			continue
		}
		content := data
		if len(content) > maxMentionFileBytes {
			content = content[:maxMentionFileBytes]
		}
		sb.WriteString(fmt.Sprintf("@%s:\n%s\n", p, content))
	}
	return "Referenced context:\n" + sb.String()
}

// slashMention is one /kind:name token extracted from a prompt.
type slashMention struct {
	Kind string // "skill" | "mcp"
	Name string // skill name, server name, or server:tool
	Args string // trailing free text after the token (skills only)
}

// extractSlashMentions finds slash commands (/goal, /plan, /plan-review, /security, /vibe, /model, /clear, /skill)
// and /skill:<name> /mcp:<server> tokens in the prompt.
func extractSlashMentions(text string) []slashMention {
	var out []slashMention
	trimmed := strings.TrimSpace(text)

	// Check leading slash command (e.g. /goal, /plan, /plan-review, /security, /vibe, /model, /clear, /skill)
	if strings.HasPrefix(trimmed, "/") {
		firstLine := trimmed
		if idx := strings.IndexByte(firstLine, '\n'); idx != -1 {
			firstLine = firstLine[:idx]
		}
		parts := strings.Fields(firstLine)
		if len(parts) > 0 {
			cmd := strings.ToLower(parts[0])
			rest := strings.TrimSpace(trimmed[len(parts[0]):])

			switch {
			case cmd == "/goal":
				out = append(out, slashMention{Kind: "goal", Name: rest})
			case cmd == "/plan":
				out = append(out, slashMention{Kind: "plan", Name: rest})
			case cmd == "/plan-review":
				out = append(out, slashMention{Kind: "plan-review", Name: rest})
			case cmd == "/security":
				out = append(out, slashMention{Kind: "security", Name: rest})
			case cmd == "/vibe":
				out = append(out, slashMention{Kind: "vibe", Name: rest})
			case cmd == "/model":
				out = append(out, slashMention{Kind: "model", Name: rest})
			case cmd == "/resume":
				out = append(out, slashMention{Kind: "resume", Name: rest})
			case cmd == "/settings":
				out = append(out, slashMention{Kind: "settings", Name: rest})
			case cmd == "/setup":
				out = append(out, slashMention{Kind: "setup", Name: rest})
			case cmd == "/clear":
				out = append(out, slashMention{Kind: "clear", Name: rest})
			case cmd == "/skill" && len(parts) > 1:
				skillName := parts[1]
				skillArgs := strings.TrimSpace(strings.TrimPrefix(rest, skillName))
				out = append(out, slashMention{Kind: "skill", Name: skillName, Args: skillArgs})
			case cmd == "/skill" && len(parts) == 1:
				out = append(out, slashMention{Kind: "skill", Name: ""})
			case strings.HasPrefix(cmd, "/skill:"):
				rawTarget := strings.TrimPrefix(firstLine, "/skill:")
				rawTarget = strings.TrimPrefix(rawTarget, "/SKILL:")
				rawTarget = strings.TrimSpace(rawTarget)
				skillName := ""
				skillArgs := ""
				if strings.HasPrefix(rawTarget, "\"") {
					// Quoted skill name: /skill:"Native SDK Discovery & Authoring" extra args
					if endIdx := strings.Index(rawTarget[1:], "\""); endIdx != -1 {
						skillName = rawTarget[1 : 1+endIdx]
						skillArgs = strings.TrimSpace(rawTarget[1+endIdx+1:])
					} else {
						skillName = strings.TrimPrefix(rawTarget, "\"")
					}
				} else if strings.HasPrefix(rawTarget, "'") {
					// Single-quoted skill name
					if endIdx := strings.Index(rawTarget[1:], "'"); endIdx != -1 {
						skillName = rawTarget[1 : 1+endIdx]
						skillArgs = strings.TrimSpace(rawTarget[1+endIdx+1:])
					} else {
						skillName = strings.TrimPrefix(rawTarget, "'")
					}
				} else {
					skillName = parts[0][len("/skill:"):]
					skillArgs = rest
				}
				out = append(out, slashMention{Kind: "skill", Name: skillName, Args: skillArgs})
			}
		}
	}

	// Also extract inline /skill:name or /mcp:server tokens throughout the text (including quoted: /skill:"name with spaces")
	reQuoted := regexp.MustCompile(`(?:^|\s)/(skill|mcp):["']([^"']+)["']`)
	for _, m := range reQuoted.FindAllStringSubmatch(text, -1) {
		alreadyPresent := false
		for _, ex := range out {
			if ex.Kind == m[1] && ex.Name == m[2] {
				alreadyPresent = true
				break
			}
		}
		if !alreadyPresent {
			out = append(out, slashMention{Kind: m[1], Name: m[2]})
		}
	}

	re := regexp.MustCompile(`(?:^|\s)/(skill|mcp):([^\s]+)`)
	matches := re.FindAllStringSubmatch(text, -1)
	for _, m := range matches {
		alreadyPresent := false
		for _, ex := range out {
			if ex.Kind == m[1] && ex.Name == m[2] {
				alreadyPresent = true
				break
			}
		}
		if !alreadyPresent {
			out = append(out, slashMention{Kind: m[1], Name: m[2]})
		}
	}
	return out
}

// buildMCPDirective renders an instruction for an /mcp mention. For a bare
// server it lists the server's tools; for server:tool it directs the model to
// that tool with its input schema summary.
func buildMCPDirective(mcpMgr *mcp.Manager, mention slashMention) string {
	server := mention.Name
	toolName := ""
	if srv, tool, ok := strings.Cut(server, ":"); ok {
		server, toolName = srv, tool
	}
	var toolList []string
	for _, t := range mcpMgr.ListTools() {
		baseTool := t.Name
		if strings.HasPrefix(baseTool, t.ServerName+"/") {
			baseTool = strings.TrimPrefix(baseTool, t.ServerName+"/")
		}
		cleanServer := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(server)), "-", "_")
		tServer := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(t.ServerName)), "-", "_")
		if !strings.EqualFold(t.ServerName, server) && tServer != cleanServer {
			continue
		}
		if toolName != "" && !strings.EqualFold(baseTool, toolName) && !strings.EqualFold(t.Name, toolName) {
			continue
		}
		desc := t.Description
		if len(desc) > 120 {
			desc = desc[:120]
		}
		toolList = append(toolList, fmt.Sprintf("- %s (%s) — %s", baseTool, t.ServerName, desc))
	}
	if len(toolList) == 0 {
		return fmt.Sprintf("The user mentioned MCP %q but no matching tools are connected. Say so if the request depends on it.", server)
	}
	kind := fmt.Sprintf("server %q", server)
	if toolName != "" {
		kind = fmt.Sprintf("tool %q on server %q", toolName, server)
	}
	return fmt.Sprintf("The user mentioned MCP %s. Use its tools for this request:\n%s",
		kind, strings.Join(toolList, "\n"))
}
