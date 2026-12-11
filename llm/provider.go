package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"

	DefaultStreamIdleTimeout = 180 * time.Second
)

// StreamIdleTimeout returns the idle timeout for streaming SSE chunks and prefill.
// Defaults to 180s (3 minutes) to accommodate deep reasoning and heavy prefill workloads,
// overridable via RAKIT_STREAM_IDLE_TIMEOUT or LLM_STREAM_TIMEOUT.
func StreamIdleTimeout() time.Duration {
	for _, envKey := range []string{"RAKIT_STREAM_IDLE_TIMEOUT", "LLM_STREAM_TIMEOUT"} {
		if v := os.Getenv(envKey); v != "" {
			if d, err := time.ParseDuration(v); err == nil && d > 0 {
				return d
			}
			if sec, err := strconv.Atoi(v); err == nil && sec > 0 {
				return time.Duration(sec) * time.Second
			}
		}
	}
	return DefaultStreamIdleTimeout
}

type contextKey string

const (
	sessionIDContextKey       contextKey = "session_id"
	reasoningEffortContextKey contextKey = "reasoning_effort_override"
)

// WithReasoningEffortOverride returns a copy of ctx with a per-request reasoning effort override.
func WithReasoningEffortOverride(ctx context.Context, effort string) context.Context {
	if strings.TrimSpace(effort) == "" {
		return ctx
	}
	return context.WithValue(ctx, reasoningEffortContextKey, effort)
}

// ReasoningEffortOverrideFrom extracts the per-request reasoning effort override from ctx.
func ReasoningEffortOverrideFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(reasoningEffortContextKey).(string); ok {
		return v
	}
	return ""
}

// WithSessionID returns a copy of parent ctx with the agent session ID attached.
func WithSessionID(ctx context.Context, sessionID string) context.Context {
	if sessionID == "" {
		return ctx
	}
	return context.WithValue(ctx, sessionIDContextKey, sessionID)
}

// SessionIDFrom extracts the agent session ID from ctx, or empty string if not present.
func SessionIDFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(sessionIDContextKey).(string); ok {
		return v
	}
	return ""
}

// ErrStreamIdleTimeout indicates that the LLM streaming connection went silent
// without any chunk arriving within the idle timeout window.
type ErrStreamIdleTimeout struct {
	Timeout time.Duration
}

func (e *ErrStreamIdleTimeout) Error() string {
	return fmt.Sprintf("stream idle timeout: no data received from model provider for %s", e.Timeout)
}

// ErrProviderModeration reports a provider-side refusal: the request reached
// the provider and was rejected by its content filter / safety system. This is
// a policy outcome, not a client bug, a transport failure, or a parsing
// problem, so callers must not retry it and must not report it as such.
type ErrProviderModeration struct {
	Code    string // provider-specific error code, e.g. "1301"
	Message string
}

func (e *ErrProviderModeration) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("provider rejected the request (content filter, code %s): %s", e.Code, e.Message)
	}
	return fmt.Sprintf("provider rejected the request (content filter): %s", e.Message)
}

// moderationErrorSignatures are substrings that identify content-filter
// refusals. Providers share no error-code space, so the human-readable message
// is matched too. Keep these specific: a broad word like "invalid" would
// misclassify genuine request bugs as policy refusals.
var moderationErrorSignatures = []string{
	"inappropriate content",
	"content filter",
	"content_filter",
	"content policy",
	"sensitive content",
	"safety system",
	"moderation",
	"flagged",
}

// knownModerationCodes maps provider-specific codes that mean "blocked by the
// safety system". Z.AI/GLM uses 1301 for sensitive output.
var knownModerationCodes = map[string]bool{
	"1301": true, // Z.AI / GLM: output flagged as sensitive
	"1302": true, // Z.AI / GLM: input flagged as sensitive
}

// classifyProviderError turns a provider error payload into a typed error,
// separating policy refusals from generic provider failures so the UI can show
// an actionable message instead of a misleading parse error.
func classifyProviderError(message, code string) error {
	message = strings.TrimSpace(message)
	code = strings.TrimSpace(code)
	if knownModerationCodes[code] {
		return &ErrProviderModeration{Code: code, Message: message}
	}
	lower := strings.ToLower(message)
	for _, sig := range moderationErrorSignatures {
		if strings.Contains(lower, sig) {
			return &ErrProviderModeration{Code: code, Message: message}
		}
	}
	if code != "" {
		return fmt.Errorf("provider error (code %s): %s", code, message)
	}
	return fmt.Errorf("provider error: %s", message)
}

// normalizeErrCode flattens a provider error code that may arrive as a string,
// a JSON number, or be absent.
func normalizeErrCode(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatInt(int64(t), 10)
	case json.Number:
		return t.String()
	case nil:
		return ""
	default:
		return fmt.Sprint(t)
	}
}

type LLMMessage struct {
	Role             Role        `json:"role"`
	Content          interface{} `json:"content"`
	ReasoningContent string      `json:"reasoning_content,omitempty"`
	Name             string      `json:"name,omitempty"`
	ToolCallID       string      `json:"tool_call_id,omitempty"`
	ToolCalls        []ToolCall  `json:"tool_calls,omitempty"`
}

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

type ToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ToolDefinition struct {
	Type     string       `json:"type"`
	Function FunctionSpec `json:"function"`
}

type FunctionSpec struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Parameters  map[string]interface{} `json:"parameters"`
}

// MCPTool is a tool discovered from an MCP server, registered into the tool
// registry under its full "server/tool" name.
type MCPTool struct {
	ServerName  string                 `json:"server_name"`
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	InputSchema map[string]interface{} `json:"input_schema"`
	Title       string                 `json:"title,omitempty"`
	ReadOnly    bool                   `json:"read_only,omitempty"`
	Destructive bool                   `json:"destructive,omitempty"`
}

type PromptTokensDetails struct {
	CachedTokens int `json:"cached_tokens,omitempty"`
}

type TokenStats struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	CachedTokens     int `json:"cached_tokens"`
	// PromptCacheHitTokens / PromptCacheMissTokens: DeepSeek's context-cache
	// accounting (hit+miss == prompt). Anthropic-style providers only set
	// CachedTokens; DeepSeek providers leave it 0.
	PromptCacheHitTokens  int `json:"prompt_cache_hit_tokens"`
	PromptCacheMissTokens int `json:"prompt_cache_miss_tokens"`
	// CacheReadTokens / CacheWriteTokens: Anthropic native accounting.
	CacheReadTokens  int `json:"cache_read_input_tokens,omitempty"`
	CacheWriteTokens int `json:"cache_creation_input_tokens,omitempty"`
	// PromptTokensDetails carries OpenAI's nested cached-token count.
	PromptTokensDetails PromptTokensDetails `json:"prompt_tokens_details,omitempty"`
	TotalTokens         int                 `json:"total_tokens"`
}

// Normalize folds the provider-specific cached-token fields into CachedTokens
// and ensures PromptTokens accurately reflects total prompt volume (uncached + cached)
// so hit rates and context limits are calculated correctly without exceeding 100%.
func (t *TokenStats) Normalize() {
	if t.PromptCacheHitTokens > 0 {
		t.CachedTokens = t.PromptCacheHitTokens
	} else if t.PromptTokensDetails.CachedTokens > 0 {
		t.CachedTokens = t.PromptTokensDetails.CachedTokens
	} else if t.CacheReadTokens > 0 {
		t.CachedTokens = t.CacheReadTokens
	}

	// For Anthropic / Agnes AI / OpenRouter Claude endpoints, input_tokens (PromptTokens)
	// represents only the uncached tokens and excludes cache_read_input_tokens.
	// We normalize PromptTokens to include the cached tokens so PromptTokens represents
	// the full prompt size.
	if t.CacheReadTokens > 0 {
		t.PromptTokens += t.CacheReadTokens
	} else if t.CachedTokens > t.PromptTokens {
		// Safeguard: total prompt tokens cannot be less than cached read tokens
		t.PromptTokens += t.CachedTokens
	}

	if t.TotalTokens == 0 && (t.PromptTokens > 0 || t.CompletionTokens > 0) {
		t.TotalTokens = t.PromptTokens + t.CompletionTokens
	} else if t.TotalTokens < t.PromptTokens+t.CompletionTokens {
		t.TotalTokens = t.PromptTokens + t.CompletionTokens
	}
}

type LLMResponse struct {
	Content      string     `json:"content"`
	Reasoning    string     `json:"reasoning,omitempty"`
	ToolCalls    []ToolCall `json:"tool_calls,omitempty"`
	FinishReason string     `json:"finish_reason"`
	TokenUsage   TokenStats `json:"token_usage"`
}

type ProviderConfig struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	BaseURL      string `json:"base_url"`
	EnvKey       string `json:"env_key"`
	DefaultModel string `json:"default_model"`
	RequiresKey  bool   `json:"requires_key"`
}

// IsLocalBaseURL reports whether the endpoint is a local or private/LAN inference
// server that legitimately needs no API key (localhost, loopback, unix socket,
// RFC1918 private IPs, link-local, or .local mDNS).
func IsLocalBaseURL(baseURL string) bool {
	u := strings.ToLower(strings.TrimSpace(baseURL))
	if u == "" {
		return false
	}
	if strings.HasPrefix(u, "unix://") {
		return true
	}
	parsed, err := url.Parse(u)
	if err != nil {
		return strings.Contains(u, "localhost") || strings.Contains(u, "127.0.0.1") || strings.Contains(u, "[::1]")
	}
	host := parsed.Hostname()
	if host == "" {
		return false
	}
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	return false
}

// AllowsEmptyAPIKey reports whether providerID/baseURL is allowed to send
// requests without an API key (local/LAN servers, keyless built-in providers,
// or user-added custom providers with an explicit BaseURL).
func AllowsEmptyAPIKey(providerID, baseURL string) bool {
	if IsLocalBaseURL(baseURL) {
		return true
	}
	if sp, ok := SupportedProviders[providerID]; ok {
		return !sp.RequiresKey
	}
	return strings.TrimSpace(baseURL) != ""
}

type ProviderProfile struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	APIType         string   `json:"api_type,omitempty"` // "openai" (default) or "anthropic"
	APIKey          string   `json:"api_key"`
	BaseURL         string   `json:"base_url"`
	Enabled         bool     `json:"enabled"`
	AvailableModels []string `json:"available_models"`
	SelectedModels  []string `json:"selected_models"`
}

var SupportedProviders = map[string]ProviderConfig{
	"openai": {
		ID:           "openai",
		Name:         "OpenAI",
		BaseURL:      "https://api.openai.com/v1",
		EnvKey:       "OPENAI_API_KEY",
		DefaultModel: "gpt-4o",
		RequiresKey:  true,
	},
	"deepseek": {
		ID:           "deepseek",
		Name:         "DeepSeek",
		BaseURL:      "https://api.deepseek.com/v1",
		EnvKey:       "DEEPSEEK_API_KEY",
		DefaultModel: "deepseek-chat",
		RequiresKey:  true,
	},
	"gemini": {
		ID:           "gemini",
		Name:         "Gemini",
		BaseURL:      "https://generativelanguage.googleapis.com/v1beta/openai",
		EnvKey:       "GEMINI_API_KEY",
		DefaultModel: "gemini-2.0-flash",
		RequiresKey:  true,
	},
	"anthropic": {
		ID:           "anthropic",
		Name:         "Anthropic",
		BaseURL:      "https://api.anthropic.com/v1",
		EnvKey:       "ANTHROPIC_API_KEY",
		DefaultModel: "claude-3-5-sonnet-latest",
		RequiresKey:  true,
	},
	"ollama": {
		ID:           "ollama",
		Name:         "Ollama (Local)",
		BaseURL:      "http://localhost:11434/v1",
		EnvKey:       "OLLAMA_API_KEY",
		DefaultModel: "llama3.1:8b",
		RequiresKey:  false,
	},
	"groq": {
		ID:           "groq",
		Name:         "Groq",
		BaseURL:      "https://api.groq.com/openai/v1",
		EnvKey:       "GROQ_API_KEY",
		DefaultModel: "llama-3.3-70b-versatile",
		RequiresKey:  true,
	},
	"openrouter": {
		ID:           "openrouter",
		Name:         "OpenRouter",
		BaseURL:      "https://openrouter.ai/api/v1",
		EnvKey:       "OPENROUTER_API_KEY",
		DefaultModel: "openai/gpt-4o",
		RequiresKey:  true,
	},
	"mistral": {
		ID:           "mistral",
		Name:         "Mistral",
		BaseURL:      "https://api.mistral.ai/v1",
		EnvKey:       "MISTRAL_API_KEY",
		DefaultModel: "mistral-large-latest",
		RequiresKey:  true,
	},
	"zhipu": {
		ID:           "zhipu",
		Name:         "Zhipu GLM",
		BaseURL:      "https://open.bigmodel.cn/api/paas/v4",
		EnvKey:       "ZHIPU_API_KEY",
		DefaultModel: "glm-4.6",
		RequiresKey:  true,
	},
	"glm": {
		ID:           "glm",
		Name:         "GLM (Zhipu)",
		BaseURL:      "https://open.bigmodel.cn/api/paas/v4",
		EnvKey:       "GLM_API_KEY",
		DefaultModel: "glm-4.6",
		RequiresKey:  true,
	},
}

type Profile struct {
	ProviderID string `json:"provider_id"`
	APIKey     string `json:"api_key"`
	BaseURL    string `json:"base_url"`
	Model      string `json:"model"`
}

type LLMClient struct {
	mu              sync.RWMutex
	providerID      string
	apiKey          string
	baseURL         string
	model           string
	reasoningEffort string
	httpClient      *http.Client
	profilePath     string
	providersPath   string
	profiles        []ProviderProfile
}

func NewLLMClient(dataDir string) *LLMClient {
	c := &LLMClient{
		providerID: "openai",
		baseURL:    SupportedProviders["openai"].BaseURL,
		model:      SupportedProviders["openai"].DefaultModel,
		httpClient: &http.Client{
			// Streaming SSE connections stay bounded by ResponseHeaderTimeout and context
			// cancellation. A hard client-level timeout forcibly cuts off long reasoning/thinking streams.
			Timeout: 0,
			Transport: &http.Transport{
				Proxy: http.ProxyFromEnvironment,
				DialContext: (&net.Dialer{
					Timeout:   15 * time.Second,
					KeepAlive: 30 * time.Second,
				}).DialContext,
				ForceAttemptHTTP2:   true,
				MaxIdleConns:        100,
				IdleConnTimeout:     90 * time.Second,
				TLSHandshakeTimeout: 10 * time.Second,
				// Slow reasoning gateways can take >30s to send response
				// headers; streaming calls stay bounded by the idle timer.
				ResponseHeaderTimeout: 180 * time.Second,
			},
		},
		profilePath:   filepath.Join(dataDir, "profiles.json"),
		providersPath: filepath.Join(dataDir, "providers_config.json"),
		profiles:      make([]ProviderProfile, 0),
	}
	c.loadProfiles()
	return c
}

// matchActiveProfile finds the profile that a persisted active-profile record
// points at. The ID is authoritative; the base URL is the fallback for records
// written before IDs were stable. Returns nil when neither matches, so the
// caller can fall back to its default selection.
func matchActiveProfile(list []ProviderProfile, providerID, baseURL string) *ProviderProfile {
	if providerID != "" {
		for i := range list {
			if list[i].ID == providerID {
				return &list[i]
			}
		}
	}
	if normURL := normalizeBaseURL(baseURL); normURL != "" {
		for i := range list {
			if normalizeBaseURL(list[i].BaseURL) == normURL {
				return &list[i]
			}
		}
	}
	return nil
}

// profileListsModel reports whether models contains model, either bare or as
// "profileID/model".
func profileListsModel(models []string, profileID, model string) bool {
	for _, m := range models {
		if strings.EqualFold(m, model) || strings.EqualFold(profileID+"/"+m, model) {
			return true
		}
	}
	return false
}

// sanitizeProfiles drops from each profile's SelectedModels any model that
// the profile's own catalog does not list while another profile's catalog
// does. Such entries are stale cross-provider bindings (a GLM model picked
// while an Anthropic profile was active) that route requests to the wrong
// gateway with the wrong key. Models no catalog knows are kept (custom names).
func sanitizeProfiles(list []ProviderProfile) []ProviderProfile {
	owners := make(map[string][]string)
	for _, p := range list {
		for _, m := range p.AvailableModels {
			k := strings.ToLower(m)
			owners[k] = append(owners[k], p.ID)
		}
	}
	for i := range list {
		p := &list[i]
		if len(p.AvailableModels) == 0 {
			continue
		}
		kept := p.SelectedModels[:0]
		for _, m := range p.SelectedModels {
			if profileListsModel(p.AvailableModels, p.ID, m) || len(owners[strings.ToLower(m)]) == 0 {
				kept = append(kept, m)
				continue
			}
			log.Printf("[llm] dropping stale model %q from profile %q (%s): served by %v",
				m, p.ID, p.Name, owners[strings.ToLower(m)])
		}
		p.SelectedModels = kept
	}
	return list
}

func (c *LLMClient) loadProfiles() {
	c.mu.Lock()
	defer c.mu.Unlock()

	data, err := os.ReadFile(c.providersPath)
	if err == nil {
		var list []ProviderProfile
		if json.Unmarshal(data, &list) == nil {
			c.profiles = sanitizeProfiles(list)
			// Restore the last explicitly chosen provider/model first.
			//
			// profiles.json was written on every model switch but never read
			// back: startup always fell through to the first enabled profile.
			// That is why a model change looked like it had not persisted even
			// though the file on disk was correct.
			if active, aerr := os.ReadFile(c.profilePath); aerr == nil {
				var p Profile
				if json.Unmarshal(active, &p) == nil {
					if best := matchActiveProfile(list, p.ProviderID, p.BaseURL); best != nil {
						c.providerID = best.ID
						c.apiKey = best.APIKey
						if c.apiKey == "" {
							c.apiKey = p.APIKey
						}
						c.baseURL = best.BaseURL
						if c.baseURL == "" {
							c.baseURL = p.BaseURL
						}
						switch {
						case p.Model != "":
							c.model = p.Model
						case len(best.SelectedModels) > 0:
							c.model = best.SelectedModels[0]
						}
						return
					}
				}
			}
			for _, p := range list {
				if p.Enabled && len(p.SelectedModels) > 0 {
					c.providerID = p.ID
					c.apiKey = p.APIKey
					c.baseURL = p.BaseURL
					c.model = p.SelectedModels[0]
					return
				}
			}
			return
		}
	}

	// No default fallback profiles; all profiles are custom user-managed providers
	c.profiles = make([]ProviderProfile, 0)
}

func (c *LLMClient) GetProviderProfiles() []ProviderProfile {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.profiles
}

func (c *LLMClient) SaveProviderProfiles(profiles []ProviderProfile) error {
	c.mu.Lock()
	c.profiles = profiles

	for _, p := range profiles {
		if p.Enabled && len(p.SelectedModels) > 0 {
			c.providerID = p.ID
			c.apiKey = p.APIKey
			c.baseURL = p.BaseURL
			c.model = p.SelectedModels[0]
			break
		}
	}
	c.mu.Unlock()

	_ = os.MkdirAll(filepath.Dir(c.providersPath), 0755)
	data, err := json.MarshalIndent(profiles, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(c.providersPath, data, 0644)
}

func (c *LLMClient) DeleteProviderProfile(id string) error {
	c.mu.Lock()
	filtered := make([]ProviderProfile, 0, len(c.profiles))
	for _, p := range c.profiles {
		if p.ID != id {
			filtered = append(filtered, p)
		}
	}
	c.profiles = filtered

	// If the active provider was deleted, reset active client to the first enabled profile
	if c.providerID == id {
		c.providerID = ""
		c.apiKey = ""
		c.baseURL = ""
		c.model = ""
		for _, p := range filtered {
			if p.Enabled && len(p.SelectedModels) > 0 {
				c.providerID = p.ID
				c.apiKey = p.APIKey
				c.baseURL = p.BaseURL
				c.model = p.SelectedModels[0]
				break
			}
		}
	}
	c.mu.Unlock()

	_ = os.MkdirAll(filepath.Dir(c.providersPath), 0755)
	data, err := json.MarshalIndent(filtered, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(c.providersPath, data, 0644)
}

// normalizeBaseURL canonicalizes a base URL for identity matching.
func normalizeBaseURL(u string) string {
	u = strings.ToLower(strings.TrimSpace(u))
	u = strings.TrimRight(u, "/")
	if strings.HasSuffix(u, "/v1") {
		u = strings.TrimSuffix(u, "/v1")
	}
	return u
}

// SyncProviderProfiles merges externally-managed provider configs (the
// frontend localStorage list) into the persisted profile list without
// clobbering profiles configured through the settings UI. Incoming profiles
// are matched to existing ones by ID first, then by base URL; matched
// profiles keep their existing ID. Empty incoming fields never overwrite
// populated stored ones (e.g. a key set via settings is not wiped by a
// keyless frontend entry). Returns the merged list.
func (c *LLMClient) SyncProviderProfiles(incoming []ProviderProfile) ([]ProviderProfile, error) {
	c.mu.Lock()

	merged := make([]ProviderProfile, len(c.profiles))
	copy(merged, c.profiles)

	byID := make(map[string]int, len(merged))
	byURL := make(map[string]int, len(merged))
	for i, p := range merged {
		if p.ID != "" {
			byID[p.ID] = i
		}
		if u := normalizeBaseURL(p.BaseURL); u != "" {
			byURL[u] = i
		}
	}

	activeAdjusted := false
	for _, in := range incoming {
		if in.ID == "" && normalizeBaseURL(in.BaseURL) == "" {
			continue
		}
		idx, ok := byID[in.ID]
		if !ok {
			idx, ok = byURL[normalizeBaseURL(in.BaseURL)]
		}
		if !ok {
			np := in
			merged = append(merged, np)
			idx = len(merged) - 1
			if np.ID != "" {
				byID[np.ID] = idx
			}
			if u := normalizeBaseURL(np.BaseURL); u != "" {
				byURL[u] = idx
			}
			continue
		}

		p := &merged[idx]
		if in.Name != "" {
			p.Name = in.Name
		}
		if in.APIType != "" {
			p.APIType = in.APIType
		}
		if in.APIKey != "" {
			p.APIKey = in.APIKey
		}
		if in.BaseURL != "" {
			p.BaseURL = in.BaseURL
		}
		p.Enabled = in.Enabled || p.Enabled
		if len(in.AvailableModels) > 0 {
			p.AvailableModels = in.AvailableModels
		}
		if in.SelectedModels != nil {
			p.SelectedModels = in.SelectedModels
		}
		if c.providerID == p.ID {
			// Keep the active client view consistent with the merged profile.
			c.apiKey = p.APIKey
			c.baseURL = p.BaseURL
			activeAdjusted = true
		}
	}

	data, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	_ = os.MkdirAll(filepath.Dir(c.providersPath), 0755)
	err = os.WriteFile(c.providersPath, data, 0644)
	// Adopt the merged list in memory too — the active client view was already
	// refreshed above for the profile currently in use.
	c.profiles = merged
	// Heal a keyless active profile (e.g. the pre-config default) by adopting
	// the first enabled profile that has a key and models — same policy as
	// loadProfiles — so a stale default never sends keyless requests.
	if c.apiKey == "" && !AllowsEmptyAPIKey(c.providerID, c.baseURL) {
		for _, p := range merged {
			if p.Enabled && p.APIKey != "" && len(p.SelectedModels) > 0 {
				c.providerID = p.ID
				c.apiKey = p.APIKey
				c.baseURL = p.BaseURL
				c.model = p.SelectedModels[0]
				activeAdjusted = true
				break
			}
		}
	}
	out := make([]ProviderProfile, len(merged))
	copy(out, merged)
	c.mu.Unlock()

	if activeAdjusted {
		c.mu.Lock()
		_ = c.saveActiveProfileLocked()
		c.mu.Unlock()
	}
	return out, err
}

// SetProviderEnabled toggles a provider profile's enabled state and persists it.
func (c *LLMClient) SetProviderEnabled(id string, enabled bool) (ProviderProfile, error) {
	c.mu.Lock()
	var updated ProviderProfile
	found := false
	for i := range c.profiles {
		if c.profiles[i].ID == id {
			c.profiles[i].Enabled = enabled
			updated = c.profiles[i]
			found = true
			break
		}
	}
	if !found {
		c.mu.Unlock()
		return ProviderProfile{}, fmt.Errorf("provider %q not found", id)
	}
	profilesCopy := make([]ProviderProfile, len(c.profiles))
	copy(profilesCopy, c.profiles)
	c.mu.Unlock()
	if err := c.SaveProviderProfiles(profilesCopy); err != nil {
		return updated, err
	}
	return updated, nil
}

// UpsertProviderProfile adds or replaces a provider profile by ID and persists it.
func (c *LLMClient) UpsertProviderProfile(prof ProviderProfile) ([]ProviderProfile, error) {
	c.mu.Lock()
	replaced := false
	for i := range c.profiles {
		if c.profiles[i].ID == prof.ID {
			c.profiles[i] = prof
			replaced = true
			break
		}
	}
	if !replaced {
		c.profiles = append(c.profiles, prof)
	}
	profilesCopy := make([]ProviderProfile, len(c.profiles))
	copy(profilesCopy, c.profiles)
	c.mu.Unlock()
	if err := c.SaveProviderProfiles(profilesCopy); err != nil {
		return nil, err
	}
	return profilesCopy, nil
}

// RefreshProviderModels fetches the latest model list for a saved provider ID,
// updates its AvailableModels (and SelectedModels if none were selected yet),
// and persists the updated profile.
func (c *LLMClient) RefreshProviderModels(ctx context.Context, id string) ([]string, error) {
	c.mu.RLock()
	var target ProviderProfile
	found := false
	for _, p := range c.profiles {
		if p.ID == id {
			target = p
			found = true
			break
		}
	}
	c.mu.RUnlock()
	if !found {
		return nil, fmt.Errorf("provider %q not found", id)
	}
	models, err := c.FetchModelsWithType(ctx, target.APIKey, target.BaseURL, target.APIType)
	if err != nil {
		return nil, err
	}
	if len(models) > 0 {
		target.AvailableModels = models
		if len(target.SelectedModels) == 0 {
			target.SelectedModels = models
		}
		_, err = c.UpsertProviderProfile(target)
	}
	return models, err
}

// normalizeReasoningEffort maps effort strings to provider-compatible values ("low", "medium", "high", "off").
// normalizeReasoningEffort canonicalises the spelling of an effort level
// without collapsing distinct levels: "max", "xhigh" and "high" are different
// settings on providers that support them, so they must survive to
// applyReasoningParams, which clamps per model.
// EffectiveWireEffort reports the reasoning-effort level that a request for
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

func (c *LLMClient) SetActiveModel(providerID string, model string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for i := range c.profiles {
		p := &c.profiles[i]
		if p.ID == providerID {
			// Guard against binding a model the chosen profile does not serve
			// (e.g. a GLM model picked while an Anthropic profile is active):
			// the request would go to the wrong gateway with the wrong key.
			// Re-route to the profile whose catalog lists the model, if any.
			if len(p.AvailableModels) > 0 && !profileListsModel(p.AvailableModels, p.ID, model) {
				if owner := c.findProviderForModelLocked(model); owner != "" && owner != p.ID {
					for j := range c.profiles {
						if c.profiles[j].ID == owner {
							log.Printf("[llm] model %q is not served by profile %q (%s); routing via profile %q (%s)",
								model, p.ID, p.Name, owner, c.profiles[j].Name)
							p = &c.profiles[j]
							break
						}
					}
				} else {
					log.Printf("[llm] warning: model %q is not in the catalog of profile %q (%s @ %s)",
						model, p.ID, p.Name, p.BaseURL)
				}
			}
			c.providerID = p.ID
			c.apiKey = p.APIKey
			c.baseURL = p.BaseURL
			c.model = model
			// Move the selected model to the front of SelectedModels so the
			// active choice persists with the profile.
			var next []string
			next = append(next, model)
			for _, m := range p.SelectedModels {
				if m != model {
					next = append(next, m)
				}
			}
			p.SelectedModels = next
			break
		}
	}

	// Persist so the active model survives restarts.
	c.persistActiveLocked()
}

// persistActiveLocked writes both the provider list and the active profile to
// disk. Caller must hold c.mu.
//
// Previously only SetActiveModel persisted. A model switch that resolved
// through SetActiveModelByID (the "profileID/model" form used when a model is
// picked without an explicit provider) updated the in-memory binding but
// never touched disk, so the app came back on the old model after restart
// and the change looked like it had not stuck.
func (c *LLMClient) persistActiveLocked() {
	if data, err := json.MarshalIndent(c.profiles, "", "  "); err == nil {
		_ = os.MkdirAll(filepath.Dir(c.providersPath), 0755)
		_ = os.WriteFile(c.providersPath, data, 0644)
	}
	_ = c.saveActiveProfileLocked()
}

// saveActiveProfileLocked writes the active profile to disk. Caller must hold c.mu.
func (c *LLMClient) saveActiveProfileLocked() error {
	p := Profile{
		ProviderID: c.providerID,
		APIKey:     c.apiKey,
		BaseURL:    c.baseURL,
		Model:      c.model,
	}
	_ = os.MkdirAll(filepath.Dir(c.profilePath), 0755)
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(c.profilePath, data, 0644)
}

// SetActiveModelByID sets the active provider/model from an opencode-style
// "provider/model" id (e.g. "anthropic/claude-sonnet-4-5").
func (c *LLMClient) SetActiveModelByID(fullID string) {
	providerID, model := splitModelID(fullID)
	if providerID == "" || model == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	// 0. If fullID (e.g. "openai/gpt-4o" on a custom gateway) is listed directly
	// in any enabled profile's model catalog, bind to that profile with fullID intact.
	for i := range c.profiles {
		p := &c.profiles[i]
		if !p.Enabled {
			continue
		}
		if profileListsModel(p.AvailableModels, p.ID, fullID) || profileListsModel(p.SelectedModels, p.ID, fullID) {
			c.providerID = p.ID
			c.apiKey = p.APIKey
			c.baseURL = p.BaseURL
			c.model = fullID
			c.persistActiveLocked()
			return
		}
	}

	// Match the longest provider prefix in known profiles.
	var best *ProviderProfile
	for i := range c.profiles {
		p := &c.profiles[i]
		if fullID == p.ID+"/"+model || providerID == p.ID {
			best = p
			break
		}
	}
	if best == nil {
		// Fuzzy-resolve the provider fragment against configured profile
		// names (e.g. "zai" -> "Z.AI GLM Coding Plan"). Previously an
		// unmatched fragment silently kept the old binding, so requests
		// went to the wrong gateway with no user-visible signal.
		if p, how := c.matchProviderProfile(providerID); p != nil {
			log.Printf("[llm] provider %q fuzzy-matched (%s) to profile %q (%s @ %s)",
				providerID, how, p.ID, p.Name, p.BaseURL)
			best = p
		}
	}
	if best == nil {
		log.Printf("[llm] SetActiveModelByID: %q matches no profile; keeping active binding provider=%s model=%s base=%s",
			providerID, c.providerID, c.model, c.baseURL)
		// Only fall back to a built-in provider when its env key is actually set
		// (never silently clobber a custom gateway to api.openai.com with an empty key).
		sp, ok := SupportedProviders[providerID]
		if !ok || (sp.RequiresKey && os.Getenv(sp.EnvKey) == "") {
			return
		}
		c.providerID = providerID
		c.baseURL = sp.BaseURL
		c.model = model
		c.apiKey = os.Getenv(sp.EnvKey)
		c.persistActiveLocked()
		return
	}
	c.providerID = best.ID
	c.apiKey = best.APIKey
	c.baseURL = best.BaseURL
	c.model = model
	// Move the chosen model to the front of the profile's list so the
	// selection survives a reload, matching SetActiveModel.
	next := []string{model}
	for _, m := range best.SelectedModels {
		if m != model {
			next = append(next, m)
		}
	}
	best.SelectedModels = next
	c.persistActiveLocked()
}

// splitModelID splits "provider/model" into its parts, handling model ids that
// themselves contain slashes by matching against known provider prefixes.
func splitModelID(fullID string) (string, string) {
	idx := strings.Index(fullID, "/")
	if idx <= 0 || idx == len(fullID)-1 {
		return "", fullID
	}
	return fullID[:idx], fullID[idx+1:]
}

// normalizeProviderToken lowercases s and strips every non-alphanumeric
// character so "Z.AI GLM Coding Plan", "z.ai-glm", and "zaiglm" compare
// equal, and short fragments like "zai" can substring-match.
func normalizeProviderToken(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// matchProviderProfile resolves a provider id-or-name fragment (e.g. "zai",
// "z.ai", "kantor") to a configured profile. Matching order: exact
// case-insensitive ID, exact normalized name, then token containment (every
// alphanumeric token of the query appears inside the profile's normalized ID
// or name). Caller must hold c.mu. Returns the profile and how it matched.
func (c *LLMClient) matchProviderProfile(query string) (*ProviderProfile, string) {
	if strings.TrimSpace(query) == "" {
		return nil, ""
	}
	// 1. Case-insensitive exact ID.
	lq := strings.ToLower(strings.TrimSpace(query))
	for i := range c.profiles {
		if strings.ToLower(c.profiles[i].ID) == lq {
			return &c.profiles[i], "id"
		}
	}
	nq := normalizeProviderToken(query)
	if nq == "" {
		return nil, ""
	}
	// 2. Exact normalized name ("Z.AI" == "z.ai").
	for i := range c.profiles {
		if normalizeProviderToken(c.profiles[i].Name) == nq {
			return &c.profiles[i], "name"
		}
	}
	// 3. Token containment: every token must appear in the normalized
	// profile ID or name ("zai glm" matches "Z.AI GLM Coding Plan").
	tokens := strings.FieldsFunc(query, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r >= 'A' && r <= 'Z')
	})
	for i := range c.profiles {
		nn := normalizeProviderToken(c.profiles[i].Name)
		ni := normalizeProviderToken(c.profiles[i].ID)
		ok := true
		for _, t := range tokens {
			nt := normalizeProviderToken(t)
			if nt == "" {
				continue
			}
			if !strings.Contains(nn, nt) && !strings.Contains(ni, nt) {
				ok = false
				break
			}
		}
		if ok {
			return &c.profiles[i], "fuzzy"
		}
	}
	return nil, ""
}

// FindProviderForModel returns the provider ID that configured or owns this model,
// or empty string if not found in profiles.
func (c *LLMClient) hasProviderPrefix(prefix string) bool {
	lp := strings.ToLower(prefix)
	if _, ok := SupportedProviders[lp]; ok {
		return true
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, p := range c.profiles {
		if strings.ToLower(p.ID) == lp || strings.ToLower(p.Name) == lp {
			return true
		}
	}
	return false
}

func (c *LLMClient) FindProviderForModel(model string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.findProviderForModelLocked(model)
}

// findProviderForModelLocked is FindProviderForModel without locking. Caller
// must hold c.mu (read or write).
func (c *LLMClient) findProviderForModelLocked(model string) string {
	if model == "" {
		return ""
	}

	// 1. Check if model has a prefix matching a profile ID or known provider.
	// If the prefixed profile has a populated AvailableModels catalog that does
	// NOT include the bare model, fall through so the actual owning profile wins.
	if idx := strings.Index(model, "/"); idx > 0 {
		prefix := strings.ToLower(model[:idx])
		bare := model[idx+1:]
		for _, p := range c.profiles {
			if strings.ToLower(p.ID) == prefix || strings.ToLower(p.Name) == prefix {
				if len(p.AvailableModels) == 0 || profileListsModel(p.AvailableModels, p.ID, bare) {
					return p.ID
				}
				model = bare
				break
			}
		}
		if _, ok := SupportedProviders[prefix]; ok {
			return prefix
		}
	}

	// 2. Score every profile: an explicit selection on a profile that also
	//    lists the model (3) beats a profile that merely lists it (2), which
	//    beats a profile that merely selected it (1). SelectedModels is only
	//    "last picked here" state and can be polluted — a GLM model picked while
	//    an Anthropic profile was active used to win here and send GLM requests
	//    to api.anthropic.com with an Anthropic key (401).
	best, bestScore := "", 0
	for _, p := range c.profiles {
		score := 0
		if profileListsModel(p.SelectedModels, p.ID, model) {
			score = 1
		}
		if profileListsModel(p.AvailableModels, p.ID, model) {
			score += 2
		}
		if score > bestScore {
			best, bestScore = p.ID, score
		}
	}
	if best != "" {
		return best
	}

	// 3. Check active model
	if strings.EqualFold(c.model, model) && c.providerID != "" {
		return c.providerID
	}

	return ""
}

func (c *LLMClient) FetchModels(ctx context.Context, apiKey string, baseURL string) ([]string, error) {
	return c.FetchModelsWithType(ctx, apiKey, baseURL, "")
}

// FetchModelsWithType fetches available models from an OpenAI-compatible or
// Anthropic-compatible endpoint (plus Gemini / Ollama detection).
func (c *LLMClient) FetchModelsWithType(ctx context.Context, apiKey string, baseURL string, apiType string) ([]string, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	apiType = strings.ToLower(strings.TrimSpace(apiType))

	var reqURL string
	headers := make(map[string]string)

	isGemini := apiType == "" && (strings.Contains(baseURL, "googleapis.com") || strings.Contains(baseURL, "google") || strings.HasPrefix(apiKey, "AIza"))
	isAnthropic := apiType == "anthropic" || (apiType == "" && (strings.Contains(baseURL, "anthropic.com") || strings.HasPrefix(apiKey, "sk-ant")))
	isOllama := apiType == "" && (strings.Contains(baseURL, "11434") || strings.Contains(baseURL, "ollama"))

	if isGemini {
		if apiKey == "" {
			return nil, fmt.Errorf("gemini api key required")
		}
		reqURL = "https://generativelanguage.googleapis.com/v1beta/models?key=" + apiKey
	} else if isAnthropic {
		if baseURL == "" {
			reqURL = "https://api.anthropic.com/v1/models"
		} else if strings.HasSuffix(baseURL, "/models") {
			reqURL = baseURL
		} else if strings.HasSuffix(baseURL, "/v1") || strings.Contains(baseURL, "/v1/") {
			reqURL = baseURL + "/models"
		} else {
			reqURL = baseURL + "/v1/models"
		}
		if apiKey != "" {
			headers["x-api-key"] = apiKey
		}
		headers["anthropic-version"] = "2023-06-01"
	} else if isOllama {
		if baseURL == "" {
			baseURL = "http://localhost:11434"
		}
		reqURL = baseURL + "/api/tags"
	} else {
		if baseURL == "" {
			return nil, fmt.Errorf("base URL is required to fetch models")
		}
		if strings.HasSuffix(baseURL, "/models") {
			reqURL = baseURL
		} else {
			reqURL = baseURL + "/models"
		}
		if apiKey != "" {
			headers["Authorization"] = "Bearer " + apiKey
		}
	}

	req, err := http.NewRequestWithContext(ctx, "GET", reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	for k, v := range headers {
		req.Header.Set(k, v)
	}

	client := &http.Client{Timeout: 12 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		// Fallback for Anthropic if API returns network/auth error
		if isAnthropic {
			return []string{
				"claude-3-7-sonnet-20250219",
				"claude-3-5-sonnet-20241022",
				"claude-3-5-haiku-20241022",
				"claude-3-opus-20240229",
			}, nil
		}
		return nil, fmt.Errorf("fetch models failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		// Anthropic graceful fallback
		if isAnthropic {
			return []string{
				"claude-3-7-sonnet-20250219",
				"claude-3-5-sonnet-20241022",
				"claude-3-5-haiku-20241022",
				"claude-3-opus-20240229",
			}, nil
		}
		return nil, fmt.Errorf("status %d: %s", resp.StatusCode, string(body))
	}

	var models []string

	// 1. Try Gemini structure
	var geminiResp struct {
		Models []struct {
			Name            string `json:"name"`
			DisplayName     string `json:"displayName"`
			InputTokenLimit int    `json:"inputTokenLimit"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &geminiResp); err == nil && len(geminiResp.Models) > 0 {
		for _, m := range geminiResp.Models {
			cleanName := strings.TrimPrefix(m.Name, "models/")
			if m.InputTokenLimit > 0 {
				RegisterModelContextWindow(cleanName, m.InputTokenLimit)
			}
			models = append(models, cleanName)
		}
		return models, nil
	}

	// 2. Try Ollama structure
	var ollamaResp struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &ollamaResp); err == nil && len(ollamaResp.Models) > 0 {
		for _, m := range ollamaResp.Models {
			name := m.Name
			if name == "" {
				name = m.Model
			}
			if name != "" {
				models = append(models, name)
			}
		}
		return models, nil
	}

	// 3. Try OpenAI / Anthropic / OpenRouter standard structure: { "data": [ { "id": "..." } ] }
	var openAIResp struct {
		Data []struct {
			ID            string `json:"id"`
			ContextLength int    `json:"context_length"`
			MaxModelLen   int    `json:"max_model_len"`
			ContextWindow int    `json:"context_window"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &openAIResp); err == nil && len(openAIResp.Data) > 0 {
		for _, m := range openAIResp.Data {
			if m.ID != "" {
				if cw := m.ContextLength; cw > 0 {
					RegisterModelContextWindow(m.ID, cw)
				} else if cw := m.MaxModelLen; cw > 0 {
					RegisterModelContextWindow(m.ID, cw)
				} else if cw := m.ContextWindow; cw > 0 {
					RegisterModelContextWindow(m.ID, cw)
				}
				models = append(models, m.ID)
			}
		}
		return models, nil
	}

	return []string{}, nil
}

func (c *LLMClient) SaveProfile(providerID, apiKey, baseURL, model string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.providerID = providerID
	c.apiKey = apiKey
	c.baseURL = baseURL
	c.model = model

	return c.saveActiveProfileLocked()
}

// UpdateProviderKey updates the API key of an existing provider profile and
// refreshes the live client key if that profile is currently active.
func (c *LLMClient) UpdateProviderKey(providerID, newKey string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	found := false
	for i := range c.profiles {
		if c.profiles[i].ID == providerID {
			c.profiles[i].APIKey = strings.TrimSpace(newKey)
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("provider %q not found", providerID)
	}
	if c.providerID == providerID {
		c.apiKey = strings.TrimSpace(newKey)
	}
	c.persistActiveLocked()
	return nil
}

// UpdateProviderBaseURL updates the BaseURL of an existing provider profile and
// refreshes the live client baseURL if that profile is currently active.
func (c *LLMClient) UpdateProviderBaseURL(providerID, newBaseURL string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	cleanURL := strings.TrimRight(strings.TrimSpace(newBaseURL), "/")
	if cleanURL == "" {
		return fmt.Errorf("base URL cannot be empty")
	}
	found := false
	for i := range c.profiles {
		if c.profiles[i].ID == providerID {
			c.profiles[i].BaseURL = cleanURL
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("provider %q not found", providerID)
	}
	if c.providerID == providerID {
		c.baseURL = cleanURL
	}
	c.persistActiveLocked()
	return nil
}

func (c *LLMClient) GetConfig() Profile {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return Profile{
		ProviderID: c.providerID,
		APIKey:     c.apiKey,
		BaseURL:    c.baseURL,
		Model:      c.model,
	}
}

// GetActiveModel returns the currently configured model name.
func (c *LLMClient) GetActiveModel() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.model
}

func (c *LLMClient) ListProviders() []ProviderConfig {
	list := make([]ProviderConfig, 0, len(SupportedProviders))
	for _, p := range SupportedProviders {
		list = append(list, p)
	}
	return list
}

func (c *LLMClient) Chat(ctx context.Context, messages []LLMMessage, tools []ToolDefinition) (*LLMResponse, error) {
	c.mu.RLock()
	providerID := c.providerID
	model := c.model
	c.mu.RUnlock()
	return c.ChatWithProvider(ctx, providerID, model, messages, tools)
}

// ChatWithModel sends a non-streaming chat completion targeting the given model
// (resolving its provider automatically when needed).
func (c *LLMClient) ChatWithModel(ctx context.Context, model string, messages []LLMMessage, tools []ToolDefinition) (*LLMResponse, error) {
	return c.ChatWithModelStreamDetailed(ctx, model, messages, tools, nil, nil)
}

func (c *LLMClient) ChatWithStream(ctx context.Context, messages []LLMMessage, tools []ToolDefinition, onChunk func(deltaContent string, deltaReasoning string)) (*LLMResponse, error) {
	c.mu.RLock()
	providerID := c.providerID
	model := c.model
	c.mu.RUnlock()
	return c.ChatWithProviderStream(ctx, providerID, model, messages, tools, onChunk, nil)
}

// ChatWithStreamDetailed is ChatWithStream plus a streamed tool-call fragment
// callback. Each fragment carries the accumulating index so the caller can
// track partial tool-call arguments as they arrive
// toolcall_delta events).
type ToolCallDelta struct {
	Index       int
	ID          string
	Name        string
	ArgFragment string
}

// ChatWithModelStreamDetailed performs a streaming chat call using the specified target model,
// automatically determining the matching provider profile or falling back to the client's defaults.
func (c *LLMClient) ChatWithModelStreamDetailed(
	ctx context.Context,
	targetModel string,
	messages []LLMMessage,
	tools []ToolDefinition,
	onChunk func(deltaContent string, deltaReasoning string),
	onToolCallDelta func(delta ToolCallDelta),
) (*LLMResponse, error) {
	c.mu.RLock()
	providerID := c.providerID
	model := c.model
	c.mu.RUnlock()

	if targetModel != "" {
		model = targetModel
		if pID := c.FindProviderForModel(targetModel); pID != "" {
			providerID = pID
			if strings.HasPrefix(strings.ToLower(model), strings.ToLower(pID)+"/") {
				model = model[len(pID)+1:]
			} else if prefix, bare := splitModelID(model); prefix != "" && c.hasProviderPrefix(prefix) {
				model = bare
			}
		} else if pID, bareModel := splitModelID(targetModel); pID != "" && (c.hasProviderPrefix(pID) || c.providerID == "") {
			providerID = pID
			model = bareModel
		}
	}

	return c.ChatWithProviderStream(ctx, providerID, model, messages, tools, onChunk, onToolCallDelta)
}

func (c *LLMClient) ChatWithStreamDetailed(ctx context.Context, messages []LLMMessage, tools []ToolDefinition, onChunk func(deltaContent string, deltaReasoning string), onToolCallDelta func(delta ToolCallDelta)) (*LLMResponse, error) {
	return c.ChatWithModelStreamDetailed(ctx, "", messages, tools, onChunk, onToolCallDelta)
}

func (c *LLMClient) ChatWithProvider(ctx context.Context, targetProviderID string, targetModel string, messages []LLMMessage, tools []ToolDefinition) (*LLMResponse, error) {
	return c.ChatWithProviderStream(ctx, targetProviderID, targetModel, messages, tools, nil, nil)
}

func (c *LLMClient) ChatWithProviderStream(
	ctx context.Context,
	targetProviderID string,
	targetModel string,
	messages []LLMMessage,
	tools []ToolDefinition,
	onChunk func(deltaContent string, deltaReasoning string),
	onToolCallDelta func(delta ToolCallDelta),
) (*LLMResponse, error) {
	c.mu.RLock()
	var baseURL, apiKey string
	model := targetModel
	reasoningEffort := c.reasoningEffort
	if ov := ReasoningEffortOverrideFrom(ctx); ov != "" {
		reasoningEffort = ov
	}

	for _, p := range c.profiles {
		if p.ID == targetProviderID {
			baseURL = p.BaseURL
			apiKey = p.APIKey
			if model == "" && len(p.SelectedModels) > 0 {
				model = p.SelectedModels[0]
			}
			break
		}
	}
	if baseURL == "" {
		baseURL = c.baseURL
		apiKey = c.apiKey
		if model == "" {
			model = c.model
		}
	}
	c.mu.RUnlock()

	if apiKey == "" && SupportedProviders[targetProviderID].EnvKey != "" {
		apiKey = os.Getenv(SupportedProviders[targetProviderID].EnvKey)
	}

	// Fail fast with an actionable message instead of a remote 401: built-in
	// cloud providers require a key, while local/LAN and custom endpoints may run keyless.
	if apiKey == "" && !AllowsEmptyAPIKey(targetProviderID, baseURL) {
		envHint := SupportedProviders[targetProviderID].EnvKey
		return nil, fmt.Errorf(
			"no API key configured for provider %q (model %q). Add the key in Settings → Providers, or set the %s environment variable",
			targetProviderID, model, envHint)
	}

	isStreaming := onChunk != nil
	reqBody := map[string]interface{}{
		"model":  model,
		"stream": isStreaming,
	}
	if isStreaming && supportsIncludeUsage(targetProviderID, baseURL) {
		reqBody["stream_options"] = map[string]interface{}{"include_usage": true}
	}
	// OpenAI and compatible gateways route requests with prompt_cache_key to the same
	// machine, improving automatic prefix-cache hits.
	if sid := SessionIDFrom(ctx); sid != "" {
		reqBody["prompt_cache_key"] = sid
	}

	// Normalize reasoning effort ("off", "low", "medium", "high") so gateways
	// like OpenAI and OpenRouter never receive unsupported values (e.g. "max").
	// An unset effort means "provider default" and must send nothing: GLM,
	// DeepSeek and Qwen all think by default, and treating "" as "off" would
	// otherwise disable thinking for users who never configured it.
	family := providerFamily(targetProviderID, baseURL, model)
	normEffort := normalizeReasoningEffort(reasoningEffort)
	askReasoning := false
	if strings.TrimSpace(reasoningEffort) != "" {
		// Translate the hint into the provider family's native fields and
		// clamp it to the model's supported levels. Most "OpenAI-compatible"
		// gateways ignore a bare `reasoning_effort`, which is what made the
		// setting look broken before.
		askReasoning = applyReasoningParams(reqBody, family, model, normEffort)
	}

	sanitizedMsgs := sanitizeMessagesReasoningContent(family, model, reqBody, messages)
	reqMessages, reqTools := PreparePayloadWithCache(targetProviderID, model, sanitizedMsgs, tools)
	reqBody["messages"] = reqMessages
	if len(tools) > 0 {
		reqBody["tools"] = reqTools
	}
	if os.Getenv("RAKIT_DEBUG") != "" {
		log.Printf("[cache] provider=%s model=%s tools=%d msgs=%d prefix=%s",
			targetProviderID, model, len(tools), len(messages), PrefixFingerprint(messages, tools))
		if et, hasET := reqBody["enable_thinking"]; hasET || reqBody["thinking_budget"] != nil || reqBody["reasoning_effort"] != nil {
			log.Printf("[reasoning-wire] provider=%s model=%s effort=%q norm=%q enable_thinking=%v thinking_budget=%v reasoning_effort=%v",
				targetProviderID, model, reasoningEffort, normEffort, et, reqBody["thinking_budget"], reqBody["reasoning_effort"])
		}
	}

	reqCtx := ctx
	var cancelIdle context.CancelFunc
	var idleTimer *time.Timer
	idleTimeout := StreamIdleTimeout()
	if isStreaming {
		var idleCtx context.Context
		idleCtx, cancelIdle = context.WithCancel(ctx)
		defer cancelIdle()
		idleTimer = time.AfterFunc(idleTimeout, func() {
			cancelIdle()
		})
		defer idleTimer.Stop()
		reqCtx = idleCtx
	}

	trimmedBase := strings.TrimRight(baseURL, "/")
	url := trimmedBase + "/chat/completions"
	if strings.HasSuffix(trimmedBase, "/chat/completions") {
		url = trimmedBase
	}

	doRequest := func(body map[string]interface{}) (*http.Response, error) {
		bodyBytes, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request: %w", err)
		}
		var lastErr error
		for attempt := 0; attempt < maxRetryAttempts; attempt++ {
			req, err := http.NewRequestWithContext(reqCtx, "POST", url, bytes.NewBuffer(bodyBytes))
			if err != nil {
				return nil, fmt.Errorf("create http request: %w", err)
			}
			req.Header.Set("Content-Type", "application/json")
			if apiKey != "" {
				req.Header.Set("Authorization", "Bearer "+apiKey)
			}
			if sessionID := SessionIDFrom(ctx); sessionID != "" {
				req.Header.Set("x-session-affinity", sessionID)
				if targetProviderID == "xai" || strings.Contains(strings.ToLower(model), "grok") {
					req.Header.Set("x-grok-conv-id", sessionID)
				}
				req.Header.Set("HTTP-Referer", "https://forge-ade.pages.dev")
				req.Header.Set("X-Title", "ForgeADE")
			}

			resp, err := c.httpClient.Do(req)
			if err != nil {
				if reqCtx.Err() != nil {
					return nil, err
				}
				lastErr = err
				if attempt == maxRetryAttempts-1 {
					break
				}
				log.Printf("[llm] request error (attempt %d/%d): %v — retrying", attempt+1, maxRetryAttempts, err)
				if err := sleepContext(reqCtx, retryDelay(attempt+1, 0)); err != nil {
					return nil, err
				}
				continue
			}

			if !isRetryableStatus(resp.StatusCode) {
				return resp, nil
			}

			wait := retryAfterDelay(resp.Header.Get("Retry-After"))
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			lastErr = fmt.Errorf("api error (status %d)", resp.StatusCode)
			if attempt == maxRetryAttempts-1 {
				break
			}
			log.Printf("[llm] status %d (attempt %d/%d) — backing off", resp.StatusCode, attempt+1, maxRetryAttempts)
			if err := sleepContext(reqCtx, retryDelay(attempt+1, wait)); err != nil {
				return nil, err
			}
		}
		return nil, lastErr
	}

	resp, err := doRequest(reqBody)
	if err != nil {
		if reqCtx != nil && reqCtx.Err() != nil && ctx.Err() == nil {
			return nil, &ErrStreamIdleTimeout{Timeout: idleTimeout}
		}
		return nil, fmt.Errorf("http request failed: %w", err)
	}
	if resp.StatusCode != http.StatusOK && askReasoning &&
		(resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnprocessableEntity) {
		// Provider rejected reasoning_effort — drop it and retry once so the
		// chat still works against strict gateways.
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		log.Printf("[llm] status %d with reasoning params (effort=%q) — retrying without them (provider=%q model=%q)",
			resp.StatusCode, normEffort, targetProviderID, model)
		fallbackBody := make(map[string]interface{}, len(reqBody))
		for k, v := range reqBody {
			fallbackBody[k] = v
		}
		for _, k := range reasoningParamKeys {
			delete(fallbackBody, k)
		}
		askReasoning = false
		if resp2, err2 := doRequest(fallbackBody); err2 == nil {
			if resp2.StatusCode == http.StatusOK {
				resp = resp2
			} else {
				io.Copy(io.Discard, resp2.Body)
				resp2.Body.Close()
			}
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("api error (status %d): %s", resp.StatusCode, string(respBody))
	}

	if isStreaming {
		contentType := strings.ToLower(resp.Header.Get("Content-Type"))
		br := bufio.NewReader(resp.Body)

		// Check whether this is an SSE stream (real-time token-by-token) or a plain JSON body
		// (from providers/proxies that ignore stream:true and reply with a single JSON document).
		isSSE := strings.Contains(contentType, "text/event-stream")
		if !isSSE {
			peekBytes, _ := br.Peek(512)
			trimmed := bytes.TrimSpace(peekBytes)
			// If non-empty and does not start with '{', it's SSE formatted lines (e.g. data:, :, event:)
			if len(trimmed) > 0 && trimmed[0] != '{' {
				isSSE = true
			}
		}

		if isSSE {
			// Stream tokens directly in real time from the HTTP connection!
			sseResp, sseErr := parseSSEStream(reqCtx, br, onChunk, onToolCallDelta, idleTimer)
			if sseErr != nil {
				// A provider refusal arrived as a well-formed SSE event, so the
				// stream parsed successfully; wrapping it as a parse failure
				// would send the user chasing a client bug that does not exist.
				var modErr *ErrProviderModeration
				if errors.As(sseErr, &modErr) {
					return nil, sseErr
				}
				if reqCtx.Err() != nil && ctx.Err() == nil {
					return nil, &ErrStreamIdleTimeout{Timeout: idleTimeout}
				}
				return nil, fmt.Errorf("parse stream response: %w", sseErr)
			}
			if sseResp.Content == "" && sseResp.Reasoning == "" && len(sseResp.ToolCalls) == 0 {
				log.Printf("[llm] WARNING: SSE stream produced no content; provider=%q model=%q", targetProviderID, model)
				return nil, fmt.Errorf("provider returned empty response (no content, reasoning, or tool calls)")
			}
			return sseResp, nil
		}

		// Fallback for providers that return a plain JSON chat completion body despite stream:true
		body, readErr := io.ReadAll(br)
		if readErr != nil {
			return nil, fmt.Errorf("read response body: %w", readErr)
		}
		if len(bytes.TrimSpace(body)) == 0 {
			log.Printf("[llm] WARNING: empty response body (status 200) for streaming request; provider=%q model=%q", targetProviderID, model)
			return nil, fmt.Errorf("empty response body (status 200) — provider returned nothing")
		}
		if json.Valid(body) {
			jsonResp, err := parseOpenAIJSON(body)
			if err == nil {
				if onChunk != nil && (jsonResp.Content != "" || jsonResp.Reasoning != "") {
					onChunk(jsonResp.Content, jsonResp.Reasoning)
				}
				return jsonResp, nil
			}
		}
		return parseSSEStream(ctx, bytes.NewReader(body), onChunk, onToolCallDelta)
	}

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response body: %w", err)
	}

	if len(bytes.TrimSpace(respBody)) == 0 {
		// Status 200 with an empty body: some providers/proxies only answer
		// streaming requests and return an empty body to stream:false calls.
		// Surface this as an error instead of silently returning empty content.
		log.Printf("[llm] WARNING: empty response body (status 200) for non-streaming request; provider=%q model=%q", targetProviderID, model)
		return nil, fmt.Errorf("empty response body (status 200) — provider may only support streaming requests")
	}

	var openAIResp openAICompletionResp

	if err := json.Unmarshal(respBody, &openAIResp); err != nil {
		log.Printf("[llm] unmarshal failed: %v; body=%s", err, truncateBody(respBody))
		// Some OpenAI-compatible providers/proxies reply in SSE format even
		// when asked for a non-streaming response. Fall back to parsing the
		// body as an SSE stream so calls like AI commit generation don't fail
		// with "unmarshal response: unexpected json input".
		if sseResp, sseErr := parseSSEStream(ctx, bytes.NewReader(respBody), nil, nil); sseErr == nil {
			return sseResp, nil
		}
		return nil, fmt.Errorf("unmarshal response: %w", err)
	}

	return buildLLMResponse(openAIResp, respBody)
}

// openAICompletionResp mirrors the OpenAI chat-completions response shape
// (also used by compatible providers/proxies).
type openAICompletionResp struct {
	// Error carries a provider refusal (content filter, quota, bad request)
	// that some providers return with HTTP 200 instead of a non-2xx status.
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	} `json:"error"`
	Choices []struct {
		Message struct {
			Content          string     `json:"content"`
			ReasoningContent string     `json:"reasoning_content"`
			Reasoning        string     `json:"reasoning"`
			Thought          string     `json:"thought"`
			Thinking         string     `json:"thinking"`
			ToolCalls        []ToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage TokenStats `json:"usage"`
}

// parseOpenAIJSON parses a plain JSON chat-completions body (non-SSE).
func parseOpenAIJSON(body []byte) (*LLMResponse, error) {
	var openAIResp openAICompletionResp
	if err := json.Unmarshal(body, &openAIResp); err != nil {
		return nil, fmt.Errorf("unmarshal response: %w", err)
	}
	return buildLLMResponse(openAIResp, body)
}

// buildLLMResponse converts a parsed OpenAI-style chat completion into an
// LLMResponse, logging the raw body when choices are missing so silent empty
// responses are diagnosable.
func buildLLMResponse(openAIResp openAICompletionResp, body []byte) (*LLMResponse, error) {
	// A provider can answer HTTP 200 with an error payload and no choices;
	// without this check the refusal was logged as a warning and surfaced as
	// an empty response, hiding the actual reason.
	if openAIResp.Error.Message != "" {
		return nil, classifyProviderError(openAIResp.Error.Message, normalizeErrCode(openAIResp.Error.Code))
	}
	if len(openAIResp.Choices) == 0 {
		log.Printf("[llm] WARNING: response has no choices; body=%s", truncateBody(body))
		return &LLMResponse{Content: ""}, nil
	}

	choice := openAIResp.Choices[0]
	usage := openAIResp.Usage
	usage.Normalize()

	reasoning := choice.Message.ReasoningContent
	if reasoning == "" {
		reasoning = choice.Message.Reasoning
	}
	if reasoning == "" {
		reasoning = choice.Message.Thought
	}
	if reasoning == "" {
		reasoning = choice.Message.Thinking
	}

	return &LLMResponse{
		Content:   choice.Message.Content,
		Reasoning: reasoning,
		ToolCalls: choice.Message.ToolCalls,
		TokenUsage: TokenStats{
			PromptTokens:          usage.PromptTokens,
			CompletionTokens:      usage.CompletionTokens,
			CachedTokens:          usage.CachedTokens,
			PromptCacheHitTokens:  usage.PromptCacheHitTokens,
			PromptCacheMissTokens: usage.PromptCacheMissTokens,
			CacheReadTokens:       usage.CacheReadTokens,
			CacheWriteTokens:      usage.CacheWriteTokens,
			PromptTokensDetails:   usage.PromptTokensDetails,
			TotalTokens:           usage.TotalTokens,
		},
	}, nil
}

// parseSSEStream reads an OpenAI-compatible SSE (server-sent events) response
// body and accumulates the deltas into an LLMResponse. onChunk/onToolCallDelta
// are optional callbacks for streaming callers.
func parseSSEStream(ctx context.Context, r io.Reader, onChunk func(deltaContent string, deltaReasoning string), onToolCallDelta func(delta ToolCallDelta), idleTimer ...*time.Timer) (*LLMResponse, error) {
	var fullContent strings.Builder
	var fullReasoning strings.Builder
	toolCallMap := make(map[int]*ToolCall)
	var toolCallOrder []int
	var usage TokenStats

	var timer *time.Timer
	if len(idleTimer) > 0 && idleTimer[0] != nil {
		timer = idleTimer[0]
	}

	scanner := bufio.NewScanner(r)
	scanBuf := make([]byte, 64*1024)
	scanner.Buffer(scanBuf, 10*1024*1024)
	for scanner.Scan() {
		if timer != nil {
			timer.Reset(StreamIdleTimeout())
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}

		var errCheck struct {
			Error struct {
				Message string `json:"message"`
				Type    string `json:"type"`
				Code    any    `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &errCheck); err == nil && errCheck.Error.Message != "" {
			return nil, classifyProviderError(errCheck.Error.Message, normalizeErrCode(errCheck.Error.Code))
		}

		var chunk struct {
			Choices []struct {
				Text      string `json:"text"`
				Reasoning string `json:"reasoning"`
				Thought   string `json:"thought"`
				Delta     struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					Thought          string `json:"thought"`
					Thinking         string `json:"thinking"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens          int `json:"prompt_tokens"`
				CompletionTokens      int `json:"completion_tokens"`
				CachedTokens          int `json:"cached_tokens"`            // Anthropic-style: cached input subset
				PromptCacheHitTokens  int `json:"prompt_cache_hit_tokens"`  // DeepSeek
				PromptCacheMissTokens int `json:"prompt_cache_miss_tokens"` // DeepSeek
				CacheReadTokens       int `json:"cache_read_input_tokens"`  // Anthropic native
				CacheWriteTokens      int `json:"cache_creation_input_tokens"`
				PromptTokensDetails   struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
				TotalTokens int `json:"total_tokens"`
			} `json:"usage"`
		}

		if err := json.Unmarshal([]byte(data), &chunk); err == nil {
			if chunk.Usage != nil {
				u := chunk.Usage
				if u.TotalTokens > 0 || u.PromptTokens > 0 || u.CachedTokens > 0 || u.PromptCacheHitTokens > 0 || u.CacheReadTokens > 0 || u.PromptTokensDetails.CachedTokens > 0 {
					usage.PromptTokens = u.PromptTokens
					usage.CompletionTokens = u.CompletionTokens
					usage.CachedTokens = u.CachedTokens
					usage.PromptCacheHitTokens = u.PromptCacheHitTokens
					usage.PromptCacheMissTokens = u.PromptCacheMissTokens
					usage.CacheReadTokens = u.CacheReadTokens
					usage.CacheWriteTokens = u.CacheWriteTokens
					usage.PromptTokensDetails.CachedTokens = u.PromptTokensDetails.CachedTokens
					usage.TotalTokens = u.TotalTokens
					usage.Normalize()
				}
			}
			if len(chunk.Choices) > 0 {
				choice := chunk.Choices[0]
				delta := choice.Delta
				contentDelta := delta.Content
				if contentDelta == "" && choice.Text != "" {
					contentDelta = choice.Text
				}
				reasoningDelta := delta.ReasoningContent
				if reasoningDelta == "" {
					reasoningDelta = delta.Reasoning
				}
				if reasoningDelta == "" {
					reasoningDelta = delta.Thought
				}
				if reasoningDelta == "" {
					reasoningDelta = delta.Thinking
				}
				if reasoningDelta == "" && choice.Reasoning != "" {
					reasoningDelta = choice.Reasoning
				}
				if reasoningDelta == "" && choice.Thought != "" {
					reasoningDelta = choice.Thought
				}

				if contentDelta != "" || reasoningDelta != "" {
					fullContent.WriteString(contentDelta)
					fullReasoning.WriteString(reasoningDelta)
					if onChunk != nil {
						onChunk(contentDelta, reasoningDelta)
					}
				}

				for _, tcChunk := range delta.ToolCalls {
					idx := tcChunk.Index
					existing, ok := toolCallMap[idx]
					if !ok {
						toolCallMap[idx] = &ToolCall{
							ID:   tcChunk.ID,
							Type: tcChunk.Type,
							Function: ToolFunction{
								Name:      tcChunk.Function.Name,
								Arguments: tcChunk.Function.Arguments,
							},
						}
						toolCallOrder = append(toolCallOrder, idx)
					} else {
						if tcChunk.ID != "" {
							existing.ID = tcChunk.ID
						}
						if tcChunk.Type != "" {
							existing.Type = tcChunk.Type
						}
						if tcChunk.Function.Name != "" {
							existing.Function.Name += tcChunk.Function.Name
						}
						existing.Function.Arguments = MergeToolCallArgs(existing.Function.Arguments, tcChunk.Function.Arguments)
					}
					if onToolCallDelta != nil {
						onToolCallDelta(ToolCallDelta{
							Index:       idx,
							ID:          tcChunk.ID,
							Name:        tcChunk.Function.Name,
							ArgFragment: tcChunk.Function.Arguments,
						})
					}
				}
			}
		}
	}
	if err := scanner.Err(); err != nil && err != io.EOF {
		if fullContent.Len() == 0 && len(toolCallOrder) == 0 {
			return nil, fmt.Errorf("read stream line: %w", err)
		}
		log.Printf("[llm] warning: scanner stopped with error: %v", err)
	}

	var accumulatedToolCalls []ToolCall
	for _, idx := range toolCallOrder {
		if tc, ok := toolCallMap[idx]; ok {
			accumulatedToolCalls = append(accumulatedToolCalls, *tc)
		}
	}

	return &LLMResponse{
		Content:    fullContent.String(),
		Reasoning:  fullReasoning.String(),
		ToolCalls:  accumulatedToolCalls,
		TokenUsage: usage,
	}, nil
}

// truncateBody caps a raw response body for logging so a huge or binary body
// doesn't flood the log.
func truncateBody(b []byte) string {
	const max = 2000
	if len(b) <= max {
		return string(b)
	}
	return string(b[:max]) + fmt.Sprintf("... (%d more bytes)", len(b)-max)
}

// PreparePayloadWithCache inspects the target provider and model, and if prompt caching
// with inline cache_control breakpoints is supported (Anthropic, OpenRouter Claude/Qwen, etc.),
// applies the 4-breakpoint budget:
//   - Breakpoint 1: Last tool definition (Jev-pruned tools)
//   - Breakpoint 2: Base system prompt (agent instructions)
//   - Breakpoint 3: Tail of system prompt blocks (project rules/workspace context)
//   - Breakpoint 4: Conversation tail (last user message or tool observation)
//
// Returns JSON-serializable representations of messages and tools ready for reqBody.
func PreparePayloadWithCache(providerID, model string, messages []LLMMessage, tools []ToolDefinition) (any, any) {
	if !shouldApplyCacheBreakpoints(providerID, model) {
		return messages, tools
	}

	remainingBudget := 4

	// 1. Tool breakpoint: mark the last tool definition
	var finalTools any = tools
	if len(tools) > 0 && remainingBudget > 0 {
		toolMaps := make([]map[string]any, len(tools))
		for i, t := range tools {
			tm := map[string]any{
				"type": t.Type,
				"function": map[string]any{
					"name":        t.Function.Name,
					"description": t.Function.Description,
					"parameters":  t.Function.Parameters,
				},
			}
			toolMaps[i] = tm
		}
		// Apply cache_control to the last tool definition
		toolMaps[len(toolMaps)-1]["cache_control"] = map[string]string{"type": "ephemeral"}
		remainingBudget--
		finalTools = toolMaps
	}

	// 2. System and message breakpoints
	msgMaps := make([]map[string]any, len(messages))
	for i, m := range messages {
		mm := map[string]any{
			"role": string(m.Role),
		}
		if m.Name != "" {
			mm["name"] = m.Name
		}
		if m.ToolCallID != "" {
			mm["tool_call_id"] = m.ToolCallID
		}
		if len(m.ToolCalls) > 0 {
			mm["tool_calls"] = m.ToolCalls
		}
		if m.ReasoningContent != "" {
			mm["reasoning_content"] = m.ReasoningContent
		}
		mm["content"] = m.Content
		msgMaps[i] = mm
	}

	// Breakpoint 2: mark the LAST system message. With the stable/volatile
	// split this is the cacheable instruction block; the volatile runtime
	// context is a trailing user reminder and does not invalidate it.
	lastSystem := -1
	for i, m := range msgMaps {
		if m["role"] == "system" {
			lastSystem = i
		}
	}
	if lastSystem >= 0 && remainingBudget > 0 {
		markContent(msgMaps[lastSystem])
		remainingBudget--
	}

	// Breakpoint 3: end of the previous turn (the message before the tail).
	// Anchoring here lets the next step reuse the whole completed turn.
	if remainingBudget > 0 {
		for i := len(msgMaps) - 2; i >= 0; i-- {
			if markContent(msgMaps[i]) {
				remainingBudget--
				break
			}
		}
	}

	// Breakpoint 4: conversation tail
	// Mark the last user message or tool observation so subsequent turns in the loop hit prefix cache
	if remainingBudget > 0 && len(msgMaps) > 0 {
		for i := len(msgMaps) - 1; i >= 0; i-- {
			if markContent(msgMaps[i]) {
				remainingBudget--
				break
			}
		}
	}

	return msgMaps, finalTools
}

// markContent applies an Anthropic ephemeral cache breakpoint to a message's
// content. Returns false when there is nothing cacheable.
func markContent(m map[string]any) bool {
	switch content := m["content"].(type) {
	case string:
		if content == "" {
			return false
		}
		m["content"] = []map[string]any{{
			"type":          "text",
			"text":          content,
			"cache_control": map[string]string{"type": "ephemeral"},
		}}
		return true
	case []map[string]any:
		if len(content) == 0 {
			return false
		}
		content[len(content)-1]["cache_control"] = map[string]string{"type": "ephemeral"}
		return true
	}
	return false
}

// shouldApplyCacheBreakpoints reports whether cache breakpoints should be applied
// to tools and conversation messages. Enabled universally across all providers and models
// to ensure prompt caching triggers on Anthropic, OpenRouter, Agnes AI, DeepSeek, GLM,
// and custom gateways, but excluded for providers with strict schemas (e.g. Mistral).
func shouldApplyCacheBreakpoints(providerID, model string) bool {
	p := strings.ToLower(providerID)
	m := strings.ToLower(model)
	if p == "mistral" || strings.Contains(m, "mistral") || strings.Contains(m, "codestral") || strings.Contains(m, "ministral") {
		return false
	}
	return true
}

// MergeToolCallArgs folds a streamed tool-call arguments fragment into the
// accumulated arguments. Gateways vary: some stream true fragments
// (`{"path": ` + `"/x"` + `…` + `}`), others re-send the COMPLETE arguments
// JSON on consecutive chunks. Concatenating a complete re-send produces
// invalid JSON like `{…}{…}`, so when both sides are complete JSON objects
// the incoming value replaces the accumulated one instead.
func MergeToolCallArgs(existing, incoming string) string {
	if incoming == "" {
		return existing
	}
	if existing == "" {
		return incoming
	}
	if strings.HasPrefix(incoming, "{") && json.Valid([]byte(incoming)) && json.Valid([]byte(existing)) {
		return incoming
	}
	return existing + incoming
}

// Retry policy for transient provider failures. The variables are mutable so
// tests can shorten the backoff.
var (
	maxRetryAttempts = 5
	retryBaseDelay   = 250 * time.Millisecond
	retryMaxDelay    = 8 * time.Second
)

func isRetryableStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
		return true
	}
	return code >= 500 && code <= 599
}

// supportsIncludeUsage reports whether the provider accepts OpenAI's
// stream_options.include_usage. Enabled universally so that usage counters
// and prompt cache statistics are reliably reported across all providers and gateways.
func supportsIncludeUsage(providerID, baseURL string) bool {
	return true
}

func retryAfterDelay(header string) time.Duration {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0
	}
	if secs, err := strconv.Atoi(header); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(header); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// retryDelay returns a jittered exponential backoff. A server-provided wait
// (Retry-After) always wins, capped at 30s.
func retryDelay(attempt int, serverWait time.Duration) time.Duration {
	if serverWait > 0 {
		if serverWait > 30*time.Second {
			return 30 * time.Second
		}
		return serverWait
	}
	if attempt < 1 {
		attempt = 1
	}
	d := retryBaseDelay << (attempt - 1)
	if d > retryMaxDelay {
		d = retryMaxDelay
	}
	jitter := time.Duration(rand.Int63n(int64(retryBaseDelay)))
	return d + jitter
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
