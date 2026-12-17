package agentconfig

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadWorkspaceRealConfig(t *testing.T) {
	cwd, _ := os.Getwd()
	// walk up from package dir to repo root where rakitkode.json lives
	cfg, _, err := LoadWorkspace(filepath.Join(cwd, ".."))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg == nil {
		t.Skip("no rakitkode.json up the tree")
	}
	if len(cfg.Providers) == 0 {
		t.Fatalf("no providers parsed")
	}
	if cfg.Defaults.Model != "" {
		if _, ok := cfg.Models[cfg.Defaults.Model]; !ok {
			t.Fatalf("defaults.model %q not among models", cfg.Defaults.Model)
		}
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
}

func TestLoadFileCanonical(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	os.WriteFile(path, []byte(`{
		"version": 1,
		"defaults": {"model": "acme/fast"},
		"providers": {"acme": {"name": "Acme", "type": "openai-compatible", "baseUrl": "https://acme/v1", "apiKeyEnv": "ACME_KEY"}},
		"models": {"acme/fast": {"provider": "acme", "id": "fast"}},
		"mcpServers": {"tools": {"transport": "stdio", "command": "uvx", "args": ["m"]}, "web": {"transport": "http", "url": "https://mcp.dev", "enabled": false}}
	}`), 0o600)
	cfg, notes, err := LoadFile(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	for _, n := range notes {
		if n != FileName+": defaults.model \"acme/fast\" registered as implicit model" {
			// only acceptable note
			t.Fatalf("unexpected note: %v", notes)
		}
	}
	prof := cfg.ProviderProfiles()[0]
	if prof.ID != "acme" || prof.BaseURL != "https://acme/v1" || prof.Enabled {
		t.Fatalf("profile = %+v (Enabled should be false: no ACME_KEY set)", prof)
	}
	if len(cfg.MCPServers) != 2 {
		t.Fatalf("mcp = %v", cfg.MCPServers)
	}
	if cfg.MCPServers["web"].IsEnabled() {
		t.Fatalf("web should be disabled")
	}
}

func TestLoadFileLegacyNestedModels(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	os.WriteFile(path, []byte(`{
		"providers": {
			"old": {
				"id": "old", "name": "Old", "type": "openai-compat",
				"base_url": "https://old/v1", "api_key": "sk-x",
				"models": [{"id": "m1", "name": "M1"}]
			}
		}
	}`), 0o600)
	cfg, _, err := LoadFile(path)
	if err != nil {
		t.Fatalf("load legacy: %v", err)
	}
	m, ok := cfg.Models["old/m1"]
	if !ok || m.Provider != "old" || m.ID != "m1" {
		t.Fatalf("legacy model not flattened: %v", cfg.Models)
	}
}
