package agentconfig

// Native-config import: parse external agent configuration files
// (codex/claude/opencode/agy) into the canonical Config. This is the
// inverse of Render: one source of truth flows both directions.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// ParseTarget reads the native config files of one external agent target
// and returns the canonical Config extracted from it. notes carries
// human-readable warnings (missing files, unsupported fields).
func ParseTarget(target, home string) (*Config, []string, error) {
	switch target {
	case TargetCodex:
		return parseCodex(home)
	case TargetOpenCode:
		return parseOpenCode(home)
	case TargetClaude:
		return parseClaude(home)
	case TargetAGY:
		return parseAGY(home)
	default:
		return nil, nil, fmt.Errorf("unknown target %q (want: %s)", target, strings.Join(AllTargets(), ", "))
	}
}

// TargetAGY covers the Antigravity IDE/CLI agent.
const TargetAGY = "agy"

// codexConfig models the subset of ~/.codex/config.toml we understand.
type codexConfig struct {
	Model         string                       `toml:"model"`
	ModelProvider string                       `toml:"model_provider"`
	Providers     map[string]codexProviderSpec `toml:"model_providers"`
	MCPServers    map[string]codexMCPServer    `toml:"mcp_servers"`
}

type codexProviderSpec struct {
	Name    string `toml:"name"`
	BaseURL string `toml:"base_url"`
	WireAPI string `toml:"wire_api"` // "responses" | "chat"
	EnvKey  string `toml:"env_key"`
}

type codexMCPServer struct {
	Command string            `toml:"command"`
	Args    []string          `toml:"args"`
	Env     map[string]string `toml:"env"`
	URL     string            `toml:"url"`
}

func parseCodex(home string) (*Config, []string, error) {
	var notes []string
	path := filepath.Join(home, ".codex", "config.toml")
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, notes, fmt.Errorf("read %s: %w", path, err)
	}
	var cc codexConfig
	if err := toml.Unmarshal(raw, &cc); err != nil {
		return nil, notes, fmt.Errorf("parse %s: %w", path, err)
	}

	cfg := &Config{
		Version:    Version,
		Providers:  map[string]Provider{},
		Models:     map[string]Model{},
		MCPServers: map[string]MCPServer{},
	}
	for id, spec := range cc.Providers {
		proto := ProtocolChatCompletions
		if spec.WireAPI == "responses" {
			proto = ProtocolResponses
		}
		cfg.Providers[id] = Provider{
			Name:      firstNonEmpty(spec.Name, id),
			Type:      "openai-compatible",
			BaseURL:   spec.BaseURL,
			APIKeyEnv: spec.EnvKey,
			Protocol:  proto,
		}
	}
	if len(cc.Providers) == 0 {
		notes = append(notes, "codex: no [model_providers.*] found")
	}
	// codex stores only the active model; register it under its provider.
	if cc.Model != "" {
		prov := cc.ModelProvider
		if prov == "" {
			if len(cfg.Providers) == 1 {
				for id := range cfg.Providers {
					prov = id
				}
			} else {
				notes = append(notes, "codex: model_provider unset; model left unattached")
				prov = ""
			}
		}
		if prov != "" {
			if _, ok := cfg.Providers[prov]; !ok {
				notes = append(notes, fmt.Sprintf("codex: model_provider %q has no [model_providers] entry", prov))
			} else {
				key := prov + "/" + cc.Model
				cfg.Models[key] = Model{Provider: prov, ID: cc.Model, Name: cc.Model}
				cfg.Defaults.Model = key
			}
		}
	}
	for id, s := range cc.MCPServers {
		srv := MCPServer{Command: s.Command, Args: s.Args, Env: s.Env}
		if s.URL != "" {
			srv.Transport = TransportHTTP
			srv.URL = s.URL
		} else {
			srv.Transport = TransportStdio
		}
		cfg.MCPServers[id] = srv
	}
	return cfg, notes, nil
}

// opencodeConfig models ~/.config/opencode/opencode.json.
type opencodeConfig struct {
	DefaultModel string                       `json:"model"`
	Provider     map[string]opencodeProvider  `json:"provider"`
	MCP          map[string]opencodeMCPServer `json:"mcp"`
}

type opencodeProvider struct {
	Name    string               `json:"name"`
	Options opencodeProviderOpts `json:"options"`
	Models  map[string]struct {
		Name string `json:"name"`
	} `json:"models"`
}

type opencodeProviderOpts struct {
	APIKey  string `json:"apiKey"`
	BaseURL string `json:"baseURL"`
}

type opencodeMCPServer struct {
	Type    string            `json:"type"` // local | remote
	Command flexString        `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"environment"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
	Enabled bool              `json:"enabled"`
}

func parseOpenCode(home string) (*Config, []string, error) {
	var notes []string
	paths := []string{
		filepath.Join(home, ".config", "opencode", "opencode.json"),
		filepath.Join(home, ".opencode", "opencode.json"),
	}
	var raw []byte
	var used string
	for _, p := range paths {
		if b, err := os.ReadFile(p); err == nil {
			raw, used = b, p
			break
		}
	}
	if raw == nil {
		return nil, notes, fmt.Errorf("opencode config not found (tried %s)", strings.Join(paths, ", "))
	}
	var oc opencodeConfig
	if err := json.Unmarshal(raw, &oc); err != nil {
		return nil, notes, fmt.Errorf("parse %s: %w", used, err)
	}

	cfg := &Config{
		Version:    Version,
		Providers:  map[string]Provider{},
		Models:     map[string]Model{},
		MCPServers: map[string]MCPServer{},
	}
	for id, spec := range oc.Provider {
		provID := normalizeID(id)
		cfg.Providers[provID] = Provider{
			Name:    firstNonEmpty(spec.Name, id),
			Type:    "openai-compatible",
			BaseURL: spec.Options.BaseURL,
			APIKey:  spec.Options.APIKey,
		}
		modelIDs := make([]string, 0, len(spec.Models))
		for mid := range spec.Models {
			modelIDs = append(modelIDs, mid)
		}
		sort.Strings(modelIDs)
		for _, mid := range modelIDs {
			key := provID + "/" + mid
			cfg.Models[key] = Model{Provider: provID, ID: mid, Name: firstNonEmpty(spec.Models[mid].Name, mid)}
		}
	}
	if oc.DefaultModel != "" {
		// opencode default model is "provider/model-id"
		if m, ok := cfg.Models[oc.DefaultModel]; ok {
			cfg.Defaults.Model = oc.DefaultModel
			_ = m
		} else {
			notes = append(notes, fmt.Sprintf("opencode: default model %q not found among parsed models", oc.DefaultModel))
		}
	}
	for id, s := range oc.MCP {
		srv := MCPServer{Command: s.Command.Main(), Args: append(s.Command.Remainder(), s.Args...), Env: s.Env, URL: s.URL, Headers: s.Headers}
		switch {
		case s.URL != "" || s.Type == "remote":
			srv.Transport = TransportHTTP
		default:
			srv.Transport = TransportStdio
		}
		en := s.Enabled
		srv.Enabled = &en
		cfg.MCPServers[normalizeID(id)] = srv
	}
	return cfg, notes, nil
}

func parseClaude(home string) (*Config, []string, error) {
	var notes []string
	cfg := &Config{
		Version:    Version,
		Providers:  map[string]Provider{},
		Models:     map[string]Model{},
		MCPServers: map[string]MCPServer{},
	}
	// Claude Code has no first-class provider config; only MCP servers in
	// ~/.claude.json (mcpServers) are importable.
	path := filepath.Join(home, ".claude.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		notes = append(notes, fmt.Sprintf("claude: %v (providers/models not configurable in claude code)", err))
		return cfg, notes, nil
	}
	var top struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
			Type    string            `json:"type"`
			URL     string            `json:"url"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &top); err != nil {
		return cfg, notes, fmt.Errorf("parse %s: %w", path, err)
	}
	for id, s := range top.MCPServers {
		srv := MCPServer{Command: s.Command, Args: s.Args, Env: s.Env, URL: s.URL}
		if s.URL != "" || s.Type == "http" || s.Type == "sse" {
			srv.Transport = TransportHTTP
		} else {
			srv.Transport = TransportStdio
		}
		cfg.MCPServers[normalizeID(id)] = srv
	}
	return cfg, notes, nil
}

func parseAGY(home string) (*Config, []string, error) {
	var notes []string
	cfg := &Config{
		Version:    Version,
		Providers:  map[string]Provider{},
		Models:     map[string]Model{},
		MCPServers: map[string]MCPServer{},
	}
	paths := []string{
		filepath.Join(home, ".gemini", "config", "mcp_config.json"),
		filepath.Join(home, ".gemini", "antigravity-cli", "mcp_config.json"),
	}
	found := false
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		found = true
		var wrapper struct {
			MCPServers map[string]struct {
				Command   string            `json:"command"`
				Args      []string          `json:"args"`
				Env       map[string]string `json:"env"`
				ServerURL string            `json:"serverUrl"`
				URL       string            `json:"url"`
				Disabled  bool              `json:"disabled"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal(raw, &wrapper); err != nil {
			notes = append(notes, fmt.Sprintf("agy: skip %s: %v", p, err))
			continue
		}
		for id, s := range wrapper.MCPServers {
			srv := MCPServer{Command: s.Command, Args: s.Args, Env: s.Env, URL: firstNonEmpty(s.URL, s.ServerURL)}
			if srv.URL != "" {
				srv.Transport = TransportHTTP
			} else {
				srv.Transport = TransportStdio
			}
			en := !s.Disabled
			srv.Enabled = &en
			cfg.MCPServers[normalizeID(id)] = srv
		}
	}
	if !found {
		return cfg, notes, fmt.Errorf("agy mcp config not found (tried %s)", strings.Join(paths, ", "))
	}
	notes = append(notes, "agy: providers/models are managed by the Antigravity IDE and are not importable")
	return cfg, notes, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// flexString accepts either a string or an array of strings (opencode
// encodes mcp server commands as arrays like ["npx", "-y", "pkg"]).
type flexString struct {
	str  string
	list []string
}

func (f *flexString) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		f.str = s
		return nil
	}
	var arr []string
	if err := json.Unmarshal(b, &arr); err == nil {
		f.list = arr
		if len(arr) > 0 {
			f.str = arr[0]
		}
		return nil
	}
	return fmt.Errorf("command: expected string or array of strings")
}

// Main returns the executable name; Remainder returns the rest as args.
func (f flexString) Main() string { return f.str }
func (f flexString) Remainder() []string {
	if len(f.list) > 1 {
		return f.list[1:]
	}
	return nil
}
