package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ParseMCPInput parses either a JSON MCP definition (Claude Desktop/Cursor
// mcpServers object, single ServerConfig object, or array of ServerConfig)
// or a CLI `mcp add` command from Claude Code, OpenCode, or Codex.
func ParseMCPInput(raw string) ([]ServerConfig, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("empty MCP input")
	}

	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return parseMCPJSON(trimmed)
	}
	return parseMCPCLI(trimmed)
}

func parseMCPJSON(raw string) ([]ServerConfig, error) {
	// 1. Array of ServerConfig
	if strings.HasPrefix(raw, "[") {
		var list []ServerConfig
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			return nil, fmt.Errorf("invalid MCP JSON array: %w", err)
		}
		var out []ServerConfig
		for _, s := range list {
			if strings.TrimSpace(s.Name) == "" {
				return nil, fmt.Errorf("each MCP server in array must have a name")
			}
			out = append(out, normalizeServerConfig(s))
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("no MCP servers found in JSON array")
		}
		return out, nil
	}

	// 2. Map wrapper: {"mcpServers": { "name": { ... } }}
	var wrapper struct {
		MCPServers map[string]ServerConfig `json:"mcpServers"`
		Servers    map[string]ServerConfig `json:"servers"`
	}
	if err := json.Unmarshal([]byte(raw), &wrapper); err == nil {
		m := wrapper.MCPServers
		if len(m) == 0 {
			m = wrapper.Servers
		}
		if len(m) > 0 {
			out := make([]ServerConfig, 0, len(m))
			for name, s := range m {
				if s.Name == "" {
					s.Name = name
				}
				out = append(out, normalizeServerConfig(s))
			}
			return out, nil
		}
	}

	// 3. Single ServerConfig object
	var single ServerConfig
	if err := json.Unmarshal([]byte(raw), &single); err != nil {
		return nil, fmt.Errorf("invalid MCP JSON: %w", err)
	}
	if strings.TrimSpace(single.Name) == "" {
		return nil, fmt.Errorf("MCP JSON object must include \"name\" (or use {\"mcpServers\": {\"name\": ...}})")
	}
	return []ServerConfig{normalizeServerConfig(single)}, nil
}

func normalizeServerConfig(s ServerConfig) ServerConfig {
	s.Name = strings.TrimSpace(s.Name)
	s.Command = strings.TrimSpace(s.Command)
	s.URL = strings.TrimSpace(s.URL)
	if s.URL == "" {
		s.URL = strings.TrimSpace(s.ServerURL)
	}
	if s.URL != "" {
		s.ServerURL = ""
	}
	if s.Type == "" {
		if s.URL != "" {
			s.Type = "http"
		} else {
			s.Type = "stdio"
		}
	}
	if s.Env == nil {
		s.Env = map[string]string{}
	}
	if s.Headers == nil {
		s.Headers = map[string]string{}
	}
	s.Enabled = true
	return s
}

func parseMCPCLI(raw string) ([]ServerConfig, error) {
	// Strip comment lines and join backslash-continuations.
	var lines []string
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		t = strings.TrimSuffix(t, "\\")
		lines = append(lines, strings.TrimSpace(t))
	}
	joined := strings.Join(lines, " ")
	tokens, err := shellSplit(joined)
	if err != nil {
		return nil, err
	}
	if len(tokens) == 0 {
		return nil, fmt.Errorf("empty MCP CLI command")
	}

	// Skip leading binary + "mcp" + "add" if present (claude/opencode/codex).
	i := 0
	if i < len(tokens) {
		head := strings.ToLower(tokens[i])
		if head == "claude" || head == "opencode" || head == "codex" || head == "rakit" {
			i++
		}
	}
	if i < len(tokens) && strings.ToLower(tokens[i]) == "mcp" {
		i++
	}
	if i < len(tokens) && strings.ToLower(tokens[i]) == "add" {
		i++
	}

	cfg := ServerConfig{
		Enabled: true,
		Env:     map[string]string{},
		Headers: map[string]string{},
	}

	var positionals []string
	var cmdTokens []string

	for i < len(tokens) {
		tok := tokens[i]
		if tok == "--" {
			cmdTokens = append(cmdTokens, tokens[i+1:]...)
			break
		}
		switch {
		case tok == "-t" || tok == "--transport":
			if i+1 >= len(tokens) {
				return nil, fmt.Errorf("%s requires a value", tok)
			}
			cfg.Type = strings.ToLower(tokens[i+1])
			i += 2
		case strings.HasPrefix(tok, "--transport="):
			cfg.Type = strings.ToLower(strings.TrimPrefix(tok, "--transport="))
			i++
		case tok == "-e" || tok == "--env":
			if i+1 >= len(tokens) {
				return nil, fmt.Errorf("%s requires KEY=VAL", tok)
			}
			k, v, ok := strings.Cut(tokens[i+1], "=")
			if !ok {
				return nil, fmt.Errorf("invalid env %q (expected KEY=VAL)", tokens[i+1])
			}
			cfg.Env[k] = v
			i += 2
		case strings.HasPrefix(tok, "--env="):
			kv := strings.TrimPrefix(tok, "--env=")
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				return nil, fmt.Errorf("invalid env %q (expected KEY=VAL)", kv)
			}
			cfg.Env[k] = v
			i++
		case tok == "-H" || tok == "--header":
			if i+1 >= len(tokens) {
				return nil, fmt.Errorf("%s requires \"Key: Value\"", tok)
			}
			k, v, ok := strings.Cut(tokens[i+1], ":")
			if !ok {
				return nil, fmt.Errorf("invalid header %q (expected \"Key: Value\")", tokens[i+1])
			}
			cfg.Headers[strings.TrimSpace(k)] = strings.TrimSpace(v)
			i += 2
		case strings.HasPrefix(tok, "--header="):
			hv := strings.TrimPrefix(tok, "--header=")
			k, v, ok := strings.Cut(hv, ":")
			if !ok {
				return nil, fmt.Errorf("invalid header %q (expected \"Key: Value\")", hv)
			}
			cfg.Headers[strings.TrimSpace(k)] = strings.TrimSpace(v)
			i++
		case tok == "--url":
			if i+1 >= len(tokens) {
				return nil, fmt.Errorf("--url requires a URL")
			}
			cfg.URL = tokens[i+1]
			i += 2
		case strings.HasPrefix(tok, "--url="):
			cfg.URL = strings.TrimPrefix(tok, "--url=")
			i++
		case tok == "--bearer-token-env-var":
			if i+1 >= len(tokens) {
				return nil, fmt.Errorf("--bearer-token-env-var requires an env var name")
			}
			envVar := strings.TrimSpace(tokens[i+1])
			cfg.Headers["Authorization"] = "Bearer ${" + envVar + "}"
			i += 2
		case strings.HasPrefix(tok, "--bearer-token-env-var="):
			envVar := strings.TrimSpace(strings.TrimPrefix(tok, "--bearer-token-env-var="))
			cfg.Headers["Authorization"] = "Bearer ${" + envVar + "}"
			i++
		case tok == "-s" || tok == "--scope":
			if i+1 < len(tokens) {
				i += 2
			} else {
				i++
			}
		case strings.HasPrefix(tok, "--scope="):
			i++
		default:
			positionals = append(positionals, tok)
			i++
		}
	}

	if len(positionals) == 0 {
		return nil, fmt.Errorf("missing MCP server name")
	}
	cfg.Name = positionals[0]
	if len(positionals) > 1 && cfg.URL == "" {
		// Claude/OpenCode HTTP style: `claude mcp add --transport http nama-server https://...`
		if strings.HasPrefix(positionals[1], "http://") || strings.HasPrefix(positionals[1], "https://") {
			cfg.URL = positionals[1]
		} else if len(cmdTokens) == 0 {
			cmdTokens = append(cmdTokens, positionals[1:]...)
		}
	}

	if len(cmdTokens) > 0 {
		cfg.Command = cmdTokens[0]
		cfg.Args = cmdTokens[1:]
	}

	cfg = normalizeServerConfig(cfg)
	if cfg.URL == "" && cfg.Command == "" {
		return nil, fmt.Errorf("MCP server %q requires either a command (after --) or a URL", cfg.Name)
	}
	return []ServerConfig{cfg}, nil
}

// shellSplit splits a command line respecting single and double quotes.
func shellSplit(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	inToken := false
	var quote rune

	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			inToken = true
		case r == '\'' || r == '"':
			quote = r
			inToken = true
		case r == ' ' || r == '\t' || r == '\n':
			if inToken {
				out = append(out, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated quote in command")
	}
	if inToken {
		out = append(out, cur.String())
	}
	return out, nil
}
