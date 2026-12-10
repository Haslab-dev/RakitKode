package llm

import (
	"reflect"
	"testing"
)

func TestApplyReasoningParamsPerProvider(t *testing.T) {
	cases := []struct {
		family, model, effort string
		want                  map[string]interface{}
		absent                []string
	}{
		{"glm", "glm-4.7", "low",
			map[string]interface{}{"thinking": map[string]interface{}{"type": "enabled"}, "reasoning_effort": "low"}, nil},
		{"glm", "glm-4.7", "off",
			map[string]interface{}{"thinking": map[string]interface{}{"type": "disabled"}}, []string{"reasoning_effort"}},
		{"deepseek", "deepseek-v4-pro", "medium",
			map[string]interface{}{"thinking": map[string]interface{}{"type": "enabled"}, "reasoning_effort": "high"}, nil},
		{"deepseek", "deepseek-v4-pro", "low",
			map[string]interface{}{"thinking": map[string]interface{}{"type": "enabled"}, "reasoning_effort": "low"}, nil},
		{"deepseek", "deepseek-v4-pro", "off",
			map[string]interface{}{"thinking": map[string]interface{}{"type": "disabled"}}, []string{"reasoning_effort"}},
		{"qwen", "qwen3.5-plus", "high",
			map[string]interface{}{"enable_thinking": true}, []string{"reasoning_effort", "thinking"}},
		{"qwen", "qwen3.5-plus", "off",
			map[string]interface{}{"enable_thinking": false}, []string{"reasoning_effort", "thinking"}},
		{"anthropic", "claude-sonnet-5-5", "low",
			map[string]interface{}{"thinking": map[string]interface{}{"type": "enabled", "budget_tokens": 1024}, "max_tokens": 9216},
			[]string{"reasoning_effort"}},
		{"openrouter", "anthropic/claude-sonnet-5-5", "high",
			map[string]interface{}{"reasoning": map[string]interface{}{"effort": "high"}}, nil},
		{"openai", "gpt-5", "low",
			map[string]interface{}{"reasoning_effort": "low"}, []string{"thinking", "enable_thinking"}},
		{"gemini", "gemini-3-flash", "high",
			map[string]interface{}{"reasoning_effort": "high"}, []string{"thinking", "enable_thinking"}},
	}
	for _, tc := range cases {
		body := map[string]interface{}{"model": tc.model}
		if !applyReasoningParams(body, tc.family, tc.model, tc.effort) {
			t.Fatalf("%s/%s/%s: expected reasoning params to be injected", tc.family, tc.model, tc.effort)
		}
		for k, want := range tc.want {
			if !reflect.DeepEqual(body[k], want) {
				t.Errorf("%s/%s: %s = %#v, want %#v", tc.family, tc.effort, k, body[k], want)
			}
		}
		for _, k := range tc.absent {
			if _, ok := body[k]; ok {
				t.Errorf("%s/%s: unexpected field %q", tc.family, tc.effort, k)
			}
		}
	}
}

func TestApplyReasoningParamsOffSendsNothingWhereUnsupported(t *testing.T) {
	// A non-thinking request on a model that can disable thinking must send
	// no reasoning field at all (OpenAI/Gemini reject or ignore extras).
	for _, tc := range []struct{ fam, model string }{{"gemini", "gemini-3-flash"}, {"openai", "gpt-4o"}} {
		body := map[string]interface{}{}
		if applyReasoningParams(body, tc.fam, tc.model, "off") || len(body) != 0 {
			t.Fatalf("%s/%s: effort off must inject nothing, got %#v", tc.fam, tc.model, body)
		}
	}
}

func TestAlwaysThinkingModelsClampOffToLowest(t *testing.T) {
	// Forced-thinking models cannot be switched off: "off" must map to the
	// lowest effort, and thinking.type must NEVER be "disabled" there.
	for _, m := range []string{"glm-5.3", "glm-5.3-flash", "glm-5.4", "gemini-3-pro", "o3"} {
		fam := providerFamily("", "", m)
		body := map[string]interface{}{}
		applyReasoningParams(body, fam, m, "off")
		if th, ok := body["thinking"].(map[string]interface{}); ok && th["type"] == "disabled" {
			t.Fatalf("%s: must not disable forced thinking, got %#v", m, body)
		}
		if len(body) == 0 {
			t.Fatalf("%s: expected lowest effort to be sent, got nothing", m)
		}
	}
}

func TestNearestEffortLevelRoundsUp(t *testing.T) {
	cases := []struct {
		fam, model, want, in string
	}{
		{"deepseek", "deepseek-v4-pro", "high", "medium"}, // docs: medium -> high
		{"deepseek", "deepseek-v4-pro", "low", "minimal"}, // nothing below low
		{"deepseek", "deepseek-v4-pro", "max", "ultra"},   // nothing above max
		{"glm", "glm-4.7", "off", "off"},                  // can disable: off stays off
		{"glm", "glm-5.4", "low", "off"},                  // forced thinking: off -> lowest
		{"openai", "gpt-5", "high", "max"},                // no max/xhigh on gpt-5
		{"openai", "gpt-5", "minimal", "none"},
	}
	for _, tc := range cases {
		c := ReasoningCapabilityForFamily(tc.fam, tc.model)
		if got := NearestEffortLevel(c, tc.in); got != tc.want {
			t.Errorf("%s/%s %q -> %q, want %q", tc.fam, tc.model, tc.in, got, tc.want)
		}
	}
}

func TestProviderFamilyDetection(t *testing.T) {
	cases := []struct {
		providerID, baseURL, model, want string
	}{
		{"prov-1796045489353", "https://api.z.ai/api/coding/paas/v4", "glm-5.4", "glm"},
		{"prov-1796045489353", "https://open.bigmodel.cn/api/paas/v4", "glm-4.7", "glm"},
		{"prov-1", "https://api.deepseek.com/v1", "deepseek-v4-pro", "deepseek"},
		{"prov-2", "https://dashscope.aliyuncs.com/compatible-mode/v1", "qwen3.5-plus", "qwen"},
		{"prov-anthropic", "https://api.anthropic.com/v1", "claude-opus-5-5", "anthropic"},
		{"prov-3", "https://openrouter.ai/api/v1", "x/y", "openrouter"},
		{"prov-4", "https://generativelanguage.googleapis.com/v1beta/openai", "gemini-3-flash", "gemini"},
		{"openai", "https://api.openai.com/v1", "gpt-5", "openai"},
		// Aggregators: family inferred from the model name.
		{"prov-kenari", "https://kenari.id/v1", "deepseek-v4-1-flash", "deepseek"},
		{"prov-kenari", "https://kenari.id/v1", "claude-opus-5-5", "anthropic"},
		{"prov-kenari", "https://kenari.id/v1", "mimo-v2-6-flash", "mimo"},
		{"prov-kenari", "https://kenari.id/v1", "minimax-m2.5", "minimax"},
		{"prov-kenari", "https://kenari.id/v1", "kimi-k2.6", "kimi"},
		{"prov-kenari", "https://kenari.id/v1", "ling-flash-2.0", "ling"},
		{"prov-kenari", "https://kenari.id/v1", "doubao-seed-1-6", "doubao"},
		{"prov-kenari", "https://kenari.id/v1", "mistral-medium-3-5", "mistral"},
		{"prov-mistral", "https://api.mistral.ai/v1", "mistral-large-2411", "mistral"},
		{"openrouter", "https://openrouter.ai/api/v1", "deepseek/deepseek-v4", "openrouter"},
	}
	for _, tc := range cases {
		if got := providerFamily(tc.providerID, tc.baseURL, tc.model); got != tc.want {
			t.Errorf("providerFamily(%q, %q, %q) = %q, want %q", tc.providerID, tc.baseURL, tc.model, got, tc.want)
		}
	}
}

// staleBindingProfiles mirrors the real-world pollution: an Anthropic profile
// whose SelectedModels picked up GLM models while it was the active profile.
func staleBindingProfiles() []ProviderProfile {
	return []ProviderProfile{
		{ID: "prov-anthropic", Name: "Anthropic Claude", BaseURL: "https://api.anthropic.com/v1", Enabled: true,
			SelectedModels:  []string{"glm-5.4", "claude-opus-5-5"},
			AvailableModels: []string{"claude-opus-5-5", "claude-sonnet-5-5"}},
		{ID: "prov-zhipu", Name: "Zhipu Kantor", BaseURL: "https://api.z.ai/api/coding/paas/v4", Enabled: true,
			SelectedModels:  []string{"glm-5.3-flash"},
			AvailableModels: []string{"glm-5.4", "glm-5.3-flash"}},
	}
}

func TestFindProviderForModelPrefersCatalogOverStaleSelection(t *testing.T) {
	c := NewLLMClient(t.TempDir())
	c.profiles = staleBindingProfiles()
	if got := c.FindProviderForModel("glm-5.4"); got != "prov-zhipu" {
		t.Fatalf("glm-5.4 resolved to %q; want prov-zhipu (catalog beats stale selection)", got)
	}
	if got := c.FindProviderForModel("claude-opus-5-5"); got != "prov-anthropic" {
		t.Fatalf("claude-opus-5-5 resolved to %q; want prov-anthropic", got)
	}
}

func TestSetActiveModelReroutesForeignModel(t *testing.T) {
	c := NewLLMClient(t.TempDir())
	c.profiles = staleBindingProfiles()

	c.SetActiveModel("prov-anthropic", "glm-5.4")
	c.mu.RLock()
	pid, model := c.providerID, c.model
	c.mu.RUnlock()
	if pid != "prov-zhipu" || model != "glm-5.4" {
		t.Fatalf("binding glm-5.4 via anthropic profile -> provider=%q model=%q; want prov-zhipu/glm-5.4", pid, model)
	}

	// A model the chosen profile actually serves keeps that profile.
	c.SetActiveModel("prov-anthropic", "claude-opus-5-5")
	c.mu.RLock()
	pid = c.providerID
	c.mu.RUnlock()
	if pid != "prov-anthropic" {
		t.Fatalf("claude-opus-5-5 re-routed to %q; want prov-anthropic", pid)
	}
}

func TestSanitizeProfilesDropsStaleCrossProviderSelections(t *testing.T) {
	list := []ProviderProfile{
		{ID: "prov-anthropic", Name: "Anthropic Claude",
			SelectedModels:  []string{"glm-5.4", "mimo-v2-6-flash", "claude-opus-5-5"},
			AvailableModels: []string{"claude-opus-5-5"}},
		{ID: "prov-zhipu", Name: "Zhipu Kantor",
			SelectedModels:  []string{"glm-5.4"},
			AvailableModels: []string{"glm-5.4"}},
	}
	got := sanitizeProfiles(list)
	if want := []string{"mimo-v2-6-flash", "claude-opus-5-5"}; !reflect.DeepEqual(got[0].SelectedModels, want) {
		t.Fatalf("anthropic selection = %v; want %v (stale glm-5.4 dropped, unknown custom model kept)", got[0].SelectedModels, want)
	}
	if want := []string{"glm-5.4"}; !reflect.DeepEqual(got[1].SelectedModels, want) {
		t.Fatalf("zhipu selection = %v; want %v", got[1].SelectedModels, want)
	}
}

func TestToggleAndPresetDialects(t *testing.T) {
	cases := []struct {
		family, model, effort string
		want                  map[string]interface{}
	}{
		{"mimo", "mimo-v2-6-flash", "high", map[string]interface{}{"thinking": map[string]interface{}{"type": "enabled"}}},
		{"mimo", "mimo-v2-6-flash", "off", map[string]interface{}{"thinking": map[string]interface{}{"type": "disabled"}}},
		{"ling", "ling-flash-2.0", "medium", map[string]interface{}{"chat_template_kwargs": map[string]interface{}{"enable_thinking": true}}},
		{"ling", "ling-flash-2.0", "off", map[string]interface{}{"chat_template_kwargs": map[string]interface{}{"enable_thinking": false}}},
		{"kimi", "kimi-k2.6", "off", map[string]interface{}{"chat_template_kwargs": map[string]interface{}{"thinking": false}, "temperature": 0.6}},
		{"kimi", "kimi-k2.6", "high", map[string]interface{}{"chat_template_kwargs": map[string]interface{}{"thinking": true}, "temperature": 1.0}},
		{"kimi", "kimi-k2-thinking", "off", map[string]interface{}{"chat_template_kwargs": map[string]interface{}{"thinking": true}, "temperature": 1.0}},
		{"doubao", "doubao-seed-1-6", "medium", map[string]interface{}{"thinking": map[string]interface{}{"type": "enabled"}, "reasoning_effort": "high"}},
		{"doubao", "doubao-seed-1-6", "off", map[string]interface{}{"thinking": map[string]interface{}{"type": "disabled"}}},
		{"mistral", "mistral-medium-3-5", "off", map[string]interface{}{"reasoning_effort": "none"}},
		{"mistral", "mistral-large-2411", "off", map[string]interface{}{"reasoning_effort": "low"}},
		{"minimax", "minimax-m2.5", "off", map[string]interface{}{"reasoning_effort": "low"}},
	}
	for _, tc := range cases {
		body := map[string]interface{}{}
		applyReasoningParams(body, tc.family, tc.model, tc.effort)
		if !reflect.DeepEqual(body, tc.want) {
			t.Errorf("%s/%s %q = %v, want %v", tc.family, tc.model, tc.effort, body, tc.want)
		}
	}
}

func TestUnsetEffortInjectsNothing(t *testing.T) {
	for _, fam := range []string{"glm", "deepseek", "qwen", "kimi", "mistral", "mimo", "openai"} {
		body := map[string]interface{}{}
		if applyReasoningParams(body, fam, "x", "") || len(body) != 0 {
			t.Fatalf("%s: unset effort must inject nothing, got %#v", fam, body)
		}
	}
}

func TestGLM53PlusNeverSendsThinkingDisabledAcrossProviders(t *testing.T) {
	models := []string{
		"glm-5.3", "glm-5.3-flash", "glm-5.3-flashx", "glm-5.3-air",
		"glm-5.4", "glm-5.4-plus", "glm-5.5", "glm-6.0",
		"z-ai/glm-5.3", "zhipu/glm-5.4:free",
	}
	providers := []struct {
		id, baseURL string
	}{
		{"zhipu", "https://open.bigmodel.cn/api/paas/v4"},
		{"zai", "https://api.z.ai/api/coding/paas/v4"},
		{"glm", "https://api.z.ai/api/paas/v4"},
		{"openrouter", "https://openrouter.ai/api/v1"},
		{"custom-gw", "https://gateway.example.com/v1"},
	}
	for _, p := range providers {
		for _, m := range models {
			for _, eff := range []string{"off", "none"} {
				fam := providerFamily(p.id, p.baseURL, m)
				body := map[string]interface{}{}
				applyReasoningParams(body, fam, m, eff)
				if th, ok := body["thinking"].(map[string]interface{}); ok && th["type"] == "disabled" {
					t.Fatalf("provider=%s model=%s effort=%s: sent thinking=disabled: %#v", p.id, m, eff, body)
				}
				if r, ok := body["reasoning"].(map[string]interface{}); ok && r["enabled"] == false {
					t.Fatalf("provider=%s model=%s effort=%s: sent reasoning.enabled=false: %#v", p.id, m, eff, body)
				}
			}
		}
	}
}

func TestDeepSeekToolLoopReasoningContentPreservedAndBackfilled(t *testing.T) {
	msgs := []LLMMessage{
		{Role: RoleSystem, Content: "sys"},
		{Role: RoleUser, Content: "turn 1"},
		{Role: RoleAssistant, Content: " ", ReasoningContent: "old thought", ToolCalls: []ToolCall{{ID: "c1", Type: "function"}}},
		{Role: RoleTool, Content: "res1", ToolCallID: "c1"},
		{Role: RoleUser, Content: "turn 2"},
		{Role: RoleAssistant, Content: " ", ReasoningContent: "active thought", ToolCalls: []ToolCall{{ID: "c2", Type: "function"}}},
		{Role: RoleTool, Content: "res2", ToolCallID: "c2"},
		{Role: RoleAssistant, Content: " ", ReasoningContent: "", ToolCalls: []ToolCall{{ID: "c3", Type: "function"}}},
		{Role: RoleTool, Content: "res3", ToolCallID: "c3"},
	}

	// DeepSeek direct or aggregator: preserves active thought, backfills missing in tool loop, clears prior turn.
	for _, tc := range []struct{ fam, model string }{
		{"deepseek", "deepseek-reasoner"},
		{"openrouter", "deepseek/deepseek-reasoner"},
		{"deepseek", "deepseek-ai/deepseek-r1"},
	} {
		reqBody := map[string]interface{}{"thinking": map[string]interface{}{"type": "enabled"}}
		got := sanitizeMessagesReasoningContent(tc.fam, tc.model, reqBody, msgs)
		if got[2].ReasoningContent != "" {
			t.Errorf("%s/%s: prior turn reasoning_content should be cleared, got %q", tc.fam, tc.model, got[2].ReasoningContent)
		}
		if got[5].ReasoningContent != "active thought" {
			t.Errorf("%s/%s: active tool-loop reasoning_content lost, got %q", tc.fam, tc.model, got[5].ReasoningContent)
		}
		if got[7].ReasoningContent == "" {
			t.Errorf("%s/%s: missing reasoning_content in active tool-loop must be backfilled", tc.fam, tc.model)
		}
	}

	// Strict OpenAI strips reasoning_content.
	gotOAI := sanitizeMessagesReasoningContent("openai", "gpt-4o", map[string]interface{}{}, msgs)
	for i, m := range gotOAI {
		if m.ReasoningContent != "" {
			t.Errorf("openai msg[%d] should strip reasoning_content, got %q", i, m.ReasoningContent)
		}
	}
}

func TestFindFastModelForDeepSeekAndGLM(t *testing.T) {
	c := NewLLMClient(t.TempDir())
	if got := c.FindFastModelFor("deepseek-reasoner"); got != "deepseek-chat" {
		t.Errorf("FindFastModelFor(deepseek-reasoner) = %q, want deepseek-chat", got)
	}
	if got := c.FindFastModelFor("glm-5.3"); got != "glm-5.3-flash" {
		t.Errorf("FindFastModelFor(glm-5.3) = %q, want glm-5.3-flash", got)
	}
	if got := c.FindFastModelFor("glm-4.7"); got != "glm-4.5-flash" {
		t.Errorf("FindFastModelFor(glm-4.7) = %q, want glm-4.5-flash", got)
	}
	if got := c.FindFastModelFor("custom-mock-model"); got != "custom-mock-model" {
		t.Errorf("FindFastModelFor(custom-mock-model) = %q, want custom-mock-model", got)
	}
	if fam := providerFamily("prov-1794969055943", "https://apig-ai.inadigital.co.id/v1", "inadigital-flash"); fam != "deepseek" {
		t.Errorf("providerFamily(inadigital-flash) = %q, want deepseek", fam)
	}
	if fam := providerFamily("prov-1794969055943", "https://apig-ai.inadigital.co.id/v1", "inadigital-pro"); fam != "qwen" {
		t.Errorf("providerFamily(inadigital-pro) = %q, want qwen", fam)
	}
	if fam := providerFamily("prov-1794969055943", "https://apig-ai.inadigital.co.id/v1", "gemini-4-hydrogen-medium"); fam != "gemini" {
		t.Errorf("providerFamily(gemini-4-hydrogen-medium) = %q, want gemini", fam)
	}
	if !IsFastModel("inadigital-flash") {
		t.Errorf("IsFastModel(inadigital-flash) = false, want true")
	}
	if !IsReasoningModel("inadigital-pro") {
		t.Errorf("IsReasoningModel(inadigital-pro) = false, want true")
	}
	if fam := providerFamily("zhipu", "https://api.z.ai/v1", "inadigital-flash"); fam != "deepseek" {
		t.Errorf("providerFamily(zhipu, inadigital-flash) = %q, want deepseek", fam)
	}

	c2 := NewLLMClient(t.TempDir())
	c2.profiles = []ProviderProfile{
		{
			ID:              "zai",
			Name:            "Z.AI GLM Coding Plan",
			BaseURL:         "https://api.z.ai/api/coding/paas/v4",
			Enabled:         true,
			AvailableModels: []string{"glm-4.5-air", "glm-5.3-flash", "glm-5.4"},
		},
	}
	if got := c2.FindFastModelFor("glm-5.4"); got != "glm-4.5-air" {
		t.Errorf("FindFastModelFor(glm-5.4) with Z.AI profile = %q, want glm-4.5-air", got)
	}

	for _, chineseModel := range []string{
		"inadigital-flash", "inadigital-pro", "deepseek-chat", "glm-5.3-flash",
		"qwen3.5-plus", "kimi-k2.6", "minimax-m3", "mimo-v2-6-flash", "ling-flash-2.0", "doubao-seed-1-6",
	} {
		if !c.SupportsDefaultEffortCap(chineseModel) {
			t.Errorf("SupportsDefaultEffortCap(%q) = false, want true", chineseModel)
		}
	}
	for _, nonChinese := range []string{"gpt-4o", "gemini-4-hydrogen-xhigh", "claude-sonnet-5-5"} {
		if c.SupportsDefaultEffortCap(nonChinese) {
			t.Errorf("SupportsDefaultEffortCap(%q) = true, want false", nonChinese)
		}
	}
}

func TestFindFastModelForInadigitalPro(t *testing.T) {
	c := NewLLMClient(t.TempDir())
	c.profiles = []ProviderProfile{
		{
			ID:             "kantor",
			Name:           "Kantor",
			BaseURL:        "https://kantor.example.com/v1",
			Enabled:        true,
			SelectedModels: []string{"inadigital-pro"},
		},
		{
			ID:              "other",
			Name:            "Other",
			Enabled:         true,
			AvailableModels: []string{"qwen3-coder-flash"},
		},
	}
	if got := c.FindFastModelFor("inadigital-pro"); got != "inadigital-flash" {
		t.Fatalf("FindFastModelFor(inadigital-pro) = %q, want inadigital-flash", got)
	}
}
