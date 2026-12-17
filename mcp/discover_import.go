package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// ImportSource identifies an external coding agent config source.
type ImportSource string

const (
	SourceAll      ImportSource = "all"
	SourceClaude   ImportSource = "claude"
	SourceOpenCode ImportSource = "opencode"
	SourceCodex    ImportSource = "codex"
	SourceAGY      ImportSource = "agy"
)

// ImportReport summarizes an external MCP import run.
type ImportReport struct {
	Imported []string
	Skipped  []string
	Sources  []string
}

// ImportFromExternalAgents discovers MCP servers from Claude Code, OpenCode,
// and/or Codex config files, deduplicates against existing servers (both by
// name and by command/URL fingerprint), and saves only new servers.
func (m *Manager) ImportFromExternalAgents(source ImportSource, userHome, workspace string) (ImportReport, error) {
	var rep ImportReport
	if userHome == "" {
		userHome, _ = os.UserHomeDir()
	}

	var candidates []ServerConfig
	addFrom := func(label, path string, loader func(string) ([]ServerConfig, error)) {
		if path == "" {
			return
		}
		if _, err := os.Stat(path); err != nil {
			return
		}
		list, err := loader(path)
		if err != nil || len(list) == 0 {
			return
		}
		rep.Sources = append(rep.Sources, label+":"+path)
		candidates = append(candidates, list...)
	}

	wantClaude := source == "" || source == SourceAll || source == SourceClaude
	wantOpenCode := source == "" || source == SourceAll || source == SourceOpenCode
	wantCodex := source == "" || source == SourceAll || source == SourceCodex
	wantAGY := source == "" || source == SourceAll || source == SourceAGY

	if wantClaude {
		addFrom("claude", filepath.Join(userHome, ".claude.json"), loadClaudeMCPFile)
		addFrom("claude", filepath.Join(userHome, ".claude", "mcp_servers.json"), loadGenericMCPJSONFile)
		if workspace != "" {
			addFrom("claude", filepath.Join(workspace, ".mcp.json"), loadGenericMCPJSONFile)
		}
	}
	if wantOpenCode {
		addFrom("opencode", filepath.Join(userHome, ".config", "opencode", "opencode.json"), loadOpenCodeMCPFile)
		addFrom("opencode", filepath.Join(userHome, ".opencode", "mcp.json"), loadGenericMCPJSONFile)
		if workspace != "" {
			addFrom("opencode", filepath.Join(workspace, "opencode.json"), loadOpenCodeMCPFile)
		}
	}
	if wantCodex {
		addFrom("codex", filepath.Join(userHome, ".codex", "config.toml"), loadCodexTOMLFile)
		if workspace != "" {
			addFrom("codex", filepath.Join(workspace, ".codex", "config.toml"), loadCodexTOMLFile)
		}
	}
	if wantAGY {
		// Antigravity IDE / CLI stores MCP servers in ~/.gemini/config/mcp_config.json
		addFrom("agy", filepath.Join(userHome, ".gemini", "config", "mcp_config.json"), loadGenericMCPJSONFile)
		addFrom("agy", filepath.Join(userHome, ".gemini", "antigravity-cli", "mcp_config.json"), loadGenericMCPJSONFile)
		addFrom("agy", filepath.Join(userHome, ".gemini", "antigravity-cli", "settings.json"), loadGenericMCPJSONFile)
		addFrom("agy", filepath.Join(userHome, ".gemini", "antigravity", "mcp_config.json"), loadGenericMCPJSONFile)
		addFrom("agy", filepath.Join(userHome, ".gemini", "antigravity", "settings.json"), loadGenericMCPJSONFile)
		addFrom("agy", filepath.Join(userHome, ".gemini", "settings.json"), loadGenericMCPJSONFile)
		if workspace != "" {
			addFrom("agy", filepath.Join(workspace, ".gemini", "mcp_config.json"), loadGenericMCPJSONFile)
			addFrom("agy", filepath.Join(workspace, ".gemini", "settings.json"), loadGenericMCPJSONFile)
		}
	}

	existingNames := make(map[string]bool)
	existingFP := make(map[string]bool)
	m.mu.RLock()
	for _, s := range m.servers {
		existingNames[strings.ToLower(strings.TrimSpace(s.Name))] = true
		if fp := serverFingerprint(s); fp != "" {
			existingFP[fp] = true
		}
	}
	m.mu.RUnlock()

	for _, c := range candidates {
		c = normalizeServerConfig(c)
		if c.Name == "" {
			continue
		}
		nameKey := strings.ToLower(c.Name)
		fp := serverFingerprint(c)
		if existingNames[nameKey] || (fp != "" && existingFP[fp]) {
			rep.Skipped = append(rep.Skipped, c.Name)
			continue
		}
		if _, err := m.SaveServer(c); err != nil {
			return rep, err
		}
		existingNames[nameKey] = true
		if fp != "" {
			existingFP[fp] = true
		}
		rep.Imported = append(rep.Imported, c.Name)
	}
	return rep, nil
}

func serverFingerprint(s ServerConfig) string {
	if u := strings.TrimRight(strings.TrimSpace(s.URL), "/"); u != "" {
		return "http|" + strings.ToLower(u)
	}
	cmd := strings.TrimSpace(s.Command)
	if cmd == "" {
		return ""
	}
	if len(s.Args) == 0 {
		return "stdio|" + cmd
	}
	return "stdio|" + cmd + "|" + strings.Join(s.Args, " ")
}

func loadGenericMCPJSONFile(path string) ([]ServerConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseMCPInput(string(raw))
}

func loadClaudeMCPFile(path string) ([]ServerConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		MCPServers map[string]ServerConfig `json:"mcpServers"`
		Projects   map[string]struct {
			MCPServers map[string]ServerConfig `json:"mcpServers"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	var out []ServerConfig
	for name, s := range doc.MCPServers {
		if s.Name == "" {
			s.Name = name
		}
		out = append(out, normalizeServerConfig(s))
	}
	for _, proj := range doc.Projects {
		for name, s := range proj.MCPServers {
			if s.Name == "" {
				s.Name = name
			}
			out = append(out, normalizeServerConfig(s))
		}
	}
	return out, nil
}

func loadOpenCodeMCPFile(path string) ([]ServerConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		MCP        map[string]json.RawMessage `json:"mcp"`
		MCPServers map[string]ServerConfig    `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}

	parseEntry := func(name string, entry openCodeMCPEntry) ServerConfig {
		s := ServerConfig{
			Name:    name,
			Enabled: true,
		}
		if entry.Enabled != nil {
			s.Enabled = *entry.Enabled
		}
		if entry.URL != "" {
			s.Type = "http"
			s.URL = entry.URL
			s.Headers = entry.Headers
		} else if len(entry.Command) > 0 {
			s.Type = "stdio"
			s.Command = entry.Command[0]
			if len(entry.Command) > 1 {
				s.Args = entry.Command[1:]
			}
		}
		if len(entry.Environment) > 0 {
			s.Env = entry.Environment
		} else {
			s.Env = entry.Env
		}
		return normalizeServerConfig(s)
	}

	var out []ServerConfig
	for key, val := range doc.MCP {
		if key == "servers" {
			var nested map[string]openCodeMCPEntry
			if err := json.Unmarshal(val, &nested); err == nil && len(nested) > 0 {
				for name, entry := range nested {
					out = append(out, parseEntry(name, entry))
				}
				continue
			}
		}
		var entry openCodeMCPEntry
		if err := json.Unmarshal(val, &entry); err == nil && (entry.URL != "" || len(entry.Command) > 0) {
			out = append(out, parseEntry(key, entry))
		}
	}
	for name, s := range doc.MCPServers {
		if s.Name == "" {
			s.Name = name
		}
		out = append(out, normalizeServerConfig(s))
	}
	return out, nil
}

type openCodeMCPEntry struct {
	Type        string            `json:"type"`
	Command     []string          `json:"command"`
	URL         string            `json:"url"`
	Enabled     *bool             `json:"enabled"`
	Environment map[string]string `json:"environment"`
	Env         map[string]string `json:"env"`
	Headers     map[string]string `json:"headers"`
}

func loadCodexTOMLFile(path string) ([]ServerConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		MCPServers map[string]struct {
			Command string            `toml:"command"`
			Args    []string          `toml:"args"`
			Env     map[string]string `toml:"env"`
			URL     string            `toml:"url"`
			Headers map[string]string `toml:"http_headers"`
			Enabled *bool             `toml:"enabled"`
		} `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	var out []ServerConfig
	for name, entry := range doc.MCPServers {
		s := ServerConfig{
			Name:    name,
			Command: entry.Command,
			Args:    entry.Args,
			Env:     entry.Env,
			URL:     entry.URL,
			Headers: entry.Headers,
			Enabled: true,
		}
		if entry.Enabled != nil {
			s.Enabled = *entry.Enabled
		}
		if s.URL != "" {
			s.Type = "http"
		} else {
			s.Type = "stdio"
		}
		out = append(out, normalizeServerConfig(s))
	}
	return out, nil
}
