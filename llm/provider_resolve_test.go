package llm

import (
	"testing"
)

// newResolveTestClient builds a client with two configured profiles that
// mirror the real-world confusion case: a corporate gateway ("Kantor") and a
// vendor plan ("Z.AI GLM Coding Plan") that both serve a model literally
// named "glm-5.3-flash".
func newResolveTestClient(t *testing.T) *LLMClient {
	t.Helper()
	c := NewLLMClient(t.TempDir())
	c.profiles = []ProviderProfile{
		{ID: "prov-1", Name: "Kantor", APIKey: "k1", BaseURL: "https://apig-ai.example/v1", Enabled: true},
		{ID: "prov-2", Name: "Z.AI GLM Coding Plan", APIKey: "k2", BaseURL: "https://api.z.ai/api/coding/paas/v4", Enabled: true},
	}
	return c
}

// TestSetActiveModelByIDExact pins the primary contract: an exact profile ID
// wins before any fuzzy logic runs.
func TestSetActiveModelByIDExact(t *testing.T) {
	c := newResolveTestClient(t)
	c.SetActiveModelByID("prov-1/glm-5.3-flash")
	if c.providerID != "prov-1" || c.baseURL != "https://apig-ai.example/v1" || c.model != "glm-5.3-flash" {
		t.Fatalf("exact match failed: provider=%s model=%s base=%s", c.providerID, c.model, c.baseURL)
	}
}

// TestSetActiveModelByIDFuzzyName is the regression test for the silent
// fallback: "zai" is no profile ID, but it must resolve to the "Z.AI GLM
// Coding Plan" profile instead of silently keeping the previous binding.
func TestSetActiveModelByIDFuzzyName(t *testing.T) {
	c := newResolveTestClient(t)
	// Start on Kantor, like the reported incident.
	c.SetActiveModelByID("prov-1/glm-5.3-flash")

	c.SetActiveModelByID("zai/glm-5.3-flash")
	if c.providerID != "prov-2" {
		t.Fatalf("fuzzy match failed: provider=%s (want prov-2)", c.providerID)
	}
	if c.baseURL != "https://api.z.ai/api/coding/paas/v4" {
		t.Fatalf("fuzzy match bound wrong gateway: %s", c.baseURL)
	}
	if c.model != "glm-5.3-flash" {
		t.Fatalf("model lost: %s", c.model)
	}

	// Punctuation variants normalize to the same profile.
	c.SetActiveModelByID("Z.AI/glm-5.3-flash")
	if c.providerID != "prov-2" {
		t.Fatalf("normalized name match failed: provider=%s", c.providerID)
	}
}

// TestSetActiveModelByIDNoMatchKeepsBinding verifies the no-signal failure is
// gone: an unresolvable fragment keeps the previous binding, and the warning
// path does not panic on a client with zero profiles.
func TestSetActiveModelByIDNoMatchKeepsBinding(t *testing.T) {
	c := newResolveTestClient(t)
	c.SetActiveModelByID("prov-2/m1")
	c.SetActiveModelByID("definitely-not-a-provider/m2")
	if c.providerID != "prov-2" || c.model != "m1" {
		t.Fatalf("binding changed on unmatched provider: provider=%s model=%s", c.providerID, c.model)
	}

	// A fresh client is seeded with a default binding; the unmatched call
	// must leave it exactly as it was (and must not panic).
	empty := NewLLMClient(t.TempDir())
	empty.mu.Lock()
	wantProvider, wantModel := empty.providerID, empty.model
	empty.mu.Unlock()
	empty.SetActiveModelByID("nosuch/m") // must not panic or change anything
	empty.mu.Lock()
	defer empty.mu.Unlock()
	if empty.providerID != wantProvider || empty.model != wantModel {
		t.Fatalf("fresh client binding changed: provider=%s→%s model=%s→%s",
			wantProvider, empty.providerID, wantModel, empty.model)
	}
}

// TestSetActiveModelByIDBuiltinStillWorks guards the existing escape hatch:
// built-in providers (env-key based) must keep working for fragments that
// match no profile.
func TestSetActiveModelByIDBuiltinStillWorks(t *testing.T) {
	c := newResolveTestClient(t)
	t.Setenv("DEEPSEEK_API_KEY", "sk-test")
	c.SetActiveModelByID("deepseek/deepseek-chat")
	if c.providerID != "deepseek" || c.baseURL != "https://api.deepseek.com/v1" {
		t.Fatalf("builtin fallback broken: provider=%s base=%s", c.providerID, c.baseURL)
	}
}

// TestMatchProviderProfileOrdering checks ambiguity handling: an exact ID
// beats a fuzzy name hit, and the first matching profile wins when several
// names contain the query token.
func TestMatchProviderProfileOrdering(t *testing.T) {
	c := newResolveTestClient(t)
	c.mu.Lock()
	defer c.mu.Unlock()

	if p, how := c.matchProviderProfile("prov-2"); p == nil || p.ID != "prov-2" || how != "id" {
		t.Fatalf("exact id match: got %v %q", p, how)
	}
	if p, how := c.matchProviderProfile("Kantor"); p == nil || p.ID != "prov-1" || how != "name" {
		t.Fatalf("name match: got %v %q", p, how)
	}
	if p, _ := c.matchProviderProfile(""); p != nil {
		t.Fatalf("empty query must not match: %v", p)
	}
}

func TestAllowsEmptyAPIKey(t *testing.T) {
	if !IsLocalBaseURL("http://172.28.1.80:8000/v1") {
		t.Fatal("expected LAN IP 172.28.1.80 to be treated as local/private")
	}
	if !IsLocalBaseURL("http://192.168.1.50:11434/v1") {
		t.Fatal("expected LAN IP 192.168.1.50 to be treated as local/private")
	}
	if !AllowsEmptyAPIKey("prov-1796627024285", "http://172.28.1.80:8000/v1") {
		t.Fatal("expected custom LAN provider to allow empty API key")
	}
	if !AllowsEmptyAPIKey("prov-custom-gw", "https://my-gateway.internal/v1") {
		t.Fatal("expected custom provider with BaseURL to allow empty API key")
	}
	if AllowsEmptyAPIKey("openai", "https://api.openai.com/v1") {
		t.Fatal("expected built-in OpenAI provider to require an API key")
	}
}

func TestFindProviderForModelReroutesStalePrefix(t *testing.T) {
	c := newResolveTestClient(t)
	c.mu.Lock()
	c.profiles = []ProviderProfile{
		{
			ID:              "prov-zai",
			Name:            "Z.AI",
			BaseURL:         "https://api.z.ai/api/coding/paas/v4",
			AvailableModels: []string{"glm-5.3-flash"},
		},
		{
			ID:              "prov-local",
			Name:            "Model Kantor Local",
			BaseURL:         "http://172.28.1.80:8000/v1",
			AvailableModels: []string{"model-lokal"},
		},
	}
	c.mu.Unlock()

	if got := c.FindProviderForModel("prov-zai/model-lokal"); got != "prov-local" {
		t.Fatalf("expected stale prefix prov-zai/model-lokal to re-route to prov-local, got %q", got)
	}
	if got := c.FindProviderForModel("prov-zai/glm-5.3-flash"); got != "prov-zai" {
		t.Fatalf("expected prov-zai/glm-5.3-flash to stay on prov-zai, got %q", got)
	}
}

func TestUpdateProviderKeyAndBaseURL(t *testing.T) {
	c := newResolveTestClient(t)
	c.SetActiveModel("prov-1", "glm-5.3-flash")

	if err := c.UpdateProviderKey("prov-1", "sk-updated-999"); err != nil {
		t.Fatalf("UpdateProviderKey failed: %v", err)
	}
	if err := c.UpdateProviderBaseURL("prov-1", "https://new-gateway.example/v1/"); err != nil {
		t.Fatalf("UpdateProviderBaseURL failed: %v", err)
	}

	cfg := c.GetConfig()
	if cfg.APIKey != "sk-updated-999" {
		t.Fatalf("expected updated active key, got %q", cfg.APIKey)
	}
	if cfg.BaseURL != "https://new-gateway.example/v1" {
		t.Fatalf("expected trimmed updated baseURL, got %q", cfg.BaseURL)
	}
}

func TestSetActiveModelByIDNeverClobbersCustomToOpenAI(t *testing.T) {
	c := NewLLMClient(t.TempDir())
	_, err := c.UpsertProviderProfile(ProviderProfile{
		ID:              "my-proxy",
		Name:            "My Proxy",
		APIKey:          "sk-custom-key",
		BaseURL:         "https://my-gateway.example/v1",
		Enabled:         true,
		AvailableModels: []string{"openai/gpt-4o", "claude-sonnet-4"},
	})
	if err != nil {
		t.Fatal(err)
	}
	c.SetActiveModel("my-proxy", "claude-sonnet-4")

	// Switching to "openai/gpt-4o" must stay on my-proxy and never fall back to api.openai.com.
	c.SetActiveModelByID("openai/gpt-4o")
	cfg := c.GetConfig()
	if cfg.ProviderID != "my-proxy" || cfg.BaseURL != "https://my-gateway.example/v1" || cfg.APIKey != "sk-custom-key" {
		t.Fatalf("custom profile clobbered to %+v", cfg)
	}
}
