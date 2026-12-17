package agentconfig

// Project config file loading: rakitkode.json lives at the workspace root
// and uses the canonical schema (providers / models / mcpServers / skills /
// defaults). One source of truth, same shape we export for other agents.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// FileName is the canonical project config file name.
const FileName = "rakitkode.json"

// Skill is one skill entry in the canonical project config.
type Skill struct {
	Name        string   `json:"name"`
	Source      string   `json:"source,omitempty"` // URL, path, or builtin id
	Description string   `json:"description,omitempty"`
	AlwaysLoad  bool     `json:"alwaysLoad,omitempty"`
	Tools       []string `json:"tools,omitempty"`
}

// LoadFile reads and validates a canonical config file at path.
func LoadFile(path string) (*Config, []string, error) {
	var notes []string
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, notes, fmt.Errorf("read %s: %w", path, err)
	}
	cfg := &Config{}
	if err := json.Unmarshal(raw, cfg); err != nil {
		return nil, notes, fmt.Errorf("parse %s: %w", path, err)
	}
	// Legacy tolerance: the old rakitkode.json nested models inside providers.
	// Flatten them into the canonical models map instead of failing.
	legacyRaw := struct {
		Providers map[string]struct {
			Models []Model `json:"models"`
		} `json:"providers"`
	}{}
	_ = json.Unmarshal(raw, &legacyRaw)
	for pid, p := range legacyRaw.Providers {
		for _, m := range p.Models {
			key := pid + "/" + m.ID
			if _, exists := cfg.Models[key]; !exists && m.ID != "" {
				if cfg.Models == nil {
					cfg.Models = map[string]Model{}
				}
				mm := m
				mm.Provider = pid
				cfg.Models[key] = mm
			}
		}
	}
	// Bare models with no provider id can't be keyed; give them their id.
	for key, m := range cfg.Models {
		if m.Provider != "" && m.ID == "" {
			m.ID = m.Provider
		}
		if key != "" && m.ID == "" {
			// key form "provider/id"
			if p, id, ok := splitModelKey(key); ok {
				m.Provider, m.ID = p, id
			}
			cfg.Models[key] = m
		}
	}
	// defaults.model "provider/id" is also a valid implicit model entry.
	if cfg.Defaults.Model != "" && cfg.Models != nil {
		if _, ok := cfg.Models[cfg.Defaults.Model]; !ok {
			if p, id, ok := splitModelKey(cfg.Defaults.Model); ok {
				cfg.Models[cfg.Defaults.Model] = Model{Provider: p, ID: id}
				notes = append(notes, fmt.Sprintf("%s: defaults.model %q registered as implicit model", FileName, cfg.Defaults.Model))
			}
		}
	}
	if cfg.Version == 0 {
		cfg.Version = Version
	}
	if cfg.Providers == nil && cfg.Models == nil && cfg.MCPServers == nil {
		notes = append(notes, fmt.Sprintf("%s: no providers/models/mcpServers found", FileName))
	}
	if err := cfg.Validate(); err != nil {
		return cfg, notes, fmt.Errorf("%s invalid: %w", path, err)
	}
	return cfg, notes, nil
}

// LoadWorkspace finds and loads rakitkode.json starting at dir and walking up
// to the filesystem root (like .git discovery). Returns (nil, nil, nil) when
// no config file exists anywhere up the tree.
func LoadWorkspace(dir string) (*Config, []string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, nil, err
	}
	for {
		path := filepath.Join(dir, FileName)
		if st, err := os.Stat(path); err == nil && !st.IsDir() {
			return LoadFile(path)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, nil, nil // not found — fine, project config is optional
		}
		dir = parent
	}
}

func splitModelKey(key string) (provider, id string, ok bool) {
	provider, id, found := cutFirst(key, "/")
	return provider, id, found && id != "" && provider != ""
}

func cutFirst(s, sep string) (before, after string, found bool) {
	for i := 0; i+len(sep) <= len(s); i++ {
		if s[i:i+len(sep)] == sep {
			return s[:i], s[i+len(sep):], true
		}
	}
	return s, "", false
}
