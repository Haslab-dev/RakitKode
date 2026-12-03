package llm

import (
	"os"
	"strings"
	"testing"
)

// TestSetActiveModelByIDPersists is the regression test for the model change
// that appeared not to stick: SetActiveModelByID updated the in-memory binding
// but never wrote profiles.json, so a restart restored the previous model.
func TestSetActiveModelByIDPersists(t *testing.T) {
	dir := t.TempDir()
	c := NewLLMClient(dir)
	c.profiles = []ProviderProfile{{
		ID:             "prov-kantor",
		Name:           "Kantor",
		APIKey:         "k1",
		BaseURL:        "https://apig-ai.example/v1",
		Enabled:        true,
		SelectedModels: []string{"glm-5.3-flash"},
	}}

	c.SetActiveModelByID("prov-kantor/inadigital-flash")

	if c.model != "inadigital-flash" {
		t.Fatalf("in-memory model = %q, want inadigital-flash", c.model)
	}

	// The active profile file must carry the new choice.
	activeData, err := os.ReadFile(c.profilePath)
	if err != nil {
		t.Fatalf("active profile not written: %v", err)
	}
	if !strings.Contains(string(activeData), "inadigital-flash") {
		t.Fatalf("active profile missing new model:\n%s", activeData)
	}
	if !strings.Contains(string(activeData), "prov-kantor") {
		t.Fatalf("active profile missing provider:\n%s", activeData)
	}

	// The provider list must promote the chosen model, so a reload keeps it
	// at the front of the profile.
	listData, err := os.ReadFile(c.providersPath)
	if err != nil {
		t.Fatalf("providers config not written: %v", err)
	}
	if !strings.Contains(string(listData), "inadigital-flash") {
		t.Fatalf("providers config missing new model:\n%s", listData)
	}

	// A fresh client reading the same directory must come back on the new
	// model, which is what the user actually observes after a restart.
	reloaded := NewLLMClient(dir)
	if reloaded.model != "inadigital-flash" {
		t.Fatalf("after reload model = %q, want inadigital-flash", reloaded.model)
	}
	if reloaded.providerID != "prov-kantor" {
		t.Fatalf("after reload provider = %q, want prov-kantor", reloaded.providerID)
	}
}

// TestSetActiveModelByIDFuzzyPersists covers the fuzzy path: a name fragment
// (like "zai") must also persist the resolved provider, not only the ID path.
func TestSetActiveModelByIDFuzzyPersists(t *testing.T) {
	dir := t.TempDir()
	c := NewLLMClient(dir)
	c.profiles = []ProviderProfile{
		{ID: "prov-1", Name: "Kantor", APIKey: "k1", BaseURL: "https://kantor/v1", Enabled: true, SelectedModels: []string{"glm-5.3-flash"}},
		{ID: "prov-2", Name: "Z.AI GLM Coding Plan", APIKey: "k2", BaseURL: "https://api.z.ai/api/coding/paas/v4", Enabled: true, SelectedModels: []string{"glm-5.3-flash"}},
	}
	c.SetActiveModel("prov-1", "glm-5.3-flash")

	c.SetActiveModelByID("zai/glm-5.3-flash")
	if c.providerID != "prov-2" {
		t.Fatalf("provider = %q, want prov-2", c.providerID)
	}

	reloaded := NewLLMClient(dir)
	if reloaded.providerID != "prov-2" {
		t.Fatalf("reloaded provider = %q, want prov-2 (fuzzy choice was not persisted)", reloaded.providerID)
	}
	if reloaded.baseURL != "https://api.z.ai/api/coding/paas/v4" {
		t.Fatalf("reloaded base = %q, want the Z.AI gateway", reloaded.baseURL)
	}
}
