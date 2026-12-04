package llm

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var (
	learnedCtxMu sync.RWMutex
	learnedCtx   = map[string]int{}
	ctxSuffixRe  = regexp.MustCompile(`(?i)(?:^|[-_:/])(\d+)(k|m)(?:$|[-_:/])`)
)

// RegisterModelContextWindow records an authoritative context window size
// discovered from a provider's /models endpoint (e.g. context_length, input_token_limit).
func RegisterModelContextWindow(model string, tokens int) {
	if model == "" || tokens < 1024 {
		return
	}
	key := strings.ToLower(strings.TrimSpace(model))
	learnedCtxMu.Lock()
	learnedCtx[key] = tokens
	if i := strings.Index(key, "/"); i >= 0 {
		bare := key[i+1:]
		if bare != "" {
			learnedCtx[bare] = tokens
		}
	}
	learnedCtxMu.Unlock()
}

// ContextWindowFor returns the best-known context window for a model.
// Resolution order:
//  1. Runtime-learned context_length from provider /models metadata.
//  2. Explicit size suffix in the model ID (e.g. "-1m", "-512k", "-256k").
//  3. Model-family table for known providers.
//  4. Modern default of 512k for unknown models.
func ContextWindowFor(model string) int {
	m := strings.ToLower(strings.TrimSpace(model))

	// 1. Learned from /models API metadata
	learnedCtxMu.RLock()
	if v, ok := learnedCtx[m]; ok && v > 0 {
		learnedCtxMu.RUnlock()
		return v
	}
	if i := strings.Index(m, "/"); i >= 0 {
		if v, ok := learnedCtx[m[i+1:]]; ok && v > 0 {
			learnedCtxMu.RUnlock()
			return v
		}
	}
	learnedCtxMu.RUnlock()

	// 2. Explicit size suffix in model ID (e.g. llama-3-1m, qwen-512k)
	if matches := ctxSuffixRe.FindStringSubmatch(m); len(matches) == 3 {
		if n, err := strconv.Atoi(matches[1]); err == nil && n > 0 {
			switch strings.ToLower(matches[2]) {
			case "m":
				if n <= 10 {
					return n * 1_000_000
				}
			case "k":
				if n >= 32 && n <= 2048 {
					return n * 1_000
				}
			}
		}
	}

	// 3. Family table
	switch {
	case strings.Contains(m, "gemini"):
		return 1_000_000
	case strings.Contains(m, "gpt-5"), strings.Contains(m, "gpt-4.1"), strings.Contains(m, "codex"):
		return 1_000_000
	case strings.Contains(m, "claude"):
		return 200_000
	case strings.Contains(m, "glm-5"), strings.Contains(m, "glm-4.7"), strings.Contains(m, "glm-4.6"):
		return 200_000
	case strings.Contains(m, "glm"):
		return 128_000
	case strings.Contains(m, "gpt-4o"), strings.Contains(m, "gpt-4-turbo"):
		return 128_000
	case strings.Contains(m, "o3"), strings.Contains(m, "o4"), strings.Contains(m, "o1"):
		return 200_000
	case strings.Contains(m, "deepseek"):
		return 128_000
	case strings.Contains(m, "qwen3"), strings.Contains(m, "qwen-max"), strings.Contains(m, "qwen-plus"):
		return 256_000
	case strings.Contains(m, "qwen"):
		return 128_000
	case strings.Contains(m, "grok-4"):
		return 256_000
	case strings.Contains(m, "grok"):
		return 131_072
	}

	// 4. Modern default for unknown / custom models
	return 512_000
}
