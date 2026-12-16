package llm

import (
	"strconv"
	"strings"
)

// this provider/model/effort combination actually carries on the wire. An
// empty result means nothing is sent (provider default), which is what
// observability needs to distinguish "config was empty" from "config was
// clamped away by the model's capability".
func EffectiveWireEffort(providerID, baseURL, model, effort string) string {
	norm := normalizeReasoningEffort(effort)
	if strings.TrimSpace(norm) == "" {
		return ""
	}
	family := providerFamily(providerID, baseURL, model)
	capb := ReasoningCapabilityForFamily(family, model)
	return NearestEffortLevel(capb, norm)
}

func normalizeReasoningEffort(effort string) string {
	e := strings.ToLower(strings.TrimSpace(effort))
	switch e {
	case "", "none", "false", "0":
		if e == "" {
			return ""
		}
		return "off"
	}
	return e
}

// SetActiveReasoningEffort sets the reasoning-effort hint sent with LLM
// requests ("low"/"medium"/"high"/…). Empty or "off" sends nothing — many
// gateways never stream reasoning deltas unless the request asks for them.

// providerFamily classifies the target endpoint so reasoning requests use the
// provider's native request fields instead of a one-size-fits-all
// `reasoning_effort`, which most compatible gateways silently ignore.
func providerFamily(providerID, baseURL, model string) string {
	// Explicit multi-vendor aliases always route to their underlying dialect
	// regardless of which gateway or profile name serves them.
	mNorm := stripVendorAndTag(model)
	switch {
	case strings.HasPrefix(mNorm, "inadigital-flash"):
		return "deepseek"
	case strings.HasPrefix(mNorm, "inadigital-pro"):
		return "qwen"
	}

	host := strings.ToLower(baseURL)
	pid := strings.ToLower(providerID)
	fam := "openai"
	switch {
	case pid == "openrouter" || strings.Contains(host, "openrouter.ai"):
		fam = "openrouter"
	case pid == "anthropic" || strings.Contains(host, "anthropic.com"):
		fam = "anthropic"
	case pid == "zhipu" || pid == "glm" || pid == "zai" || pid == "z-ai" || pid == "z.ai" || strings.Contains(host, "bigmodel.cn") || strings.Contains(host, ".z.ai"):
		fam = "glm"
	case pid == "deepseek" || strings.Contains(host, "deepseek.com"):
		fam = "deepseek"
	case pid == "qwen" || pid == "dashscope" || strings.Contains(host, "dashscope") || strings.Contains(host, "aliyuncs.com"):
		fam = "qwen"
	case pid == "gemini" || strings.Contains(host, "googleapis.com"):
		fam = "gemini"
	case pid == "mistral" || strings.Contains(host, "mistral.ai"):
		fam = "mistral"
	case pid == "moonshot" || strings.Contains(host, "moonshot."):
		fam = "kimi"
	case strings.Contains(host, "volces.com"):
		fam = "doubao"
	case strings.Contains(host, "xiaomi"):
		fam = "mimo"
	}
	// Aggregators (and provider IDs we do not know) serve many vendors'
	// models through one URL; infer the family from the model name there.
	if fam == "openai" {
		fam = modelFamily(model)
	}
	return fam
}

// stripVendorAndTag normalizes a model ID by lowercasing and removing any
// leading "vendor/" prefix and trailing ":tag" suffix (e.g. "z-ai/glm-5.3:free" -> "glm-5.3").
func stripVendorAndTag(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	if i := strings.Index(m, ":"); i >= 0 {
		m = m[:i]
	}
	return m
}

// modelFamily infers the request dialect from a model name. It is the single
// source of truth for name-based routing: both the request path and the
// capability registry resolve families through providerFamily, so they can
// never disagree (a Claude model behind an aggregator used to be treated as
// generic OpenAI and got a reasoning_effort that Anthropic ignores).
func modelFamily(model string) string {
	m := stripVendorAndTag(model)
	switch {
	case strings.HasPrefix(m, "glm-"):
		return "glm"
	case strings.HasPrefix(m, "deepseek-") || strings.HasPrefix(m, "inadigital-flash"):
		return "deepseek"
	case strings.HasPrefix(m, "qwen") || strings.HasPrefix(m, "inadigital-pro"):
		return "qwen"
	case strings.HasPrefix(m, "claude-"):
		return "anthropic"
	case strings.HasPrefix(m, "gemini-"):
		return "gemini"
	case strings.HasPrefix(m, "kimi-") || strings.HasPrefix(m, "moonshot"):
		return "kimi"
	case strings.HasPrefix(m, "minimax-"):
		return "minimax"
	case strings.HasPrefix(m, "grok-"):
		return "grok"
	case strings.HasPrefix(m, "mimo-"):
		return "mimo"
	case strings.HasPrefix(m, "ling-"):
		return "ling"
	case strings.HasPrefix(m, "doubao-"):
		return "doubao"
	case strings.HasPrefix(m, "mistral-"):
		return "mistral"
	}
	return "openai"
}

// glmForcedThinking reports whether the GLM model always thinks and cannot
// be switched off (Z.AI docs: GLM-5.3+ including GLM-5.3, GLM-5.3-Flash*, GLM-5.4, etc.).
func glmForcedThinking(model string) bool {
	m := stripVendorAndTag(model)
	if !strings.HasPrefix(m, "glm-") {
		return false
	}
	rest := strings.TrimPrefix(m, "glm-")
	// Extract leading major[.minor] version numbers.
	end := 0
	for end < len(rest) && ((rest[end] >= '0' && rest[end] <= '9') || rest[end] == '.') {
		end++
	}
	if end == 0 {
		return false
	}
	ver := strings.TrimRight(rest[:end], ".")
	parts := strings.SplitN(ver, ".", 3)
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	minor := 0
	if len(parts) > 1 && parts[1] != "" {
		if minVal, err := strconv.Atoi(parts[1]); err == nil {
			minor = minVal
		}
	}
	return major > 5 || (major == 5 && minor >= 3)
}

// reasoningParamKeys lists every request field applyReasoningParams may
// inject, so a rejected request can be retried without them.
var reasoningParamKeys = []string{"reasoning_effort", "reasoning", "thinking", "enable_thinking", "thinking_budget", "output_config", "chat_template_kwargs"}

// applyReasoningParams writes the provider-native reasoning/thinking fields
// into reqBody for effort and reports whether anything was injected. The
// level is first clamped to what the model supports, so a stored "max" on a
// model that tops out at "high" sends "high" rather than being dropped.
//
// Field dialects (provider docs + vendor preset tables; the level set per
// model lives in reasoning_capability.go):
//   - GLM:          thinking.type + reasoning_effort (low|medium|high)
//   - DeepSeek:     thinking.type + reasoning_effort (low|high|max)
//   - Doubao:       thinking.type + reasoning_effort (low|high)
//   - Qwen:         enable_thinking + thinking_budget
//   - MiMo:         thinking.type (on/off only)
//   - Ling:         chat_template_kwargs.enable_thinking (on/off only)
//   - Kimi:         chat_template_kwargs.thinking (on/off) + temperature
//   - Anthropic:    thinking {type, budget_tokens} on the OpenAI-compat endpoint
//   - OpenRouter:   reasoning.effort
//   - OpenAI/Gemini/Grok/MiniMax/Mistral: reasoning_effort ("none" = off on Mistral)
func applyReasoningParams(reqBody map[string]interface{}, family, model, effort string) bool {
	if strings.TrimSpace(effort) == "" {
		return false // unset means "provider default": send nothing
	}
	capb := ReasoningCapabilityForFamily(family, model)
	level := NearestEffortLevel(capb, effort)
	if level == "" {
		return false
	}
	enabled := level != "off"
	thinking := func(t string) map[string]interface{} {
		return map[string]interface{}{"type": t}
	}
	switch family {
	case "glm":
		if !enabled {
			if glmForcedThinking(model) {
				return false
			}
			reqBody["thinking"] = thinking("disabled")
			return true
		}
		reqBody["thinking"] = thinking("enabled")
		reqBody["reasoning_effort"] = level
		return true
	case "deepseek", "doubao":
		if !enabled {
			reqBody["thinking"] = thinking("disabled")
			return true
		}
		reqBody["thinking"] = thinking("enabled")
		reqBody["reasoning_effort"] = level
		return true
	case "mimo":
		if enabled {
			reqBody["thinking"] = thinking("enabled")
		} else {
			reqBody["thinking"] = thinking("disabled")
		}
		return true
	case "ling":
		reqBody["chat_template_kwargs"] = map[string]interface{}{"enable_thinking": enabled}
		return true
	case "kimi":
		reqBody["chat_template_kwargs"] = map[string]interface{}{"thinking": enabled}
		// Vendor preset: non-thinking runs at 0.6, thinking runs at 1.0. An
		// explicit temperature already on the request always wins.
		if _, ok := reqBody["temperature"]; !ok {
			if enabled {
				reqBody["temperature"] = 1.0
			} else {
				reqBody["temperature"] = 0.6
			}
		}
		return true
	case "mistral":
		if !enabled {
			reqBody["reasoning_effort"] = "none"
			return true
		}
		reqBody["reasoning_effort"] = level
		return true
	case "qwen":
		reqBody["enable_thinking"] = enabled
		if enabled {
			budget := 1024
			switch level {
			case "high":
				budget = 8192
			case "medium":
				budget = 4096
			}
			reqBody["thinking_budget"] = budget
		}
		return true
	case "anthropic":
		if !enabled {
			return false
		}
		// OpenAI-compat endpoint: budget_tokens must stay below max_tokens.
		budget := 1024
		switch level {
		case "medium":
			budget = 4096
		case "high":
			budget = 16384
		case "max":
			budget = 32768
		}
		reqBody["thinking"] = map[string]interface{}{"type": "enabled", "budget_tokens": budget}
		if mt, ok := reqBody["max_tokens"].(int); !ok || mt <= budget {
			reqBody["max_tokens"] = budget + 8192
		}
		return true
	case "openrouter":
		if !enabled {
			if !capb.CanDisable {
				reqBody["reasoning"] = map[string]interface{}{"effort": firstOr(capb.Levels, EffortLow)}
				return true
			}
			reqBody["reasoning"] = map[string]interface{}{"enabled": false}
			return true
		}
		reqBody["reasoning"] = map[string]interface{}{"effort": level}
		return true
	default: // openai, gemini, grok, minimax, unknown gateways
		if !enabled {
			return false
		}
		reqBody["reasoning_effort"] = level
		return true
	}
}

// supportsReasoningContentField reports whether the provider/model dialect
// accepts (or requires) `reasoning_content` on assistant messages in tool loops.
func supportsReasoningContentField(family, model string) bool {
	eff := family
	if eff == "openrouter" {
		eff = modelFamily(model)
	}
	switch eff {
	case "deepseek", "glm", "doubao", "kimi", "minimax", "mimo", "ling", "qwen":
		return true
	}
	return false
}

// isDeepSeekThinkingActive reports whether the request targets a DeepSeek model
// with thinking active (either deepseek-reasoner / r1 or thinking.type == "enabled").
func isDeepSeekThinkingActive(family, model string, reqBody map[string]interface{}) bool {
	eff := family
	if eff == "openrouter" {
		eff = modelFamily(model)
	}
	if eff != "deepseek" {
		return false
	}
	m := stripVendorAndTag(model)
	if strings.Contains(m, "reasoner") || strings.Contains(m, "-r1") {
		return true
	}
	if th, ok := reqBody["thinking"].(map[string]interface{}); ok {
		if t, _ := th["type"].(string); t == "enabled" {
			return true
		}
	}
	if r, ok := reqBody["reasoning"].(map[string]interface{}); ok {
		if effStr, _ := r["effort"].(string); effStr != "" {
			return true
		}
	}
	return false
}

// isVolatileRuntimeMessage reports whether a user message is injected runtime
// context (a trailing <system-reminder> block) rather than a genuine user turn.
//
// The agent re-injects this reminder on every tool-loop step to keep the cached
// prefix warm, so it must never be treated as a turn boundary when deciding
// which assistant tool-call messages still belong to the in-flight loop.
// Treating it as a boundary would demote the active loop to a "completed turn"
// and strip the reasoning_content DeepSeek/GLM require on tool-call messages,
// which the provider answers with HTTP 400.
func isVolatileRuntimeMessage(m LLMMessage) bool {
	if m.Role != RoleUser {
		return false
	}
	s, ok := m.Content.(string)
	if !ok {
		return false
	}
	t := strings.TrimSpace(s)
	return strings.HasPrefix(t, "<system-reminder>") && strings.HasSuffix(t, "</system-reminder>")
}

// sanitizeMessagesReasoningContent ensures `reasoning_content` is preserved on
// assistant tool-call messages during active tool loops for DeepSeek/GLM/etc.,
// backfilled with a non-empty placeholder on DeepSeek thinking tool-loops if
// missing (preventing HTTP 400), and stripped for strict OpenAI/Anthropic/Gemini/Mistral
// endpoints and completed prior turns.
func sanitizeMessagesReasoningContent(family, model string, reqBody map[string]interface{}, messages []LLMMessage) []LLMMessage {
	if len(messages) == 0 {
		return messages
	}
	supports := supportsReasoningContentField(family, model)
	dsThinking := isDeepSeekThinkingActive(family, model, reqBody)

	// Find the last *genuine* user turn. Volatile runtime reminders are skipped
	// so an in-flight tool loop is not mistaken for a completed prior turn.
	lastUserIdx := -1
	for i, m := range messages {
		if m.Role == RoleUser && !isVolatileRuntimeMessage(m) {
			lastUserIdx = i
		}
	}

	out := make([]LLMMessage, len(messages))
	copy(out, messages)
	for i := range out {
		m := &out[i]
		if !supports {
			m.ReasoningContent = ""
			continue
		}
		if m.Role != RoleAssistant || len(m.ToolCalls) == 0 || i <= lastUserIdx {
			m.ReasoningContent = ""
			continue
		}
		if m.ReasoningContent == "" && dsThinking {
			m.ReasoningContent = " "
		}
	}
	return out
}
