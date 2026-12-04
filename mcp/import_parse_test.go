package mcp

import (
	"testing"
)

func TestParseMCPInput_ClaudeStdio(t *testing.T) {
	in := `# Lokal (stdio)
claude mcp add nama-server -e API_KEY=isi_key_anda -- npx -y nama-package-mcp`
	got, err := ParseMCPInput(in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 server, got %d", len(got))
	}
	s := got[0]
	if s.Name != "nama-server" || s.Type != "stdio" || s.Command != "npx" {
		t.Fatalf("unexpected server: %+v", s)
	}
	if len(s.Args) != 2 || s.Args[0] != "-y" || s.Args[1] != "nama-package-mcp" {
		t.Fatalf("unexpected args: %v", s.Args)
	}
	if s.Env["API_KEY"] != "isi_key_anda" {
		t.Fatalf("expected API_KEY=isi_key_anda, got %v", s.Env)
	}
}

func TestParseMCPInput_ClaudeHTTP(t *testing.T) {
	in := `claude mcp add --transport http nama-server https://mcp.example.com/mcp --header "Authorization: Bearer isi_key_anda"`
	got, err := ParseMCPInput(in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	s := got[0]
	if s.Name != "nama-server" || s.Type != "http" || s.URL != "https://mcp.example.com/mcp" {
		t.Fatalf("unexpected server: %+v", s)
	}
	if s.Headers["Authorization"] != "Bearer isi_key_anda" {
		t.Fatalf("unexpected headers: %v", s.Headers)
	}
}

func TestParseMCPInput_OpenCodeStdio(t *testing.T) {
	in := `opencode mcp add nama-server -- npx -y nama-package-mcp`
	got, err := ParseMCPInput(in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	s := got[0]
	if s.Name != "nama-server" || s.Command != "npx" || len(s.Args) != 2 {
		t.Fatalf("unexpected server: %+v", s)
	}
}

func TestParseMCPInput_CodexStdioAndHTTP(t *testing.T) {
	stdioIn := `codex mcp add nama-server --env API_KEY=isi_key_anda -- npx -y nama-package-mcp`
	got, err := ParseMCPInput(stdioIn)
	if err != nil {
		t.Fatalf("codex stdio error: %v", err)
	}
	if got[0].Env["API_KEY"] != "isi_key_anda" || got[0].Command != "npx" {
		t.Fatalf("unexpected codex stdio: %+v", got[0])
	}

	httpIn := `codex mcp add nama-server --url https://mcp.example.com/mcp --bearer-token-env-var MY_API_KEY`
	got2, err := ParseMCPInput(httpIn)
	if err != nil {
		t.Fatalf("codex http error: %v", err)
	}
	s := got2[0]
	if s.Type != "http" || s.URL != "https://mcp.example.com/mcp" {
		t.Fatalf("unexpected codex http: %+v", s)
	}
	if s.Headers["Authorization"] != "Bearer ${MY_API_KEY}" {
		t.Fatalf("expected Bearer ${MY_API_KEY}, got %v", s.Headers)
	}
}

func TestParseMCPInput_JSONFormats(t *testing.T) {
	desktop := `{
  "mcpServers": {
    "github": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-github"],
      "env": {"GITHUB_TOKEN": "ghp_123"}
    }
  }
}`
	got, err := ParseMCPInput(desktop)
	if err != nil || len(got) != 1 || got[0].Name != "github" || got[0].Env["GITHUB_TOKEN"] != "ghp_123" {
		t.Fatalf("desktop JSON failed: got=%+v err=%v", got, err)
	}

	single := `{"name": "remote", "type": "http", "url": "https://mcp.example.com/mcp", "headers": {"Authorization": "Bearer abc"}}`
	got2, err := ParseMCPInput(single)
	if err != nil || len(got2) != 1 || got2[0].URL != "https://mcp.example.com/mcp" {
		t.Fatalf("single JSON failed: got=%+v err=%v", got2, err)
	}
}
