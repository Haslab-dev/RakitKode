package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Haslab-dev/RakitKode/llm"
	"github.com/Haslab-dev/RakitKode/search"
)

type ToolHandler func(ctx context.Context, args map[string]interface{}) (interface{}, error)

type ToolSpec struct {
	Name        string
	Description string
	Parameters  map[string]interface{}
	// Order is the deterministic position of this tool in the provider tool
	// array. Registration assigns it; zero means "assign on register".
	// A stable order is required for prompt-cache prefix stability.
	Order int
	// Cost is one of "cheap" (1pt), "medium" (3pt), "high" (10pt). Used for
	// the per-turn tool budget the agent sees in its system prompt.
	Cost string
	// Classification used by the scheduler, the permission pipeline and the
	// agent loop. Populated by applyMetadata when not set explicitly.
	ReadOnly                bool
	Destructive             bool
	ConcurrencySafe         *bool
	NeedsApproval           bool
	RequiresUserInteraction bool
	SideEffectScope         string
	Timeout                 time.Duration
	MaxOutputBytes          int
	Category                string

	Handler    ToolHandler
	IsMCP      bool
	ServerName string
}

type Registry struct {
	mu         sync.RWMutex
	tools      map[string]ToolSpec
	nextOrder  int
	mcpCaller  MCPCaller
	fileChange func(path string)
	bg         bgState
}

func NewRegistry(searchMgr *search.SearchManager) *Registry {
	r := &Registry{
		tools: make(map[string]ToolSpec),
		bg: bgState{
			tasks: make(map[string]*BackgroundTask),
		},
	}

	// Core canonical tool surface (read/write/edit/bash/search/find/glob/todo/ask)
	// is the primary tool set.
	r.registerCoreTools(searchAdapter{sm: searchMgr})

	// Legacy alias names → core tools, so old prompts and habits keep working.
	r.registerLegacyAliases()

	return r
}

// searchAdapter adapts the search manager to the tools package's minimal API.
type searchAdapter struct {
	sm *search.SearchManager
}

func (a searchAdapter) SearchContentWithOptions(opts searchOptions) ([]searchResult, error) {
	if a.sm == nil {
		return nil, nil
	}
	res, err := a.sm.SearchContentWithOptions(search.SearchOptions{
		Query:          opts.Query,
		Path:           opts.Path,
		Limit:          opts.Limit,
		MatchCase:      opts.MatchCase,
		MatchWholeWord: opts.MatchWholeWord,
		UseRegex:       opts.UseRegex,
	})
	if err != nil {
		return nil, err
	}
	out := make([]searchResult, 0, len(res))
	for _, r := range res {
		out = append(out, searchResult{Path: r.Path, Filename: r.Filename, Score: r.Score, Line: r.Line, Content: r.Content})
	}
	return out, nil
}

func (a searchAdapter) SearchFilenameWithOptions(opts searchOptions) []searchResult {
	if a.sm == nil {
		return nil
	}
	res := a.sm.SearchFilenameWithOptions(search.SearchOptions{
		Query: opts.Query,
		Limit: opts.Limit,
	})
	out := make([]searchResult, 0, len(res))
	for _, r := range res {
		out = append(out, searchResult{Path: r.Path, Filename: r.Filename, Score: r.Score})
	}
	return out
}

// registerLegacyAliases maps the old tool names onto the core primary tools.
func (r *Registry) registerLegacyAliases() {
	alias := map[string]string{
		"read_file":            "read",
		"view_file":            "read",
		"cat":                  "read",
		"write_file":           "write",
		"create_file":          "write",
		"edit_file":            "edit",
		"replace_file_content": "edit",
		"run_shell":            "bash",
		"exec":                 "bash",
		"run_command":          "bash",
		"search_workspace":     "search",
		"rg":                   "search",
		"grep":                 "search",
		"ripgrep":              "search",
		"list_dir":             "read",
		"ls":                   "read",
		"git_status":           "git_status",
		"skill":                "load_skill",
		"call_skill":           "load_skill",
		"run_skill":            "load_skill",
		"invoke_skill":         "load_skill",
	}
	for old, new := range alias {
		if spec, ok := r.tools[new]; ok {
			r.tools[old] = spec
		}
	}
}

func findExecutable(name string, candidatePaths []string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, cp := range candidatePaths {
		if _, err := os.Stat(cp); err == nil {
			return cp
		}
	}
	return ""
}

func (r *Registry) Register(spec ToolSpec) {
	r.mu.Lock()
	defer r.mu.Unlock()
	applyMetadata(&spec)
	if spec.Order == 0 {
		r.nextOrder++
		spec.Order = r.nextOrder
	}
	r.tools[spec.Name] = spec
}

func (r *Registry) Unregister(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.tools, name)
}

// RegisterMCPTools registers tools discovered from MCP servers. Each tool's
// name is the full "server/tool" form so routing back to the right server is
// unambiguous. The handler delegates to the MCP manager's CallTool.
func (r *Registry) RegisterMCPTools(tools []llm.MCPTool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range tools {
		name := t.ServerName + "/" + t.Name
		handler := func(ctx context.Context, args map[string]interface{}) (interface{}, error) {
			return nil, fmt.Errorf("mcp tool %s not wired", name)
		}
		r.nextOrder++
		r.tools[name] = ToolSpec{
			Name:        name,
			Description: t.Description,
			Parameters:  t.InputSchema,
			Order:       r.nextOrder,
			Handler:     handler,
		}
	}
}

// MCPCaller abstracts the MCP manager so the registry can dispatch MCP tool
// calls without importing the mcp package (avoiding an import cycle).
type MCPCaller interface {
	CallTool(ctx context.Context, fullName string, args map[string]any) (string, error)
}

// SetMCPCaller installs the MCP caller used by registered MCP tools.
func (r *Registry) SetMCPCaller(caller MCPCaller) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mcpCaller = caller
}

// RegisterMCPToolWithCaller registers a single MCP tool and wires its handler
// RegisterMCPToolWithCaller registers a single MCP tool and wires its handler
// to the given caller.
func (r *Registry) RegisterMCPToolWithCaller(t llm.MCPTool, caller MCPCaller) {
	r.mu.Lock()
	defer r.mu.Unlock()
	serverName := t.ServerName
	baseName := t.Name
	if strings.HasPrefix(baseName, serverName+"/") {
		baseName = strings.TrimPrefix(baseName, serverName+"/")
	}
	fullName := serverName + "/" + baseName
	mcpName := "mcp__" + strings.ReplaceAll(serverName, "-", "_") + "__" + strings.ReplaceAll(baseName, "-", "_")

	handler := func(ctx context.Context, args map[string]interface{}) (interface{}, error) {
		return caller.CallTool(ctx, fullName, args)
	}

	r.nextOrder++
	order := r.nextOrder
	mcpMeta := func(name string) ToolSpec {
		spec := ToolSpec{
			Name:        name,
			Description: t.Description,
			Parameters:  t.InputSchema,
			Order:       order,
			Handler:     handler,
			IsMCP:       true,
			ServerName:  serverName,
			ReadOnly:    t.ReadOnly,
			Destructive: t.Destructive,
			// Unknown annotations stay approval-gated; read-only MCP tools
			// are safe to run and parallelize.
			NeedsApproval: !t.ReadOnly,
			SideEffectScope: func() string {
				if t.ReadOnly {
					return "none"
				}
				return "workspace"
			}(),
			Timeout:  MCPToolTimeout,
			Category: "mcp",
		}
		return spec
	}
	r.tools[fullName] = mcpMeta(fullName)
	r.tools[mcpName] = mcpMeta(mcpName)
	if _, exists := r.tools[baseName]; !exists {
		r.tools[baseName] = mcpMeta(baseName)
	}
}

// UnregisterMCPTools removes previously registered MCP tools (used when MCP
// servers are reconnected or removed).
func (r *Registry) UnregisterMCPTools(serverName string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	prefix := serverName + "/"
	mcpPrefix := "mcp__" + strings.ReplaceAll(serverName, "-", "_") + "__"
	for name := range r.tools {
		if strings.HasPrefix(name, prefix) || strings.HasPrefix(name, mcpPrefix) {
			delete(r.tools, name)
		}
	}
}

func (r *Registry) Definitions() []llm.ToolDefinition {
	return r.definitions(true, nil)
}

// DefinitionsWithDeferredMCP returns all core (non-MCP) tool definitions plus
// MCP tool definitions only for servers present in activeMCPServers. Within
// active MCP servers, only the canonical mcp__<server>__<tool> definition is
// emitted (avoiding duplicate unprefixed aliases in the LLM payload).
func (r *Registry) DefinitionsWithDeferredMCP(activeMCPServers map[string]bool) []llm.ToolDefinition {
	return r.definitions(false, activeMCPServers)
}

// MCPServerSummary returns a sorted map of connected MCP server names to their
// unique tool names (deduplicated across aliases).
func (r *Registry) MCPServerSummary() map[string][]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	byServer := make(map[string]map[string]bool)
	for _, spec := range r.tools {
		if !spec.IsMCP || spec.ServerName == "" || !strings.HasPrefix(spec.Name, "mcp__") {
			continue
		}
		if byServer[spec.ServerName] == nil {
			byServer[spec.ServerName] = make(map[string]bool)
		}
		byServer[spec.ServerName][spec.Name] = true
	}
	out := make(map[string][]string, len(byServer))
	for srv, set := range byServer {
		names := make([]string, 0, len(set))
		for n := range set {
			names = append(names, n)
		}
		sort.Strings(names)
		out[srv] = names
	}
	return out
}

func (r *Registry) definitions(includeAllMCP bool, activeMCPServers map[string]bool) []llm.ToolDefinition {
	r.mu.RLock()
	defer r.mu.RUnlock()
	type orderedSpec struct {
		spec ToolSpec
	}
	ordered := make([]orderedSpec, 0, len(r.tools))
	seen := make(map[string]bool)
	for _, spec := range r.tools {
		// OpenAI/DeepSeek function tool name schemas reject '/' characters.
		if strings.Contains(spec.Name, "/") {
			continue
		}
		if spec.IsMCP && !includeAllMCP {
			if !activeMCPServers[spec.ServerName] || !strings.HasPrefix(spec.Name, "mcp__") {
				continue
			}
		}
		if seen[spec.Name] {
			continue
		}
		seen[spec.Name] = true
		ordered = append(ordered, orderedSpec{spec: spec})
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		a, b := ordered[i].spec, ordered[j].spec
		if a.Order != b.Order {
			return a.Order < b.Order
		}
		return a.Name < b.Name
	})
	defs := make([]llm.ToolDefinition, 0, len(ordered))
	for _, item := range ordered {
		spec := item.spec
		defs = append(defs, llm.ToolDefinition{
			Type: "function",
			Function: llm.FunctionSpec{
				Name:        spec.Name,
				Description: spec.Description,
				Parameters:  spec.Parameters,
			},
		})
	}
	return defs
}

// SetFileChangeHandler installs a callback invoked after a successful
// file-mutating tool (write/edit/multiedit) with the absolute path. Hosts use
// it to update search/symbol indexes incrementally.
func (r *Registry) SetFileChangeHandler(fn func(path string)) {
	r.mu.Lock()
	r.fileChange = fn
	r.mu.Unlock()
}

func (r *Registry) notifyFileChange(ctx context.Context, spec ToolSpec, args map[string]any) {
	if spec.ReadOnly || spec.Category != "file" {
		return
	}
	r.mu.RLock()
	fn := r.fileChange
	r.mu.RUnlock()
	if fn == nil {
		return
	}
	for _, key := range []string{"path", "file_path", "target_file", "file"} {
		p, ok := args[key].(string)
		if !ok || p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(defaultCwd(ctx), p)
		}
		fn(filepath.Clean(p))
		return
	}
}

func (r *Registry) Lookup(name string) (ToolSpec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	spec, ok := r.tools[name]
	return spec, ok
}

// Search searches registered tools by query keyword matching name, description, category, or server name.
func (r *Registry) Search(query string) []ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(query))
	var matches []ToolSpec
	seen := make(map[string]bool)
	for _, spec := range r.tools {
		if seen[spec.Name] {
			continue
		}
		if q == "" || strings.Contains(strings.ToLower(spec.Name), q) ||
			strings.Contains(strings.ToLower(spec.Description), q) ||
			strings.Contains(strings.ToLower(spec.Category), q) ||
			strings.Contains(strings.ToLower(spec.ServerName), q) {
			seen[spec.Name] = true
			matches = append(matches, spec)
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		return matches[i].Name < matches[j].Name
	})
	return matches
}

func (r *Registry) Execute(ctx context.Context, name string, rawArgs string) (interface{}, error) {
	alias := name
	switch strings.ToLower(name) {
	case "view_file", "cat":
		alias = "read_file"
	case "create_file":
		alias = "write_file"
	case "rg", "grep", "ripgrep", "search":
		alias = "search_workspace"
	case "ls":
		alias = "list_dir"
	case "bash", "exec", "run_command":
		alias = "run_shell"
	case "skill", "call_skill", "run_skill", "invoke_skill":
		alias = "load_skill"
	case "fetch", "http_get", "read_url":
		alias = "web_fetch"
	case "google", "ddg", "search_web":
		alias = "web_search"
	}

	r.mu.RLock()
	spec, ok := r.tools[alias]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown tool %s", name)
	}

	var args map[string]interface{}
	trimmed := strings.TrimSpace(rawArgs)
	if trimmed != "" {
		if err := json.Unmarshal([]byte(trimmed), &args); err != nil {
			repaired := repairArgsJSON(trimmed)
			if rErr := json.Unmarshal([]byte(repaired), &args); rErr != nil {
				return nil, fmt.Errorf("invalid json arguments for %s: %w", name, err)
			}
		}
	} else {
		args = make(map[string]interface{})
	}
	if args == nil {
		args = make(map[string]interface{})
	}
	args = SanitizeToolInput(args, spec.Parameters)

	if spec.Parameters != nil {
		if valErr := ValidateJSONSchema(args, spec.Parameters); valErr != nil {
			return nil, fmt.Errorf("schema validation error for %s: %w", name, valErr)
		}
	}

	res, err := spec.Handler(ctx, args)
	if err == nil {
		r.notifyFileChange(ctx, spec, args)
	}
	return res, err
}

var reTrailingComma = regexp.MustCompile(`,(\s*[}\]])`)

func repairArgsJSON(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "{}"
	}
	if strings.HasPrefix(s, "```") {
		if idx := strings.Index(s, "\n"); idx >= 0 {
			s = s[idx+1:]
		} else {
			s = strings.TrimPrefix(s, "```")
		}
		if idx := strings.LastIndex(s, "```"); idx >= 0 {
			s = s[:idx]
		}
		s = strings.TrimSpace(s)
	}
	return reTrailingComma.ReplaceAllString(s, "$1")
}
