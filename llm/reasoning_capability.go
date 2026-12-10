package llm

import "strings"

// Effort levels, ordered from cheapest to deepest. Canonical names are what
// the UI stores; providers that use different words map them in
// applyReasoningParams.
const (
	EffortNone = "none"
	EffortOff  = "off"
	// EffortOn marks a toggle-only model (MiMo, Ling, Kimi): thinking can be
	// switched on or off but has no depth dial, so every level maps to "on".
	EffortOn      = "on"
	EffortMinimal = "minimal"
	EffortLow     = "low"
	EffortMedium  = "medium"
	EffortHigh    = "high"
	EffortXHigh   = "xhigh"
	EffortMax     = "max"
	EffortUltra   = "ultra"
)

// ReasoningCapability describes what a provider+model pair accepts so the
// reasoning selector only offers levels the model actually supports.
type ReasoningCapability struct {
	// Style is the request-field dialect: "reasoning_effort", "thinking",
	// "thinking_effort", "enable_thinking", "chat_template_kwargs",
	// "openrouter", "adaptive" or "none".
	Style string `json:"style"`
	// Levels lists the selectable effort levels in display order, lowest first.
	// It excludes Off, which is described separately by CanDisable. A
	// toggle-only model lists just EffortOn.
	Levels []string `json:"levels"`
	// CanDisable reports whether thinking can be switched off. False for
	// always-thinking models (GLM-5.3/5.4, DeepSeek reasoner, Kimi thinking,
	// MiniMax, most Mistral).
	CanDisable bool `json:"can_disable"`
	// SupportsEffort reports whether any effort hint is accepted at all.
	SupportsEffort bool `json:"supports_effort"`
	// DefaultLevel is what the model does when nothing is sent ("" = provider default).
	DefaultLevel string `json:"default_level,omitempty"`
}

func newCap(style string, levels []string, canDisable bool) ReasoningCapability {
	return ReasoningCapability{Style: style, Levels: levels, CanDisable: canDisable, SupportsEffort: true}
}

func newToggle(style string, canDisable bool) ReasoningCapability {
	return ReasoningCapability{Style: style, Levels: []string{EffortOn}, CanDisable: canDisable, SupportsEffort: true}
}

var (
	openAILevels      = []string{EffortLow, EffortMedium, EffortHigh}
	openAIProLevels   = []string{EffortMinimal, EffortLow, EffortMedium, EffortHigh}
	openAIStepsLevels = []string{EffortNone, EffortLow, EffortMedium, EffortHigh}
	geminiFlashLevels = []string{EffortLow, EffortMedium, EffortHigh}
	geminiProLevels   = []string{EffortLow, EffortHigh}
	glmLevels         = []string{EffortLow, EffortMedium, EffortHigh}
	deepseekLevels    = []string{EffortLow, EffortHigh, EffortMax}
	doubaoLevels      = []string{EffortLow, EffortHigh}
	qwenLevels        = []string{EffortLow, EffortMedium, EffortHigh}
	minimaxLevels     = []string{EffortLow, EffortMedium, EffortHigh}
	mistralLevels     = []string{EffortLow, EffortMedium, EffortHigh}
	grokLevels        = []string{EffortLow, EffortHigh}
	claudeLevels      = []string{EffortLow, EffortMedium, EffortHigh, EffortMax}
)

// mistralCanBeDisabled: Mistral accepts reasoning_effort "none" only on these
// models; the rest always think (vendor preset note).
func mistralCanBeDisabled(model string) bool {
	m := strings.ToLower(model)
	return strings.HasPrefix(m, "mistral-medium-3-5") || strings.HasPrefix(m, "mistral-small-2603")
}

// ReasoningCapabilityFor returns the capability for a provider+model pair.
// It is conservative: unknown models report no effort control rather than
// guessing, so the selector hides instead of offering something ignored.
func ReasoningCapabilityFor(providerID, baseURL, model string) ReasoningCapability {
	return ReasoningCapabilityForFamily(providerFamily(providerID, baseURL, model), model)
}

// ReasoningCapabilityForFamily is ReasoningCapabilityFor with the family
// already resolved (used by the request path, which has it to hand). All
// name-based routing lives in providerFamily, so this switch and the request
// dialect can never disagree about which family a model belongs to.
func ReasoningCapabilityForFamily(fam, model string) ReasoningCapability {
	m := strings.ToLower(model)
	switch fam {
	case "glm":
		if glmForcedThinking(model) {
			// Forced-on: effort still tunes depth, thinking cannot be disabled.
			return newCap("thinking_effort", glmLevels, false)
		}
		return newCap("thinking_effort", glmLevels, true)
	case "deepseek":
		if strings.Contains(m, "reasoner") {
			return newCap("thinking", deepseekLevels, false)
		}
		return newCap("thinking", deepseekLevels, true)
	case "doubao":
		// *-thinking variants are thinking-only models.
		if strings.Contains(m, "thinking") {
			return newCap("thinking", doubaoLevels, false)
		}
		return newCap("thinking", doubaoLevels, true)
	case "qwen":
		return newCap("enable_thinking", qwenLevels, true)
	case "mimo":
		return newToggle("thinking", true)
	case "ling":
		return newToggle("chat_template_kwargs", true)
	case "kimi":
		return newToggle("chat_template_kwargs", !strings.Contains(m, "thinking"))
	case "mistral":
		if mistralCanBeDisabled(model) {
			// "Off" is sent as reasoning_effort "none".
			return newCap("reasoning_effort", mistralLevels, true)
		}
		return newCap("reasoning_effort", mistralLevels, false)
	case "anthropic":
		return ReasoningCapability{Style: "adaptive", Levels: claudeLevels, CanDisable: false, SupportsEffort: true}
	case "openrouter":
		// OpenRouter normalises everything to reasoning.effort; which levels
		// are accepted still depends on the underlying model ("vendor/model").
		under := m
		if i := strings.Index(under, "/"); i >= 0 {
			under = under[i+1:]
		}
		uc := ReasoningCapabilityForFamily(modelFamily(under), under)
		if !uc.SupportsEffort || len(uc.Levels) == 0 {
			return newCap("openrouter", []string{EffortLow, EffortMedium, EffortHigh}, true)
		}
		uc.Style = "openrouter"
		// OpenRouter documents the gateway-wide ladder as max, xhigh, high,
		// medium, low, minimal, none; which of those a model accepts is
		// model-specific and published in GET /api/v1/models as
		// `reasoning.supported_efforts`. The registry set is the safe floor.
		if strings.HasPrefix(under, "claude") {
			uc.Levels = []string{EffortLow, EffortMedium, EffortHigh, EffortMax}
		}
		return uc
	case "gemini":
		if strings.Contains(m, "flash") {
			return newCap("reasoning_effort", geminiFlashLevels, true)
		}
		return newCap("reasoning_effort", geminiProLevels, false)
	case "grok":
		return newCap("reasoning_effort", grokLevels, true)
	case "minimax":
		// Vendor preset exposes low/medium/high and no "off".
		return newCap("reasoning_effort", minimaxLevels, false)
	default: // openai and unknown OpenAI-compatible gateways
		switch {
		case strings.HasPrefix(m, "o1") || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4") || strings.HasPrefix(m, "gpt-5"):
			return newCap("reasoning_effort", openAIProLevels, false)
		case strings.HasPrefix(m, "gpt-"):
			return newCap("reasoning_effort", openAILevels, true)
		default:
			// Unknown model: no effort control rather than a wrong hint.
			return ReasoningCapability{Style: "none"}
		}
	}
}

// SupportsEffortLevel reports whether level (or Off) is selectable for the pair.
func SupportsEffortLevel(c ReasoningCapability, level string) bool {
	if level == "" {
		return true
	}
	if level == EffortOff || level == EffortNone {
		return c.CanDisable
	}
	if !c.SupportsEffort {
		return false
	}
	return containsLevel(c.Levels, level)
}

// NearestEffortLevel maps a stored level onto a supported one so a stale
// choice (e.g. "max" on a model that tops out at "high") still sends a
// valid request. Returns "" when the model has no effort control.
func NearestEffortLevel(c ReasoningCapability, level string) string {
	if !c.SupportsEffort {
		return ""
	}
	if level == "" {
		return ""
	}
	if level == EffortOff || level == EffortNone {
		if c.CanDisable {
			return EffortOff
		}
		// Forced-thinking model: fall to its lowest supported level.
		return firstOr(c.Levels, "")
	}
	// Toggle-only model: every depth means "thinking on".
	if containsLevel(c.Levels, EffortOn) {
		return EffortOn
	}
	if SupportsEffortLevel(c, level) {
		return level
	}
	// Clamp along the universal ladder to the nearest supported level,
	// preferring to round UP: a requested level that a model lacks is
	// satisfied with at least that much thinking (DeepSeek documents
	// medium -> high). Only when nothing above exists does it step down.
	order := []string{EffortMinimal, EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax, EffortUltra}
	idx := indexOf(order, level)
	if idx < 0 {
		return ""
	}
	for d := 1; d < len(order); d++ {
		if idx+d < len(order) && containsLevel(c.Levels, order[idx+d]) {
			return order[idx+d]
		}
		if idx-d >= 0 && containsLevel(c.Levels, order[idx-d]) {
			return order[idx-d]
		}
	}
	return ""
}

func containsLevel(levels []string, l string) bool {
	for _, x := range levels {
		if x == l {
			return true
		}
	}
	return false
}

func firstOr(levels []string, def string) string {
	if len(levels) == 0 {
		return def
	}
	return levels[0]
}

func indexOf(xs []string, x string) int {
	for i, v := range xs {
		if v == x {
			return i
		}
	}
	return -1
}

// ReasoningCapabilityForActive returns the capability of the active model.
func (c *LLMClient) ReasoningCapabilityForActive() ReasoningCapability {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return ReasoningCapabilityFor(c.providerID, c.baseURL, c.model)
}

// ResolveReasoningEffort validates a requested level against the active
// model and stores the nearest supported one ("" when unsupported).
func (c *LLMClient) ResolveReasoningEffort(effort string) string {
	capability := c.ReasoningCapabilityForActive()
	resolved := NearestEffortLevel(capability, effort)
	c.mu.Lock()
	c.reasoningEffort = resolved
	c.mu.Unlock()
	return resolved
}

// SetActiveReasoningEffort sets the reasoning-effort hint sent with LLM
// requests. It is translated per provider family at request time.
func (c *LLMClient) SetActiveReasoningEffort(effort string) {
	c.mu.Lock()
	c.reasoningEffort = effort
	c.mu.Unlock()
}

// ActiveReasoningEffort returns the stored hint ("" when unset).
func (c *LLMClient) ActiveReasoningEffort() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.reasoningEffort
}

func isChineseThinkingFamily(fam string) bool {
	switch fam {
	case "deepseek", "glm", "qwen", "kimi", "minimax", "mimo", "ling", "doubao":
		return true
	}
	return false
}

// SupportsDefaultEffortCap reports whether model belongs to a thinking-enabled
// Chinese/reasoning family (DeepSeek, GLM, Qwen, Kimi, MiniMax, MiMo, Ling,
// Doubao) that benefits from automatic EffortOff on fast turns and EffortLow
// default on regular turns.
func (c *LLMClient) SupportsDefaultEffortCap(model string) bool {
	fam := modelFamily(model)
	if isChineseThinkingFamily(fam) {
		return true
	}
	if c == nil {
		return false
	}
	pid := c.FindProviderForModel(model)
	if pid == "" {
		c.mu.RLock()
		pid = c.providerID
		baseURL := c.baseURL
		c.mu.RUnlock()
		return isChineseThinkingFamily(providerFamily(pid, baseURL, model))
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, p := range c.profiles {
		if p.ID == pid {
			return isChineseThinkingFamily(providerFamily(p.ID, p.BaseURL, model))
		}
	}
	return false
}

// IsDeepSeekOrGLM reports whether the given model (or active client profile)
// belongs to the DeepSeek or GLM family.
func (c *LLMClient) IsDeepSeekOrGLM(model string) bool {
	fam := modelFamily(model)
	if fam == "deepseek" || fam == "glm" {
		return true
	}
	if c == nil {
		return false
	}
	pid := c.FindProviderForModel(model)
	if pid == "" {
		c.mu.RLock()
		pid = c.providerID
		baseURL := c.baseURL
		c.mu.RUnlock()
		pfam := providerFamily(pid, baseURL, model)
		return pfam == "deepseek" || pfam == "glm"
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, p := range c.profiles {
		if p.ID == pid {
			pfam := providerFamily(p.ID, p.BaseURL, model)
			return pfam == "deepseek" || pfam == "glm"
		}
	}
	return false
}

// IsFastModel reports whether model is a fast/non-reasoning tier model.
func IsFastModel(model string) bool {
	m := stripVendorAndTag(model)
	if m == "" {
		return false
	}
	if strings.Contains(m, "reasoner") || strings.Contains(m, "-r1") {
		return false
	}
	if m == "deepseek-chat" || m == "deepseek-coder" {
		return true
	}
	for _, kw := range []string{"flash", "mini", "haiku", "lite", "air", "fast", "nano", "instant", "turbo"} {
		if strings.Contains(m, kw) {
			return true
		}
	}
	return false
}

// IsReasoningModel reports whether model is a dedicated or default-thinking reasoning model.
func IsReasoningModel(model string) bool {
	if IsFastModel(model) {
		return false
	}
	m := stripVendorAndTag(model)
	if m == "" {
		return false
	}
	if strings.Contains(m, "reasoner") || strings.Contains(m, "thinking") || strings.Contains(m, "-r1") {
		return true
	}
	if glmForcedThinking(model) || strings.HasPrefix(m, "glm-5") || strings.HasPrefix(m, "glm-4.7") || strings.HasPrefix(m, "glm-4.6") || strings.HasPrefix(m, "glm-z1") {
		return true
	}
	if strings.HasPrefix(m, "o1") || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4") || strings.HasPrefix(m, "gpt-5") {
		return true
	}
	if strings.Contains(m, "pro") && (strings.HasPrefix(m, "deepseek") || strings.HasPrefix(m, "gemini") || strings.HasPrefix(m, "inadigital") || strings.HasPrefix(m, "mimo") || strings.HasPrefix(m, "kimi")) {
		return true
	}
	if strings.HasPrefix(m, "qwen3") || strings.HasPrefix(m, "qwen-max") || strings.HasPrefix(m, "kimi-k") || strings.HasPrefix(m, "minimax-m") || strings.HasPrefix(m, "doubao-seed") {
		return true
	}
	if strings.HasPrefix(m, "claude-") && (strings.Contains(m, "opus") || strings.Contains(m, "sonnet")) {
		return true
	}
	return false
}

var familyFastCandidates = map[string][]string{
	"deepseek":  {"deepseek-chat", "inadigital-flash", "deepseek-v4-1-flash"},
	"glm":       {"glm-4.5-flash", "glm-4.5-air", "glm-4-flash", "glm-5.3-flash"},
	"anthropic": {"claude-3-5-haiku-20241022", "claude-haiku-4-5"},
	"gemini":    {"gemini-2.5-flash", "gemini-3-flash"},
	"openai":    {"gpt-4o-mini", "gpt-4.1-mini"},
	"qwen":      {"qwen-turbo", "qwen-plus", "qwen3-flash", "qwen3-8-flash"},
	"kimi":      {"kimi-k2-turbo-preview", "moonshot-v1-8k"},
	"minimax":   {"minimax-m3-1-flash", "minimax-m2-7-highspeed"},
	"mimo":      {"mimo-v2-6-flash"},
	"ling":      {"ling-flash-2.0"},
}

// FindFastModelFor resolves a fast-tier model in the same provider/family as
// parentModel, checking configured provider profiles before falling back to
// canonical family defaults.
func (c *LLMClient) FindFastModelFor(parentModel string) string {
	if IsFastModel(parentModel) {
		return parentModel
	}
	if strings.HasPrefix(strings.ToLower(stripVendorAndTag(parentModel)), "inadigital-") {
		return "inadigital-flash"
	}
	fam := modelFamily(parentModel)
	if fam == "openai" && strings.Contains(strings.ToLower(parentModel), "anthropic") {
		fam = "anthropic"
	}

	candidates := familyFastCandidates[fam]
	if c != nil {
		for _, cand := range candidates {
			if c.FindProviderForModel(cand) != "" {
				return cand
			}
		}
		// Check any non-forced-thinking fast model already listed in the same-family profile first.
		c.mu.RLock()
		var forcedFallback string
		for _, p := range c.profiles {
			if !p.Enabled {
				continue
			}
			for _, m := range append(append([]string(nil), p.SelectedModels...), p.AvailableModels...) {
				if modelFamily(m) == fam && IsFastModel(m) {
					if !glmForcedThinking(m) {
						c.mu.RUnlock()
						return m
					}
					if forcedFallback == "" {
						forcedFallback = m
					}
				}
			}
		}
		c.mu.RUnlock()
		if forcedFallback != "" {
			return forcedFallback
		}
	}

	if len(candidates) > 0 && IsReasoningModel(parentModel) {
		if strings.HasPrefix(stripVendorAndTag(parentModel), "inadigital-") {
			return "inadigital-flash"
		}
		if fam == "glm" {
			if glmForcedThinking(parentModel) {
				return "glm-5.3-flash"
			}
			return "glm-4.5-flash"
		}
		return candidates[0]
	}
	if parentModel != "" {
		return parentModel
	}
	return "gpt-4o-mini"
}
