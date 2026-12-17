# Changelog

All notable changes to RakitKode. Host apps (ForgeADE, KendaliAI) pin tags
from this file's releases; see CONTRACT.md for the stability policy.

## v0.11.0 — 2026-12-17

### Added
- **agentconfig**: Native config import from external agents — `ParseTarget` reads codex (`~/.codex/config.toml`), opencode (`~/.config/opencode/opencode.json`), claude (`~/.claude.json`), and agy (`~/.gemini/config/mcp_config.json`) into the canonical Config, incl. `serverUrl`, `disabled`, and array-style `command` handling.
- **agentconfig**: Canonical project config file — `LoadWorkspace` finds `rakitkode.json` up the tree (canonical schema: `providers`/`models`/`mcpServers`/`skills`/`defaults`), with legacy nested-model tolerance.
- **agentconfig**: `SeedToEngine` seeds providers, models (via `apiKeyEnv` resolution), default model, and MCP servers into the engine at startup.
- **engine**: `rakitkode.json` is auto-discovered and seeded into LLM + MCP managers on startup.
- **tui**: New `/config import [codex|opencode|claude|agy|all]` slash command merging providers/models from other agents (skips existing IDs).

### Fixed
- **mcp**: AGY (Antigravity) MCP import now reads `~/.gemini/config/mcp_config.json` (previously only the antigravity-cli path) and recognizes the `serverUrl` key so HTTP servers are typed correctly.

## v0.10.1 — 2026-12-17

### Fixed
- **Agent (`agent/`)**: Allow swarm tools (`spawn_worker`, `message_worker`, `collect_worker`, etc.) across all personas in `isToolAllowedForSession`, and added `ClearAllPinnedTools` so orchestrator sessions can reset pinned tool state cleanly.

## v0.10.0 — 2026-12-16

### Added
- **Production Agent Loop & Frame Stability (`agent/frame.go`, `agent/agent.go`)**:
  - Added `LiveFacts` and `FrameContextUpdate` (`<context-update>` delta injection) to keep the system prompt and tool schema prefix stable for KV-cache hits.
  - Added `FinishReason == "length"` (`max_tokens`) auto-continuation, `IsThinkingUnboundError` recovery (`stripThinkingBlocks`), and `Withheld Images` wire fallback (`llm/image_fallback.go`).
- **History Sanitization & Pre-Execution Guards (`agent/history_sanitize.go`, `agent/loop_detector.go`, `agent/message.go`)**:
  - Added `sanitizeRestoredMessages` and `sanitizeCancelledMessages` on session load, compaction, and turn cancellation to prevent orphaned `tool_result` or dangling `tool_call` errors.
  - Added pre-execution normalized JSON doom-loop blocking (`IsConsecutiveDoomLoop`) and explicit `ArgError` rejection for malformed JSON tool arguments.
- **Structured Compaction & Context Gauge (`agent/compaction.go`, `llm/context_gauge.go`, `llm/retry.go`, `llm/models.go`)**:
  - Added budget-aware compaction (`collapseToolResults`, `selectCarryTail`, `summarizeWithLLM` with deterministic fallback), `ContextGauge` tracking, proactive pre-overflow compaction, per-failure-kind `RetryPolicy`, and `ProbeServedContextWindow` for local servers.
- **Tool Hardening & Observability (`tools/file_state.go`, `tools/deadline.go`, `tools/sanitize.go`, `agent/ledger.go`, `agent/otel.go`)**:
  - Added canonical file keys, SHA-256 digest staleness checks, per-file write mutexes (`AcquireFileLock`), pause-aware `Deadline`, `SanitizeToolInput`, `RunLedger`, and lightweight JSONL `EmitOTelSpan`.

### Performance
- **Instant TUI Startup (`mcp/connection.go`, `engine/engine.go`, `cmd/rakit/main.go`)**:
  - Parallelized MCP server startup with a 15s per-server timeout and added `Engine.ConnectMCPAsync` so `rakit` TUI/interactive modes launch immediately without blocking on `npx`/`python` MCP handshakes.

### Fixed & Removed
- **Eliminated Repeated Summary/Plan Loops (`agent/agent.go`, `agent/goal.go`, `agent/phase.go`)**:
  - Scoped `"Stop exploring..."` to read-only/plan mode, recognized action triggers (`"terapkan"`, `"apply"`, `"execute"`, etc.) in `DetectGoalIntent` and `ClassifyTaskTier`, and prevented stale completed `sess.Tasks` from forcing `PhaseWrapup` at the start of a new user turn.
- **Codebase Cleanup (`decisions/`, `scripts/`, `cordis/`, `llm/reasoning.go`, `tools/skills_plugins_memory.go`)**:
  - Removed the `decisions` (Jev/Pandu-Micro local weight model), `scripts`, and `cordis` packages, and modularized `agent/session_store.go`, `llm/reasoning.go`, and `tools/skills_plugins_memory.go`.

## v0.9.10 — 2026-12-14

### Fixed
- **Allow `load_mcp_tools` Across All Personas (`agent/agent.go`)**:
  - Added `load_mcp_tools` to the universal coordination tools whitelist in `isToolAllowedForSession`, preventing persona tool-category filters (`orchestrator`, `coding`, `planning`, etc.) from stripping `load_mcp_tools` out of `toolDefs`.

## v0.9.9 — 2026-12-14

### Added
- **Live Streaming Markdown Rendering (`cmd/rakit/tui/transcript.go`)**:
  - Renders streamed assistant responses as formatted markdown in real time (100ms throttled `renderMarkdown` cache) so writing and final output look identical without layout jumps or per-token CPU overhead.

## v0.9.8 — 2026-12-14

### Performance
- **Lazy / Deferred MCP Tool Loading (`tools/registry.go`, `agent/agent.go`)**:
  - Added `DefinitionsWithDeferredMCP` and `MCPServerSummary` so initial requests send only core tools plus a compact server summary instead of loading all connected MCP schemas upfront (~71k → ~10k initial tokens).
  - Added `load_mcp_tools` core tool and `/mcp:<server>` auto-activation, emitting only canonical `mcp__<server>__<tool>` definitions without duplicate unprefixed aliases.
- **Slim System Prompt & Context Layers (`agent/agent.go`, `agent/definitions.go`, `skills/skills.go`)**:
  - Condensed `buildSystemPrompt`, `buildOrchestrationContext`, `buildProjectContext`, `CatalogMarkdown`, and lowered initial `memoryMgr.FormatPromptBudget` from `4000` to `1500`.

### Added
- **Per-Turn TPS (`tok/s`) Telemetry (`agent/agent.go`, `cmd/rakit/tui/tui.go`, `cmd/rakit/tui/transcript.go`)**:
  - Measures active LLM token streaming duration across text, reasoning, and tool-call deltas (excluding TTFT, tool execution, and approval waits) and displays `tok/s` in both the transcript turn footer and the composer activity line.

### Changed & Fixed
- **Calm Desaturated TUI Palette & Typography (`cmd/rakit/tui/theme.go`, `cmd/rakit/tui/transcript.go`)**:
  - Updated canvas (`#13161f`), sidebar (`#10131b`), and input surface (`#1b1f2c`) to a low-glare dark theme with soft off-white (`#e2e8f0`) markdown prose, `#f8fafc` bold text, and muted sand/periwinkle accents.

## v0.8.1 — 2026-12-07

### Fixed
- **Keyless LAN/Private & Custom Provider Support (`llm/provider.go`, `engine/engine.go`)**:
  - Added `IsLocalBaseURL` and `AllowsEmptyAPIKey` so loopback, `.local`/`.localhost`, RFC1918 private IPs, link-local, unix sockets, and custom providers with an explicit `BaseURL` can run without an API key.
- **Stale Provider Prefix Re-routing (`llm/provider.go`)**:
  - Updated `FindProviderForModel` and `ChatWithModelStreamDetailed` to fall through and strip stale provider prefixes when the prefixed profile's `AvailableModels` catalog does not list the model, allowing the actual owning profile to handle it.
- **Formatting & Git Hygiene (`llm/zai_quota.go`, `cmd/rakit/tui/transcript.go`, `.gitignore`)**:
  - Applied `gofmt` to `llm/zai_quota.go` and `cmd/rakit/tui/transcript.go` to pass CI formatting checks, and ignored `.worktrees/`.

## v0.8.0 — 2026-12-04

### Added
- **Interactive TUI Wizards & Importers (`cmd/rakit/tui/`)**:
  - `/provider`: Add OpenAI-compatible or Anthropic-compatible providers, auto-fetch models on key entry, refresh latest models (`f`), enable/disable (`Space`/`e`), and delete (`d`).
  - `/mcp`: Smart CLI (`claude mcp add`, `opencode mcp add`, `codex mcp add` — stdio & HTTP + `--bearer-token-env-var`) and JSON (`mcpServers`, object, array) importer (`mcp/import_parse.go`) with preview, toggle, and reconnect.
  - `/skills`: Interactive skills browser & installer (`skills/install.go`) supporting GitHub repo/tree/blob URLs, raw `SKILL.md` URLs, local paths, and scope toggle (`workspace`/`global`).
  - `/usage`: Global & per-session token usage report aggregated by model and provider (`llm` & `agent` metrics).
- **Z.AI GLM Coding Plan Quota Monitor (`llm/zai_quota.go`)**:
  - Automatically detects Z.AI / BigModel Coding Plan endpoints and displays 5-hour and weekly quota percentages in the TUI header, status bar, `/status`, and `/usage`.
- **Automatic Context Window Detection (`llm/models.go`, `llm/provider.go`)**:
  - Learns `context_length` / `max_model_len` / `inputTokenLimit` from `/models` metadata, parses `-1m`/`-512k`/`-256k` model suffixes, updates modern model families, and raises the unknown-model default to `512k`.
- **Pandu-Micro Embedded Binary & 2048-dim Bilingual Router (`decisions/`, `scripts/`)**:
  - Migrated from `weights_generated.go` + `model_weights.json` to compact `//go:embed weights.bin` (`PMW1` format), added 2048-dim word-bigram features, dropout regularization, and 118 Indonesian slang/code-switching edge cases (`80.2%` held-out accuracy).

### Changed & Fixed
- **TUI UX & Rendering (`cmd/rakit/tui/`)**:
  - Full-width fixed bottom input dock, 10 FPS Braille animated loader with live phase (`running <tool>`, `thinking…`, `writing…`), effort & thinking indicators, distinct badges for Core Tools / `⚡ MCP` / `✦ SKILL` / `◈ SUBAGENT`, and description-fallback filtering in `/`.
  - Fixed `Ctrl+O` to toggle both tool outputs and Thought blocks.
  - Updated `/sessions` to sort newest-first and open the interactive session picker (`↑`/`↓`, `Enter` to switch).

## v0.7.0 — 2026-12-03

### Added
- **Isolated Git Worktrees for Sub-agents (`worktree/`, `agent/agent.go`)**:
  - Provisions isolated worktrees under `.worktrees/<session-id>` on `agent/<session-id>` branches for mutating sub-agents in git repositories (opt-out via `RAKIT_SUBAGENT_WORKTREE=0`).
- **Non-destructive Smart Context Fitting (`agent/context_view.go`)**:
  - Builds a compacted provider request view while keeping canonical session history intact, preserving atomic `tool_call`/`tool_result` groups, initial task, and recent turns.
- **Post-Edit Verification Guard (`agent/verification.go`, `agent/agent.go`)**:
  - Nudges the agent via volatile `<system-reminder>` when files were edited in a turn without running a build/test check afterwards.
- **Opt-in MCP Web Search Backends (`mcp/http.go`, `tools/web_tools.go`)**:
  - Added `mcp.CallHTTP` / `mcp.CallAnonymousHTTP` with `MCP-Protocol-Version` negotiation and `DELETE` session teardown.
  - Added opt-in `parallel` (`https://mcp.parallel.ai/mcp`), `exa` (`https://mcp.exa.ai/mcp`, optional `EXA_API_KEY`), and `firecrawl` (`https://mcp.firecrawl.dev/v2/mcp`, optional `FIRECRAWL_API_KEY`) search backends via `backend` arg or `RAKIT_SEARCH_BACKENDS`.
- **TUI Revamp (`cmd/rakit/tui/theme.go`, `sidebar.go`, `tui.go`, `landing.go`)**:
  - Cohesive dark-slate palette, header divider, and a responsive right-hand context sidebar (`F2` toggle) showing session, model/token/cost metrics, active tasks, and shortcuts.

### Security & Hardening
- **SSRF Protection in `web_fetch` (`tools/web_tools.go`)**:
  - Blocks non-HTTP(S) schemes, `localhost`/`.local`, and loopback, RFC1918 private, and link-local (`169.254.169.254`) IPs across dialer and redirects.
- **Default Line-Window Cap on `read` (`tools/core_tools.go`)**:
  - Caps unpaged reads at 2,000 lines with a paging header to prevent context blowups on large files.

### Changed
- **Codebase Slimming (~5,000+ LOC removed)**:
  - Removed unused `agentclirc/` and `conffmt/` packages and replaced the legacy `harness/` package with a focused `agent/scheduler.go`.

## v0.6.1 — 2026-11-23

### Fixed
- **Extended Stream Idle Timeout & Auto-Retry** (`llm/provider.go`, `agent/agent.go`):
  - Increased `DefaultStreamIdleTimeout` from 45s to 180s (3 minutes) and `ResponseHeaderTimeout` to 180s, preventing premature timeouts during heavy prefill workloads with large tool context (e.g. web search results, studio documents) on deep reasoning models.
  - Added dynamic override via `RAKIT_STREAM_IDLE_TIMEOUT` and `LLM_STREAM_TIMEOUT`.
  - Added automatic step retry with backoff and auto-compaction when a stream idle timeout occurs, preventing transient provider delays from aborting active multi-step turns.

## v0.6.0 — 2026-11-23

### Added
- **Long Horizon Autonomous Goal Harness** (ported from DeerFlow):
  - **Thread-scoped Goal State (`agent/goal.go`)**: Persistent `GoalState` tracking objectives, continuation budgets (default 25 steps, up to hundreds), no-progress breaker thresholds (default 2), operation fingerprints (`SeenOperationKeys`), and typed blocker taxonomy (`none`, `missing_evidence`, `needs_user_input`, `run_failed`, `external_wait`, `goal_not_met_yet`).
  - **Operation Progress Tracking (`ObserveGoalOperations`)**: Fingerprints successful tool executions `[tool, args_hash, output_hash, output_len]` to distinguish real tangible progression from repeated circular calls.
  - **Goal Completion Evaluator (`EvaluateGoalCompletion`)**: Strict evaluation against visible conversation evidence (assistant prose, tool invocations, and truncated tool results) to determine goal satisfaction or blocker cause.
  - **Autonomous Continuation Engine**: Automatically loops and injects hidden continuation directives (`<goal_continuation>`) when the evaluator verdict is `goal_not_met_yet` and continuation budget remains, eliminating manual "continue" prompt cycles.
  - **Automatic Goal Detection (`DetectGoalIntent`)**: Automatically infers goal mode from conversational task requests in Indonesian and English (e.g. `"tolong fix ... sampai selesai"`).
  - **Goal Synthesis from Conversation (`SynthesizeGoalFromChat`)**: `/goal from-chat [guidance]` analyzes agreements, constraints, and stopping criteria across recent turns to synthesize self-contained objectives.
  - **Premature-Exit Guard (Todo / Task Guard)**: Intercepts premature text-only responses when `sess.Tasks` has incomplete items (`pending` / `in_progress`), injecting task completion reminders and maintaining reasoning loop engagement.
  - **Empty-Response Guard**: Nudges the model when it exhausts its reasoning thoughts without outputting content or tool calls.
  - **Unbounded Reasoning Steps & Configurable Step Cap** (`agent/agent.go`, `engine/engine.go`): Configurable step cap via `RAKIT_MAX_STEPS` or `SetMaxSteps`. In Long Horizon goal mode or with `RAKIT_MAX_STEPS=0`, steps are unbounded (matching Claude Code & OpenAI Codex behavior).
  - **Task Continuity across Compaction**: Injects full task ledger status into volatile context so active plans and goal progress survive context window trimming and compaction.
  - **TUI & CLI `/goal` Command**: Added `/goal` slash command with status, clear, from-chat, and custom goal objective execution, alongside real-time goal continuation and completion badges in the transcript.
  - **Goal Event Wire Contract**: Added `AgentGoalEvaluation`, `AgentGoalContinue`, and `AgentGoalMet` to `events.Bus`.

### Fixed
- **SSE Streaming Timeout & Interruption** (`llm/provider.go`):
  - Removed hard 180s HTTP client timeout that forcibly aborted extended reasoning/thinking model streams.
  - Bounded initial connection by `ResponseHeaderTimeout: 120s` and context cancellation while allowing open-ended token streaming.
  - Hardened `parseSSEStream` to return scanner errors if the stream was aborted before outputting content or tool calls, preventing silent empty-response completions.


## v0.5.1 — 2026-11-17

### Added
- **BM25 relevance scoring** for brain fact retrieval: IDF-weighted matches,
  length normalization, naive singular/plural collapsing; pitfall facts keep
  a small flat applicability edge so near-tie warnings surface first;
  single-locked-pass scoring (BriefFor @1500 facts: 1.8ms → 0.9ms).
- **Optional local embeddings** (off by default): pure-Go Pandu-Micro
  encoder (brain/embedder.go) loading the RKBE-v1 container exported by
  pandu-jev `export_go.py`; cosine similarity blends into BM25 retrieval
  (weight 4.0); parity vs PyTorch verified to ~5e-08; zero cost when no
  weights are present.

## v0.5.0 — 2026-11-17

### Added
- **Brain — persistent project memory** (`brain/` + `docs/BRAIN.md`):
  - Per-project store of immutable facts (JSONL, bi-temporal
    valid_at/invalid_at supersession — never LLM-deleted), session digests,
    and freeform notes under `store.ProjectDir("brain", ws)`.
  - Deterministic end-of-turn consolidation: decisions, pitfalls, and
    session digests mined from the tool trace and transcript (no LLM calls).
  - `<project_brain>` prompt block: bounded (2400 chars) with visible budget
    header, computed once per turn (prompt-cache safe), applicability
    filtered (term + path overlap; pitfalls outrank decisions at equal
    relevance; no user message → no injection).
  - Model tools: `write_note`, `search_brain`, `read_digest`.
- **Orchestration signals**: rule-based thrash alarm (≥3 consecutive tool
  failures or ≥3 identical tool+args repetitions) emitting
  `agent:loop_warning` + system-reminder nudge; workflow-phase tracking
  surfaced in the orchestration context.

### Fixed
- Per-project memory now loads at turn start (`SetWorkspace` gap: the first
  turn of a new session could miss project memory entirely).
- Dormant hooks now fire: `SessionStart` (create + load), `SessionEnd`
  (delete), `PreCompact` (before `CompactSession`; exit 2 blocks it).
- `CompactSession` no longer self-deadlocks calling `hooksSnapshot` while
  holding the manager write lock.

## v0.4.0 — 2026-11-05

### Added & Revamped
- **TUI Revamp & Landing Screen**:
  - Added dedicated landing screen (`landing.go`) displaying agent identity, workspace directory, active model, permission mode, quick slash command hints, and keybindings.
  - Relocated model, cache, and token throughput indicators to the bottom status bar (`renderStatusBar`), keeping the top header clean and uncluttered.
  - Implemented `/new` session command that cleanly resets context, flushes transcript, and returns the view to the initial landing screen.
- **Scroll Engine & Navigation**:
  - Full mouse wheel and trackpad two-finger scrolling support via `tea.MouseModeCellMotion` with safe event suppression to prevent terminal escape leaks.
  - Comprehensive keyboard scroll navigation: `PageUp`/`PageDown` and `Ctrl+B`/`Ctrl+F` for page jumps, `Shift+Up`/`Shift+Down` and `Alt+Up`/`Alt+Down` for 3-line scroll, and smooth line-by-line scrolling via `Up`/`Down` when unpinned.
  - Instant bottom snap on `Esc`, `End`, or drafting a new prompt.
  - Contextual status bar scroll hints (`↑ pgup/wheel scroll`, `↑↓ scroll · esc bottom`).
- **Terminal Hygiene**:
  - Input sanitizer (`sanitizeKeyPress`, `stripCPR`) drops stray CPR reports, SGR mouse codes (`<...M`), and OSC queries from entering textarea.
- **Interactive Tool Approval Box**:
  - In-place interactive grant/deny prompt (`[y] grant · [a] grant always · [n] deny`) interrupting execution during mutating tool calls.
- **Tool Search & MCP Mockups**:
  - Vector/lexical tool discovery via `tool_search` across large tool registries.
  - JSON-RPC 2.0 stdio dummy MCP server (`mock_mcp_server.py`) and mock skills (`mock-code-audit`) for integration testing.

### Host adaptation notes
- ForgeADE: pin bumped `v0.3.3` → `v0.4.0`. Full backwards compatibility preserved across all Tier 1 engine packages.

## v0.3.3 — 2026-11-04

Integration-sync patch: no engine API changes since v0.3.0. Released so both
host apps can pin the same tag.

### Host adaptation notes
- KendaliAI: pin bumped v0.3.0 → v0.3.1; builds and tests green against the
  published module.
- ForgeADE: pin jumped v0.2.16 → v0.3.1. The engine module now requires
  go ≥ 1.27.2, so ForgeADE's `go.mod` and `go.work` move to 1.27.2 in the
  same iteration; the v0.3.0 surface is otherwise compatible with the
  v0.2.16 call sites it uses.

## v0.3.0 — 2026-10-25

### Added
- Prompt-cache foundation: the system prompt is split into a stable prefix
  (identity, project conventions, skills, memory) and a volatile
  `<system-reminder>` tail (git status, budget, todos, notifications,
  summaries). The transcript is no longer slid one message per step; windows
  only open in large chunks after a real context overflow.
- Deterministic prompt assembly: sorted plugin prompts and context-summary
  files, stable tool order, no git status inside the cached prefix.
- Cache accounting: `stream_options.include_usage`, OpenAI
  `prompt_tokens_details.cached_tokens`, Anthropic
  `cache_read_input_tokens` / `cache_creation_input_tokens`, DeepSeek
  `prompt_cache_hit_tokens`, and normalized `CachedTokens`.
- Anthropic cache strategy: four breakpoints (tools, system, previous-turn
  tail, current tail).
- OpenAI `prompt_cache_key` for routing affinity; Zhipu/GLM providers
  (`ZHIPU_API_KEY` / `GLM_API_KEY`).
- TUI: transcript hydration for `--continue`/`--session`, inline colored
  unified diffs for edit/write, and diff expand/collapse.
- Sub-agent pool: concurrent-child cap (default 4, `RAKIT_MAX_SUBAGENTS`) and
  configurable delegation depth (default 3, `RAKIT_MAX_SUBAGENT_DEPTH`), with
  `agent:subagent_update` progress events. Pool slots are released when a
  child turn finishes.
- Long-running durability: the background-task registry persists to
  `<home>/background_tasks.json`; tasks that were running when the process
  exited are marked `lost` (their log file stays readable). Schedules persist
  to `<home>/schedules.json`, cron expressions (5-field) are re-armed on
  startup, and missed one-shot timers fire on restore.
- Steering modes: `SteerMessage` interrupts the in-flight step;
  `SteerMessageQueued` waits for the next loop boundary. TUI `/queue`.
- TUI: `/tasks` panel (background tasks, sub-agents, task ledger, `/tasks stop
  <id>`), context-window percentage in the status line (`llm.ContextWindowFor`),
  `ctrl+↑/↓` block cursor with per-block expand/collapse, and persistent input
  history (`<home>/history`, `ctrl+p`/`ctrl+n`).
- MCP: streamable HTTP transport (URL + optional headers, `Mcp-Session-Id`),
  server notifications (`tools/list_changed` refreshes the tool list;
  `SetNotificationHandler` for progress/logging/message), and tool annotations
  (`readOnlyHint`/`destructiveHint`/title) wired into permissions and the
  scheduler. Remote servers no longer require stdio.
- Skills: `when_to_use`, `allowed-tools`, and `version` frontmatter; the
  catalog surfaces applicability and `${SKILL_DIR}` expands in loaded bodies.
- `rakit doctor`: one-glance diagnostics for providers, MCP servers, skills,
  plugins, permissions, hooks and long-running tasks (never prints API keys).
- `docs/cache.md`: prompt-cache design, provider behaviour and contributor
  rules.
- Memory: relevance/recency-ranked injection with a 4k-character budget, plus
  rule-based post-turn extraction of durable user preferences ("always…",
  "never…", "prefer…") with duplicate suppression.
- Workspace index: the lazy symbol index is wired into the engine and exposed
  as the read-only `symbol_search` tool (exact name + prefix fallback).
- Goal mode: `rakit run --goal` continues across turns until the task ledger is
  complete, bounded by `--max-iterations` and `--budget-tokens`.
- Sub-agent `output_schema` is now validated; results carry
  `structured_output_valid` / `structured_output_error`.
- Plugin marketplace: local (`file`) and `url` marketplace manifests,
  `known_marketplaces.json` / `installed_plugins.json`, install/uninstall into
  the global plugin dir, and TUI `/plugins` (`install`, `uninstall`, list).
  `Engine.ReloadPlugins` re-registers tools after a change.
- TUI: `@`-mention file completion (walk workspace, `↑/↓`, tab/enter inserts)
  and submitted `@path` tokens are attached as mention context.
- MCP: `resources/list|read` and `prompts/list|get` are exposed as the
  read-only `mcp_list_resources`, `mcp_read_resource`, `mcp_list_prompts` and
  `mcp_get_prompt` tools.
- TUI: `ctrl+k` opens the command palette (the slash menu without typing `/`).
- Incremental indexing: successful `write`/`edit`/`multiedit` calls notify the
  engine, which updates the symbol index and filename index immediately
  (`ToolRegistry.SetFileChangeHandler`).
- Cache diagnostics: `llm.PrefixFingerprint` hashes the stable system+tools
  prefix; `RAKIT_DEBUG=1` logs it per request so cache busts are visible.
- Permission engine (`permission`): modes `plan|build|edit|yolo|auto`,
  per-tool allow/deny/ask rules from `~/.rakit/settings.json` and
  `<workspace>/.rakit/settings.json`, per-call decisions, project/session
  rules, and typed literal rules like `Bash(git push:*)` / `Edit(src/**)`.
- Hooks (`hooks`): Claude-Code-compatible `hooks.json` (global + workspace)
  for `PreToolUse`, `PostToolUse`, `UserPromptSubmit`, `Stop`, `SessionStart`,
  `SessionEnd`, `PreCompact`. Exit code 2 blocks with a reason; JSON output
  can modify tool input or append context.
- Checkpoints (`checkpoint`): files touched by a mutating batch are snapshotted
  (plus a `git stash create` tree) and restorable via `/undo` and
  `Engine.UndoLast`.
- Resume journal: interrupted approval/question turns are recovered on startup
  and resumable via `/resume` / `Engine.ResumeTurn`; tools are never
  re-executed automatically.
- Real plan mode tools `enter_plan_mode` / `exit_plan_mode`; plans are written
  to `<workspace>/.rakit/plans/`.
- `ToolSpec` classification metadata (read-only / destructive / approval /
  side-effect scope / timeout / max output) is the single source for the
  scheduler, permissions and the agent loop.
- LLM retry with jittered exponential backoff for 429/5xx/network errors,
  `Retry-After` support, and byte-identical retry bodies.
- New events: `agent:updated`, `agent:usage`, `agent:tool_progress`,
  `agent:permission_request`, `agent:subagent_update`, `agent:compaction`,
  `agent:turn_resumed`, `agent:plan_update`.
- TUI: `/mode`, `/undo`, `/resume`; approval prompts can be denied with
  `esc`/`ctrl+c`; submitting while busy now steers the turn instead of
  dropping the draft.

### Changed
- Tool failures are fed back to the model instead of ending the turn; only
  repeated consecutive failures stop it.
- Denied tool calls get an error result immediately; asks pause per call.
- Repository consolidation: the legacy crush-architecture port under
  `internal/` and `cmd/rakitkode` has been removed. The top-level packages
  (`agent`, `harness`, `llm`, `tools`, …) are the single runtime and the
  only engine surface. Legacy code remains available on the
  `legacy-rakitkode` branch.
- `cmd/rakit` is the only CLI. Version is injected at build time
  (`-ldflags -X main.Version=…`); `make build` produces `bin/rakit`.

### Changed
- TUI: CommandCode-style layout — one activity line above the input (spinner,
  verb, elapsed time, output tokens), a `❯` input prompt, permission mode in
  the footer with `shift+tab` cycling, and `?` for shortcuts.
- TUI: tool blocks use uppercase labels (`READ`, `BASH`, `WRITE`), durations,
  and line-numbered code panes when expanded; thoughts render as
  `⏺ Thought for Ns (ctrl+o)`; turns are separated by a blank line.
- TUI: `/resume` opens a session picker (updated time, state, message count,
  token usage, title) newest-first with type-to-filter; `/resume-turn` keeps
  the interrupted-turn behavior.
- TUI: the input is re-focused automatically after submit, turn end and
  session switches, so no click is needed before typing again.
- TUI: terminal cursor-position reports (e.g. `[46;75R`) are filtered instead
  of leaking into the prompt as text; `CursorPositionMsg` is ignored.
- TUI: the spinner runs at 5 FPS with a single tick chain. The previous code
  scheduled an extra tick every frame, multiplying the frame rate over time.

### Fixed
- CI portability: shell commands now resolve `/bin/zsh` → `/bin/bash` →
  `/bin/sh` (or `cmd.exe` on Windows) instead of assuming zsh exists.
- Windows builds: process-group handling lives in `proc_unix.go` /
  `proc_windows.go`, removing Unix-only `syscall` usage from shared code.
- `search` is now functional in the CLI/engine path. The engine wires the
  workspace into `SearchManager`, and `path` scopes results to a
  subdirectory instead of being dropped by the adapter.
- Tool definitions are emitted in a deterministic registration order.
  `ToolSpec.Order` removes the Go map iteration that randomised the tool
  array on every request — a prerequisite for prompt-cache hits on
  DeepSeek, GLM, OpenAI and Anthropic.

## v0.2.8 — 2026-10-17

### Added
- Local Decision Small Neural Model (`SmallNeuralEngine`):
  - In-process Multi-Layer Perceptron trained via Python (`scripts/train_small_model.py`) and embedded in pure Go (`small_model.go`, `weights_generated.go`).
  - Zero external dependencies: requires no local model server, Ollama, or Python runtime at inference time.
  - Sub-100 microsecond (<0.1 ms) inference for tool category routing, confidence scoring, `needs_tools` probability, and sub-agent role prediction.
  - Automatically activates when Jev API key is not configured or when Jev remote API errors/times out.
- Co-Development Model (`CONTRACT.md`):
  - Updated stability contract to reflect active co-development across sister repositories (`my-agent`), removing artificial frozen backward-compatibility barriers in favor of atomic, lockstep iteration with ForgeADE and KendaliAI.

## v0.2.7 — 2026-10-17

### Added
- Local Smart Decisions Engine (`jev.LocalDecisionEngine`):
  - Local small model integration via OpenAI-compatible endpoints (Ollama, vLLM, LMStudio, e.g. `qwen2.5-coder:0.5b`, `llama3.2:1b`) with sub-second timeout and offline resilience.
  - Sub-millisecond embedded classifier with semantic category vector scoring (`explore`, `read`, `modify`, `execute`, `git`, `web`, `skills`, `mcp`).
  - Proactive tool safety evaluator (`AssessToolSafety`) categorizing operations into Risk levels (Safe, Low, Medium, High, Critical) to protect against destructive commands, path escapes, and credential exfiltration.
  - Automatic failure reflection (`SuggestReflection`): hints injected into tool errors for self-healing loops on syntax errors, diff mismatches, and command failures.
  - Subagent role router scoring candidate suitability.
- Super Harness Capabilities:
  - Model pricing and live cost tracking (`llm.EstimateCost`, `llm.FormatCost`) covering Claude, OpenAI, DeepSeek, Gemini, and local models.
  - Automatic session cost accumulation and reflection in `agent.Session`.
  - Macro-compaction in harness turn loop to prevent context exhaustion when micro-compaction is insufficient.
- TUI: new slash commands `/cost` (display session token breakdown, pricing details, and total estimated expense) and `/diff` (review uncommitted git changes directly within the TUI).
- TUI: status bar and `actionStatus` now display real-time estimated session cost alongside context tokens.
- TUI: structured tool-call blocks rendered Claude-Code style — a colored
  `⏺` headline with a per-tool label and argument echo (`Bash(ls -la)`,
  `Read(file.go)`), a `⎿` result preview (3 lines collapsed, full output via
  `ctrl+o`), durations, and a distinct color for MCP-bridged tools
  (`server:tool`). MCP names are recognized in both `server/tool` and
  `mcp__server__tool` forms.
- TUI: new slash commands — `/mcp` (server table with status dots, tool
  counts, last errors; `on|off <name>` toggling, `reconnect` running async
  off the UI goroutine), `/skills` (listing with adaptive columns;
  `/skills <name>` detail), `/tools` (core + MCP tools grouped by server),
  `/status` (session/model/tokens/tools/env panel), `/compact` (async
  history compaction), `/effort low|medium|high|off` (reasoning-effort hint).
- TUI: header now shows MCP servers up/total + connected tool count and the
  installed-skill count; the status bar shows context-window tokens.
- TUI: rotating working verbs behind the spinner while a turn runs.
- TUI: `shift+enter` inserts a newline on terminals with keyboard-enhancement
  support; `pgup`/`pgdown`/`home`/`end` and mouse-wheel scrolling with a
  stick-to-bottom pin (scroll up to read, back down to resume following).
- Thinking blocks record how long the model reasoned and show
  "✻ thinking for 3s · preview (tab expands)" once sealed.

### Fixed
- TUI: transcript now soft-wraps long lines. The bubbles viewport defaults
  to horizontal scrolling, so one over-long line (e.g. the hint banner)
  shifted every row sideways and truncated the left edge.
- TUI: typing no longer scrolls the transcript. Viewport keys were fed the
  whole key stream, and its default map binds plain letters (`f`/`b`/`d`/
  `j`/`k`/space) to paging — typing "medium" yanked the view. Keys now
  reach the viewport only through the explicit scroll bindings; mouse wheel
  is forwarded directly.
- TUI: MCP header counters accumulated on every session refresh (`mcp 1/4`
  for two servers); they reset per refresh now and only count enabled
  connected servers.
- TUI: `/model` prefix matching hijacked the slash menu for any input
  starting with `/model`-ish text (typing `/m` on the way to `/mcp` was
  safe, but `/modelx` opened the picker); the trigger is now the exact
  command word.
- TUI: `/mcp off <name>` no longer persists a stale `connected` status on
  the disabled server.
- CLI: `rakit chat`/`tui` fall back to the plain line REPL when stdin/stdout
  are not a terminal instead of dying on a bubbletea TTY error.

### Changed
- TUI: model picker rows render the provider dim and the model bright, with
  a `❯` cursor; the command menu uses the same cursor.
- TUI: models display as `ProviderName/model` (e.g. `Kenari/glm-5-3-flash`)
  in the picker, header, `/status`, and the switch echoes — the raw
  provider id (`prov-1788…/model`) stays the functional key underneath and
  is never shown. A session pinned to the bare model name no longer
  duplicates its row in the picker.
- TUI: streaming thinking renders compactly — the `✻ thinking…` header plus
  the last few reasoning lines — instead of dumping the full reasoning and
  scrolling its header off screen. Tab still expands a sealed block to the
  full body.
- TUI: the slash menu windows around the selection (max 8 rows) and its
  height is reserved in the layout, so the footer can no longer clip past
  the window bottom (visible on 24-row terminals); the layout re-splits
  whenever an overlay opens, closes, or filters.
- TUI: the startup banner no longer repeats the app header; it is one hint
  line (`/help commands · /model pick model · …`).

## v0.4.0 — 2026-10-17

### Added
- Layered canonical config: base `~/.rakit/agent-config.json`, optional
  per-app overrides merged on top (`agentconfig.Merge` / `LoadLayered`).
- `rakit agentconfig sync -override <path>`: generate native configs from
  base + an app override layer.
- `agentconfig.SyncToEngineDir` / `UpsertProviderProfiles`: propagate the
  canonical registry into (and back from) an app's engine config files.
  `SyncToEngineDir` upserts — engine-side entries the canonical config does
  not know are preserved — and only writes stdio MCP servers (HTTP/SSE
  stay canonical-side until the engine gains remote transports).

### Changed
- Canonical config moved from `~/.config/agent-config/agent-config.json` to
  `~/.rakit/agent-config.json`: the engine home is the base layer; apps keep
  their own engine-format copies (duplication is intentional) and may layer
  overrides.

## v0.2.3 — 2026-10-17

### Fixed
- Thought scanner: gateways that strip reasoning tags per chunk (deepseek via
  OpenAI-compatible gateways) left orphan `<` characters that leaked into the
  visible assistant text as broken markup. The scanner now drops tag-like
  orphan brackets while preserving legit prose (`x < 10`).

## v0.2.4 — 2026-10-17

### Fixed
- Parallel tool calls lost their arguments ("Arguments provided: null",
  empty `command`). Some gateways re-send the complete tool-call arguments
  JSON on consecutive stream chunks; the accumulators (llm layer and the
  agent's delta assembler) concatenated the duplicates into invalid JSON.
  Merging is now idempotent — a complete JSON object re-send replaces the
  accumulated value, true fragments still concatenate. Hit hardest by
  research sub-agents firing parallel `find`/`search`/`read` calls.

## v0.2.5 — 2026-10-17

### Fixed
- Sub-agent spawn storms: a blocked `invoke_subagent` waited only 120 s, so
  research sub-agents still working looked "truncated/failed" and the parent
  re-spawned duplicates (4 sub-agents for one task). Defaults raised
  (blocked wait 120 s → 300 s, poll 30 s → 120 s), running results now carry
  an explicit `next_step` ("do NOT spawn a duplicate; keep polling"), and the
  system prompt forbids duplicate sub-agents for a running task.

## v0.2.6 — 2026-10-17

### Changed
- Clarified the sub-agent rule: running multiple sub-agents in parallel for
  different subtasks is encouraged (dispatch together in one block); only
  same-task duplicates are forbidden — poll a running sub-agent instead of
  re-spawning it.

## v0.2.2 — 2026-10-17

### Fixed
- Goal tracking: every message's first line was treated as an active "goal",
  which made the system prompt mandate `update_tasks` decomposition even for
  simple greetings ("hi there"). Goals are now tracked only from explicit
  `/goal` directives.
- Persona precedence: the system prompt now states it overrides any
  conflicting persona/identity instructions injected by the model provider
  or gateway (e.g. upstream "MiMo/OpenClaw" prompts served by gateways).

## v0.2.1 — 2026-10-17

### Added
- `agentconfig`: adapters that generate the native configuration of the
  coding agents (OpenCode, Pi, Oh My Pi, Claude Code, Codex) directly from
  the engine home config (`providers_config.json`, `mcp_servers.json`) —
  no separate canonical file. `rakit agentconfig [-targets …] [-db
  kendaliai.db]`; existing native entries (e.g. per-agent servers) are
  preserved and `.bak` copies are kept.
- `agent.Manager.SetSessionModel(sessionID, model)`: per-session model
  switching.
- TUI (`rakit` chat): alt-screen shell, markdown rendering, live spinner,
  interactive `/model` picker applying to the current session,
  auto-collapsing thinking, engine logs silenced, layout fits embedded
  terminal panels.
- jev routing credentials configured from host app settings
  (`Router.SetAPIKey`/`SetEndpoint`); `.env` scanning removed.

### Fixed
- Turn loop: LLM errors were misread as mid-turn steering and retried
  forever; they now end the turn with a visible error message.
- `llm`: ResponseHeaderTimeout 30s → 120s; jev timeout 1.2s → 3s.

## v0.2.0 — 2026-10-17

### Added
- `agent.ManagerOptions` + `agent.NewManagerWithOptions`: the stable
  constructor. New harness capabilities land as optional fields — hosts that
  construct with options never break. The positional `NewManager` is
  deprecated and frozen at the v0.1.x signature.
- `agent.Manager.SetSessionModel(sessionID, model)`: per-session model
  switching without touching the engine-wide default.
- `engine.Options` optional pre-built components (`LLMClient`, `Tools`,
  `Skills`, `Plugins`, `MCP`, `Memory`) for hosts that construct their own
  managers; engine accessors `LLM()`, `Tools()`, `MCP()`, `Plugins()`,
  `SkillManager()`, `Memory()`.
- `CONTRACT.md` (stability tiers) and the events payload contract
  (`events/doc.go`).
- `jev.Router.SetAPIKey` / `SetEndpoint`: routing credentials come from host
  app config; the `.env` file scanning was removed (env `TYPESAFE_API_KEY`
  remains a fallback).

### Fixed
- Turn loop: `stepCtx` was cancelled by cleanup *before* the steering check,
  so every LLM error (timeout, HTTP failure, empty response) was misread as
  mid-turn steering and silently retried forever. Errors now end the turn
  and surface as `agent:turn_end` + an assistant error message.
- `llm`: `ResponseHeaderTimeout` 30s → 120s (slow reasoning gateways);
  jev client timeout 1.2s → 3s.

### Changed
- TUI (`rakit` chat): alt-screen app shell, markdown rendering (glamour),
  live spinner, interactive `/model` picker applying to the current session,
  auto-collapsing thinking blocks, engine logs silenced (RAKIT_DEBUG=1
  diverts to a file), layout that fits embedded terminal panels.

## v0.1.0 — initial extraction

Standalone engine module extracted from ForgeADE: agent turn loop, tools,
harness scheduler, llm providers, mcp, memory, plugins, skills, sandbox,
search/index, events bus, jev router, store — plus the `engine` facade and
the `rakit` CLI (run, REPL, TUI, sessions, import).
