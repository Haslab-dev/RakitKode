package agentconfig

// Seeding: apply a canonical Config (from rakitkode.json) to the running
// engine — provider profiles into the LLM client, MCP servers into the
// manager. Engine-owned state stays authoritative after startup.

import (
	"fmt"
	"os"

	"github.com/Haslab-dev/RakitKode/llm"
	"github.com/Haslab-dev/RakitKode/mcp"
)

// SeedResult reports what the startup seed changed.
type SeedResult struct {
	Providers  []string // provider IDs upserted
	MCPServers []string // server names saved
	Notes      []string
}

// ProviderProfiles converts canonical providers+models into engine provider
// profiles. APIKeyEnv is resolved against the environment; providers with no
// usable key are still returned (Enabled=false) so they show up in /provider.
func (c *Config) ProviderProfiles() []llm.ProviderProfile {
	out := make([]llm.ProviderProfile, 0, len(c.Providers))
	for id, p := range c.Providers {
		key := p.APIKey
		if key == "" && p.APIKeyEnv != "" {
			key = os.Getenv(p.APIKeyEnv)
		}
		apiType := "openai"
		switch p.Protocol {
		case ProtocolAnthropicMessages:
			apiType = "anthropic"
		case ProtocolResponses:
			apiType = "openai-responses"
		}
		prof := llm.ProviderProfile{
			ID:      id,
			Name:    firstNonEmpty(p.Name, id),
			APIType: apiType,
			APIKey:  key,
			BaseURL: p.BaseURL,
			Enabled: key != "",
		}
		for _, mid := range c.providerModelIDs(id) {
			prof.AvailableModels = append(prof.AvailableModels, mid)
		}
		prof.SelectedModels = prof.AvailableModels
		out = append(out, prof)
	}
	return out
}

func (c *Config) providerModelIDs(providerID string) []string {
	var ids []string
	for _, m := range c.Models {
		if m.Provider == providerID && m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// ToMCPConfig converts one canonical MCP server into the manager's shape.
func (s MCPServer) ToMCPConfig(name string) mcp.ServerConfig {
	return mcp.ServerConfig{
		Name:    name,
		Command: s.Command,
		Args:    s.Args,
		Env:     s.Env,
		Type:    s.Transport,
		URL:     s.URL,
		Headers: s.Headers,
	}
}

// SeedToEngine applies the config to the engine's LLM client and MCP manager.
// Existing entries with the same ID are replaced (canonical config wins at
// startup); everything else is left untouched.
func (c *Config) SeedToEngine(llmClient *llm.LLMClient, mcpMgr *mcp.Manager) (*SeedResult, error) {
	res := &SeedResult{}
	if llmClient != nil {
		for _, prof := range c.ProviderProfiles() {
			if _, err := llmClient.UpsertProviderProfile(prof); err != nil {
				res.Notes = append(res.Notes, fmt.Sprintf("provider %s: %v", prof.ID, err))
				continue
			}
			res.Providers = append(res.Providers, prof.ID)
		}
		if c.Defaults.Model != "" {
			llmClient.SetActiveModelByID(modelIDOnly(c.Defaults.Model))
		}
	}
	if mcpMgr != nil {
		for name, s := range c.MCPServers {
			if !s.IsEnabled() {
				continue
			}
			if _, err := mcpMgr.SaveServer(s.ToMCPConfig(name)); err != nil {
				res.Notes = append(res.Notes, fmt.Sprintf("mcp %s: %v", name, err))
				continue
			}
			res.MCPServers = append(res.MCPServers, name)
		}
	}
	return res, nil
}

// modelIDOnly strips the provider prefix: "myai/mimo" -> "mimo" style ids the
// engine understands via SetActiveModelByID.
func modelIDOnly(full string) string {
	for i := 0; i < len(full); i++ {
		if full[i] == '/' {
			return full[i+1:]
		}
	}
	return full
}
