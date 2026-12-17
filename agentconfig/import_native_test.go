package agentconfig

import (
	"os"
	"testing"
)

func TestParseCodexRealConfig(t *testing.T) {
	home, _ := os.UserHomeDir()
	cfg, notes, err := ParseTarget(TargetCodex, home)
	if err != nil {
		t.Skipf("no codex config on this machine: %v", err)
	}
	if cfg.Defaults.Model == "" {
		t.Fatalf("codex: Defaults.Model empty, notes=%v", notes)
	}
	p, ok := cfg.Providers[cfg.Defaults.Model[:0]]
	_ = p
	_ = ok
	found := false
	for _, m := range cfg.Models {
		if m.Provider+"/"+m.ID == cfg.Defaults.Model {
			found = true
		}
	}
	if !found {
		t.Fatalf("codex: default model %q not registered; models=%v notes=%v", cfg.Defaults.Model, cfg.Models, notes)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("codex: invalid config: %v", err)
	}
}

func TestParseOpenCodeRealConfig(t *testing.T) {
	home, _ := os.UserHomeDir()
	cfg, _, err := ParseTarget(TargetOpenCode, home)
	if err != nil {
		t.Skipf("no opencode config on this machine: %v", err)
	}
	if len(cfg.Providers) == 0 {
		t.Fatalf("opencode: no providers parsed")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("opencode: invalid config: %v", err)
	}
	for id, p := range cfg.Providers {
		if p.BaseURL == "" {
			t.Errorf("opencode: provider %q missing baseURL", id)
		}
	}
}

func TestParseAGYRealConfig(t *testing.T) {
	home, _ := os.UserHomeDir()
	cfg, _, err := ParseTarget(TargetAGY, home)
	if err != nil {
		t.Skipf("no agy config on this machine: %v", err)
	}
	if len(cfg.MCPServers) == 0 {
		t.Fatalf("agy: no MCP servers parsed")
	}
	for id, s := range cfg.MCPServers {
		if s.Transport == "" {
			t.Errorf("agy: server %q missing transport", id)
		}
	}
}

func TestParseCodexSynthetic(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(dir+"/.codex", 0o755)
	os.WriteFile(dir+"/.codex/config.toml", []byte(`
model = "gpt-6-luna"
model_provider = "kenari"

[model_providers.kenari]
name = "kenari"
base_url = "https://kenari.id/v1"
wire_api = "responses"
env_key = "KENARI_KEY"

[mcp_servers.atlassian]
command = "uvx"
args = ["mcp-server"]
`), 0o600)
	cfg, notes, err := ParseTarget(TargetCodex, dir)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if len(notes) != 0 {
		t.Fatalf("unexpected notes: %v", notes)
	}
	if cfg.Defaults.Model != "kenari/gpt-6-luna" {
		t.Fatalf("defaults = %q", cfg.Defaults.Model)
	}
	p := cfg.Providers["kenari"]
	if p.BaseURL != "https://kenari.id/v1" || p.Protocol != ProtocolResponses || p.APIKeyEnv != "KENARI_KEY" {
		t.Fatalf("provider = %+v", p)
	}
	s := cfg.MCPServers["atlassian"]
	if s.Transport != TransportStdio || len(s.Args) != 1 {
		t.Fatalf("mcp = %+v", s)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
}
