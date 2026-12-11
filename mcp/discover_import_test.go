package mcp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestImportFromExternalAgentsDeduplicates(t *testing.T) {
	dataDir := t.TempDir()
	userHome := t.TempDir()
	workspace := t.TempDir()

	// Pre-existing server in RakitKode with same command as Codex's "context7-codex"
	mgr := NewManager(dataDir)
	if _, err := mgr.SaveServer(ServerConfig{
		Name:    "context7",
		Type:    "stdio",
		Command: "npx",
		Args:    []string{"-y", "@upstash/context7-mcp"},
		Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Claude Code config (~/.claude.json)
	if err := os.WriteFile(filepath.Join(userHome, ".claude.json"), []byte(`{
		"mcpServers": {
			"context7": {"command": "npx", "args": ["-y", "@upstash/context7-mcp"]},
			"github": {"command": "npx", "args": ["-y", "@modelcontextprotocol/server-github"]}
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// OpenCode config (~/.config/opencode/opencode.json)
	ocDir := filepath.Join(userHome, ".config", "opencode")
	if err := os.MkdirAll(ocDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ocDir, "opencode.json"), []byte(`{
		"mcp": {
			"servers": {
				"atlassian": {"type": "remote", "url": "https://mcp.atlassian.com/v2/mcp"},
				"figma-remote": {"type": "remote", "url": "https://mcp.figma.com/mcp"}
			},
			"github-oc": {"type": "local", "command": ["npx", "-y", "@modelcontextprotocol/server-github"]},
			"remote-docs": {"type": "remote", "url": "https://docs.example.com/mcp"}
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Codex config (~/.codex/config.toml)
	codexDir := filepath.Join(userHome, ".codex")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir, "config.toml"), []byte(`
[mcp_servers.context7-codex]
command = "npx"
args = ["-y", "@upstash/context7-mcp"]

[mcp_servers.linear]
url = "https://mcp.linear.app/sse"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	rep, err := mgr.ImportFromExternalAgents(SourceAll, userHome, workspace)
	if err != nil {
		t.Fatalf("ImportFromExternalAgents failed: %v", err)
	}

	// Expected imported: github, atlassian, figma-remote, remote-docs, linear (5 new; 3 duplicates skipped)
	if len(rep.Imported) != 5 {
		t.Fatalf("expected 5 imported servers, got %v (skipped=%v)", rep.Imported, rep.Skipped)
	}
	if len(rep.Skipped) != 3 {
		t.Fatalf("expected 3 skipped duplicates, got %v", rep.Skipped)
	}

	// Running import a second time must import 0 new servers
	rep2, err := mgr.ImportFromExternalAgents(SourceAll, userHome, workspace)
	if err != nil {
		t.Fatalf("second ImportFromExternalAgents failed: %v", err)
	}
	if len(rep2.Imported) != 0 {
		t.Fatalf("expected 0 new imports on second run, got %v", rep2.Imported)
	}
}
